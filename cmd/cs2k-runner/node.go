package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"syscall"

	"cyberstrike-ai/enhanced/execnode/egress"
	"cyberstrike-ai/enhanced/execnode/node"
	"cyberstrike-ai/enhanced/execnode/provision"
	"cyberstrike-ai/enhanced/execnode/toolspec"
	"cyberstrike-ai/enhanced/execnode/trust"
	"cyberstrike-ai/enhanced/execnode/tunnel"
	"cyberstrike-ai/enhanced/sandbox"
)

func cmdNode(argv []string) error {
	fs := flag.NewFlagSet("node", flag.ContinueOnError)
	cfgPath := fs.String("config", "node.yaml", "runner 节点配置文件路径")
	verbose := fs.Bool("v", false, "打印 yamux 调试日志到 stderr")
	if err := fs.Parse(argv); err != nil {
		return err
	}
	cfg, err := loadRunnerConfig(*cfgPath)
	if err != nil {
		return err
	}
	manifest, err := toolspec.Load(cfg.ToolsFile)
	if err != nil {
		return err
	}

	// 沙箱策略: 节点执行渗透工具通常需要网络; 默认允许回退进程后端。
	pol := sandbox.DefaultPolicy()
	pol.AllowNetwork = true
	pol.PreferProcess = cfg.Sandbox.PreferProcess
	if cfg.Sandbox.AllowProcessFallback != nil {
		pol.AllowProcessFallback = *cfg.Sandbox.AllowProcessFallback
	} else {
		pol.AllowProcessFallback = true
	}
	if cfg.Sandbox.DefaultImage != "" {
		pol.DefaultImage = cfg.Sandbox.DefaultImage
	}
	sb := sandbox.New(pol)

	// 出口管理器 (切片3): 配了非 direct 模式才构造。
	var egressMgr *egress.Manager
	if cfg.Egress.Mode != "" && cfg.Egress.Mode != egress.ModeDirect {
		egressMgr, err = egress.New(cfg.Egress)
		if err != nil {
			return err
		}
	}

	// 缺工具自动安装 (切片4): 默认关闭; 启用则启动时 preflight。
	prov := provision.New(cfg.Provision, nil)

	// 逐主机权限开关 (阶段十): 默认锁死, 可被用户经对话指令远程 trust_on 开启全权限。
	auditPath := cfg.TrustAuditFile
	if auditPath == "" {
		auditPath = "cs2k-trust-audit.log"
	}
	auditor, auderr := trust.NewFileAuditor(auditPath, func(e trust.Event) {
		log.Printf("[trust-audit] action=%s allowed=%v actor=%s session=%s exit=%d %s %s",
			e.Action, e.Allowed, e.Actor, e.Session, e.ExitCode, e.Command, e.Detail)
	})
	if auderr != nil {
		log.Printf("trust 审计文件打开失败(仅日志, 不落盘): %v", auderr)
	}
	defer auditor.Close()
	trustMgr := trust.New(cfg.Name, cfg.Trust, auditor)

	n, err := node.New(node.Options{
		Name:           cfg.Name,
		Manifest:       manifest,
		Sandbox:        sb,
		Egress:         egressMgr,
		Provisioner:    prov,
		DefaultTimeout: cfg.defaultTimeout(),
		Trust:          trustMgr,
	})
	if err != nil {
		return err
	}
	trustPush := make(chan tunnel.TrustState, 8)
	n.WireTrustPush(trustPush)
	if prov.Enabled() {
		for _, line := range prov.Preflight(context.Background(), manifest) {
			log.Printf("preflight %s", line)
		}
	}

	// 出口自检: 执行前实地验证出口真的生效、没从真实 IP 泄露; require=true 时不过就拒绝启动。
	if egressMgr != nil {
		egLogs, egErr := n.EgressPreflight(context.Background())
		for _, line := range egLogs {
			log.Print(line)
		}
		if egErr != nil {
			return fmt.Errorf("出口自检未通过, 为防真实 IP 泄露拒绝启动节点: %w", egErr)
		}
	}

	var logOut io.Writer
	if *verbose {
		logOut = os.Stderr
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	nc := tunnel.NodeConfig{
		RelayAddr:    cfg.RelayAddr,
		ServerName:   cfg.ServerName,
		TLS:          tunnel.TLSFiles{CAFile: cfg.TLS.CA, CertFile: cfg.TLS.Cert, KeyFile: cfg.TLS.Key},
		Hello:        n.Hello(),
		Handler:      n.Handle,
		TrustHandler: n.TrustHandler,
		TrustPush:    trustPush,
		LogOutput:    logOut,
		OnConnect:    func() { log.Printf("已连上 relay %s, 暴露工具 %v", cfg.RelayAddr, manifest.ToolNames()) },
		OnDisconnect: func(err error) {
			if err != nil && ctx.Err() == nil {
				log.Printf("与 relay 断开: %v (将重连)", err)
			}
		},
	}
	log.Printf("cs2k-runner node %q 启动, 反向拨出 → %s", cfg.Name, cfg.RelayAddr)
	err = nc.Run(ctx)
	if ctx.Err() != nil {
		fmt.Fprintln(os.Stderr, "已停止")
		return nil
	}
	return err
}
