// Package node 实现执行节点的工具服务: 把白名单清单(toolspec)变成一个 MCP server,
// 每个工具调用经 enhanced/sandbox 隔离执行。节点通过 tunnel 反向拨出到 VPS relay,
// relay 开过来的每条数据流都跑一个本 server 会话。
package node

import (
	"context"
	"fmt"
	"net"
	"runtime"
	"strings"
	"time"

	"cyberstrike-ai/enhanced/execnode/egress"
	"cyberstrike-ai/enhanced/execnode/provision"
	"cyberstrike-ai/enhanced/execnode/toolspec"
	"cyberstrike-ai/enhanced/execnode/trust"
	"cyberstrike-ai/enhanced/execnode/tunnel"
	"cyberstrike-ai/enhanced/sandbox"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	serverName    = "cs2k-node"
	serverVersion = "0.9.0"
)

// Options 配置节点工具服务。
type Options struct {
	// Name 节点名(展示用; 真实身份以 mTLS 证书 CN 为准)。
	Name string
	// Manifest 白名单工具清单。
	Manifest *toolspec.Manifest
	// Sandbox 执行后端(阶段四沙箱)。
	Sandbox *sandbox.Sandbox
	// Egress 出口管理器(切片3; nil=直连)。
	Egress *egress.Manager
	// Provisioner 缺工具自动安装(切片4; nil=不安装, 缺工具直接报错)。
	Provisioner *provision.Provisioner
	// DefaultTimeout 工具默认超时(清单未指定时)。
	DefaultTimeout time.Duration
	// Version runner 版本。
	Version string
	// Trust 逐主机权限开关管理器(阶段十; nil=该节点不支持 trust, 永远锁死)。
	Trust *trust.Manager
}

// Node 封装一个已就绪的工具服务。
type Node struct {
	opts   Options
	server *mcp.Server
	trust  *trust.Manager
}

// New 构造节点工具服务并把清单里的工具注册进 MCP server。
func New(opts Options) (*Node, error) {
	if opts.Manifest == nil {
		return nil, fmt.Errorf("缺少工具清单")
	}
	if opts.Sandbox == nil {
		return nil, fmt.Errorf("缺少沙箱执行后端")
	}
	if opts.DefaultTimeout <= 0 {
		opts.DefaultTimeout = 5 * time.Minute
	}
	n := &Node{opts: opts, trust: opts.Trust}
	srv := mcp.NewServer(&mcp.Implementation{Name: serverName, Version: serverVersion}, nil)
	for i := range opts.Manifest.Tools {
		t := opts.Manifest.Tools[i] // 拷贝, 供闭包捕获
		srv.AddTool(&mcp.Tool{
			Name:        t.Name,
			Description: t.Description,
			InputSchema: t.InputSchema(),
		}, n.makeHandler(t))
	}
	n.registerTrustShell(srv)
	n.server = srv
	return n, nil
}

// Hello 返回上报给 relay 的身份与能力。
func (n *Node) Hello() tunnel.Hello {
	v := n.opts.Version
	if v == "" {
		v = serverVersion
	}
	host, _ := osHostname()
	egressSummary := "direct"
	if n.opts.Egress != nil {
		egressSummary = n.opts.Egress.Summary()
	}
	h := tunnel.Hello{
		Name:     n.opts.Name,
		OS:       runtime.GOOS,
		Arch:     runtime.GOARCH,
		Hostname: host,
		Version:  v,
		Tools:    n.toolNames(),
		Egress:   egressSummary,
	}
	if n.trust != nil {
		h.TrustEligible = n.trust.Eligible()
		st := trustStateToWire(n.trust.State())
		h.Trust = &st
	}
	return h
}

// toolNames 返回对外暴露的工具名(白名单工具 + 若启用的受 trust 门控 shell 工具)。
func (n *Node) toolNames() []string {
	names := n.opts.Manifest.ToolNames()
	if n.trust != nil && n.trust.ShellEnabled() {
		names = append(append([]string{}, names...), n.trust.ShellToolName())
	}
	return names
}

// Handle 是传给 tunnel.NodeConfig.Handler 的 StreamHandler:
// 在一条数据流上跑一个 MCP server 会话, 阻塞到会话结束。
func (n *Node) Handle(ctx context.Context, stream net.Conn) {
	t := &mcp.IOTransport{Reader: stream, Writer: stream}
	_ = n.server.Run(ctx, t)
}

// makeHandler 为一个工具生成 MCP 处理器: 解析参数 → 组装 argv → 沙箱执行 → 回结果。
func (n *Node) makeHandler(t toolspec.Tool) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args, err := decodeArgs(req)
		if err != nil {
			return errResult(fmt.Sprintf("参数解析失败: %v", err)), nil
		}
		if msg := n.ensureTool(ctx, t); msg != "" {
			return errResult(msg), nil
		}
		argv, err := t.BuildArgs(args)
		if err != nil {
			return errResult(fmt.Sprintf("参数不合法: %v", err)), nil
		}
		timeout := n.opts.DefaultTimeout
		if t.TimeoutSeconds > 0 {
			timeout = time.Duration(t.TimeoutSeconds) * time.Second
		}
		spec := sandbox.Spec{
			Cmd:     t.Cmd,
			Args:    argv,
			Timeout: timeout,
			Network: t.NetworkEnabled(),
			Image:   t.Image,
		}
		res, runErr := n.runWithEgress(ctx, spec)
		if runErr != nil {
			return errResult(fmt.Sprintf("沙箱执行失败: %v", runErr)), nil
		}
		return toolResult(t.Name, spec, res), nil
	}
}

// ensureTool 确保工具就绪; 返回非空字符串表示错误消息(给 MCP 回错)。
func (n *Node) ensureTool(ctx context.Context, t toolspec.Tool) string {
	if n.opts.Provisioner == nil {
		return ""
	}
	if n.opts.Provisioner.Available(t.Cmd) {
		return ""
	}
	if !n.opts.Provisioner.OnDemand() {
		return fmt.Sprintf("工具 %q(cmd=%s) 当前不可用; 未开启按需自动安装(provision.on_demand)", t.Name, t.Cmd)
	}
	if _, err := n.opts.Provisioner.Ensure(ctx, t); err != nil {
		return fmt.Sprintf("自动安装工具 %q 失败: %v", t.Name, err)
	}
	return ""
}

// runWithEgress 注入出口代理环境变量执行; 被封(rotating/tor)时自动换 IP 重试。
func (n *Node) runWithEgress(ctx context.Context, spec sandbox.Spec) (sandbox.Result, error) {
	maxRetry := 0
	if n.opts.Egress != nil {
		maxRetry = n.opts.Egress.MaxRetries()
	}
	var last sandbox.Result
	for attempt := 0; ; attempt++ {
		s := spec
		if n.opts.Egress != nil {
			env := append([]string(nil), spec.Env...)
			s.Env = append(env, n.opts.Egress.EnvFor()...)
			// 网络层出口(vpn/tun2socks): 让工具容器共享 sidecar 的 netns。
			if nm := n.opts.Egress.NetworkMode(); nm != "" {
				s.NetworkMode = nm
			}
		}
		res, err := n.opts.Sandbox.Run(ctx, s)
		if err != nil {
			return res, err
		}
		last = res
		if n.opts.Egress == nil || attempt >= maxRetry {
			return res, nil
		}
		if sig := egress.DetectBan(res.TimedOut, res.ExitCode, res.Stdout, res.Stderr); !sig.Banned {
			return res, nil
		}
		// 疑似被封: 换 IP 后重试; 换不了就返回当前结果。
		if err := n.opts.Egress.Rotate(ctx); err != nil {
			return last, nil
		}
	}
}

// decodeArgs 从 CallToolRequest 取参数 map。
func decodeArgs(req *mcp.CallToolRequest) (map[string]any, error) {
	out := map[string]any{}
	if req == nil || req.Params == nil || len(req.Params.Arguments) == 0 {
		return out, nil
	}
	if err := jsonUnmarshal(req.Params.Arguments, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// toolResult 把沙箱结果组装成 MCP 文本结果。
func toolResult(name string, spec sandbox.Spec, res sandbox.Result) *mcp.CallToolResult {
	var b strings.Builder
	fmt.Fprintf(&b, "$ %s %s\n", spec.Cmd, strings.Join(spec.Args, " "))
	fmt.Fprintf(&b, "[后端=%s 退出码=%d 用时=%s", res.Backend, res.ExitCode, res.Duration.Round(time.Millisecond))
	if res.TimedOut {
		b.WriteString(" 超时")
	}
	if res.Truncated {
		b.WriteString(" 输出被截断")
	}
	b.WriteString("]\n")
	if res.Stdout != "" {
		b.WriteString("--- stdout ---\n")
		b.WriteString(res.Stdout)
		if !strings.HasSuffix(res.Stdout, "\n") {
			b.WriteByte('\n')
		}
	}
	if res.Stderr != "" {
		b.WriteString("--- stderr ---\n")
		b.WriteString(res.Stderr)
	}
	isErr := res.ExitCode != 0 || res.TimedOut
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: b.String()}},
		IsError: isErr,
	}
}

func errResult(msg string) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: msg}},
		IsError: true,
	}
}
