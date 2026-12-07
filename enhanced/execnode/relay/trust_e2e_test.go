package relay_test

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"cyberstrike-ai/enhanced/execnode/node"
	execrelay "cyberstrike-ai/enhanced/execnode/relay"
	"cyberstrike-ai/enhanced/execnode/toolspec"
	"cyberstrike-ai/enhanced/execnode/trust"
	"cyberstrike-ai/enhanced/execnode/tunnel"
	"cyberstrike-ai/enhanced/sandbox"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestTrustEndToEnd 端到端验证 trust 闭环:
//
//	节点反向拨出(默认锁死) → 锁死时裸 shell 被拒 → relay 下发 trust_on → 节点转全权限 →
//	裸 shell 可执行真实命令 → relay 反映 trusted 状态 → trust_off 回落 → 裸 shell 再次被拒。
//	同时验证审计落盘、节点无法自提权(trust 只能经 relay.SendTrust 下发)。
func TestTrustEndToEnd(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("无 /bin/sh, 跳过裸 shell e2e")
	}
	dir := t.TempDir()
	if err := tunnel.GenerateCA(dir, 1); err != nil {
		t.Fatalf("gen ca: %v", err)
	}
	ca := filepath.Join(dir, "ca.crt")
	caKey := filepath.Join(dir, "ca.key")
	if err := tunnel.GenerateCert(dir, ca, caKey, "relay", []string{"127.0.0.1"}, true, 1); err != nil {
		t.Fatalf("gen relay cert: %v", err)
	}
	if err := tunnel.GenerateCert(dir, ca, caKey, "n1", nil, false, 1); err != nil {
		t.Fatalf("gen node cert: %v", err)
	}

	srv := execrelay.New(nil)
	serverTLS, err := tunnel.TLSFiles{CAFile: ca, CertFile: filepath.Join(dir, "relay.crt"), KeyFile: filepath.Join(dir, "relay.key")}.ServerTLS()
	if err != nil {
		t.Fatalf("server tls: %v", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	relayAddr := ln.Addr().String()
	socketPath := filepath.Join(dir, "relay.sock")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go srv.ServeTunnelListener(ctx, ln, serverTLS)
	go srv.ServeConnectSocket(ctx, socketPath)

	// 节点: 无白名单工具, 只带受 trust 门控的 shell 工具。
	manifest := &toolspec.Manifest{Tools: nil}
	pol := sandbox.DefaultPolicy()
	pol.PreferProcess = true
	pol.AllowProcessFallback = true
	pol.AllowNetwork = true
	sb := sandbox.New(pol)

	auditPath := filepath.Join(dir, "trust-audit.log")
	auditor, _ := trust.NewFileAuditor(auditPath, nil)
	defer auditor.Close()
	tm := trust.New("n1", trust.Config{}, auditor)

	n, err := node.New(node.Options{Name: "n1", Manifest: manifest, Sandbox: sb, Trust: tm})
	if err != nil {
		t.Fatalf("node new: %v", err)
	}
	push := make(chan tunnel.TrustState, 8)
	n.WireTrustPush(push)
	nc := tunnel.NodeConfig{
		RelayAddr:    relayAddr,
		ServerName:   "127.0.0.1",
		TLS:          tunnel.TLSFiles{CAFile: ca, CertFile: filepath.Join(dir, "n1.crt"), KeyFile: filepath.Join(dir, "n1.key")},
		Hello:        n.Hello(),
		Handler:      n.Handle,
		TrustHandler: n.TrustHandler,
		TrustPush:    push,
	}
	go nc.Run(ctx)

	if !waitNode(srv, "n1", 5*time.Second) {
		t.Fatalf("节点未上线: %+v", srv.R.Nodes())
	}
	// 初始应锁死 + eligible。
	if info := nodeInfo(srv, "n1"); info == nil || !info.TrustEligible || (info.Trust != nil && info.Trust.Trusted) {
		t.Fatalf("初始应 eligible 且锁死, got %+v", info)
	}

	// MCP client
	conn, err := net.Dial("unix", socketPath)
	if err != nil {
		t.Fatalf("dial socket: %v", err)
	}
	defer conn.Close()
	reqLine, _ := json.Marshal(execrelay.ConnectRequest{Node: "n1"})
	conn.Write(append(reqLine, '\n'))
	client := mcp.NewClient(&mcp.Implementation{Name: "cs2k-test", Version: "0"}, nil)
	cctx, ccancel := context.WithTimeout(ctx, 10*time.Second)
	defer ccancel()
	sess, err := client.Connect(cctx, &mcp.IOTransport{Reader: conn, Writer: conn}, nil)
	if err != nil {
		t.Fatalf("mcp connect: %v", err)
	}
	defer sess.Close()

	// shell 工具应在列表里。
	tools, err := sess.ListTools(cctx, &mcp.ListToolsParams{})
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	if !hasTool(tools.Tools, "shell") {
		t.Fatalf("工具列表应含 trust-gated shell, got %+v", tools.Tools)
	}

	// 1) 锁死模式下调 shell → 被拒。
	res, err := sess.CallTool(cctx, &mcp.CallToolParams{Name: "shell", Arguments: map[string]any{"command": "echo locked-should-not-run"}})
	if err != nil {
		t.Fatalf("call shell(locked): %v", err)
	}
	if !res.IsError || !strings.Contains(contentText(res), "锁死") {
		t.Fatalf("锁死模式 shell 应被拒, got isErr=%v text=%q", res.IsError, contentText(res))
	}

	// 2) relay 下发 trust_on(模拟用户经对话指令发起)。
	st, err := srv.R.SendTrust("n1", tunnel.TrustCmd{Action: "on", Actor: "tiger", Session: "conv-1"}, 5*time.Second)
	if err != nil {
		t.Fatalf("SendTrust on: %v", err)
	}
	if !st.Trusted {
		t.Fatalf("trust_on 后应 trusted, got %+v", st)
	}
	if !tm.Trusted() {
		t.Fatal("节点侧 manager 应 trusted")
	}

	// 3) trusted 后 shell 可真实执行。
	res, err = sess.CallTool(cctx, &mcp.CallToolParams{Name: "shell", Arguments: map[string]any{"command": "echo trust-shell-ran-$((1+1))"}})
	if err != nil {
		t.Fatalf("call shell(trusted): %v", err)
	}
	if res.IsError {
		t.Fatalf("trusted shell 应成功, got %q", contentText(res))
	}
	if !strings.Contains(contentText(res), "trust-shell-ran-2") {
		t.Fatalf("shell 未真实执行, got %q", contentText(res))
	}

	// relay 侧应反映 trusted。
	if info := nodeInfo(srv, "n1"); info == nil || info.Trust == nil || !info.Trust.Trusted {
		t.Fatalf("relay 应反映 trusted, got %+v", info)
	}

	// 4) trust_off 回落。
	if _, err := srv.R.SendTrust("n1", tunnel.TrustCmd{Action: "off", Actor: "tiger", Session: "conv-1"}, 5*time.Second); err != nil {
		t.Fatalf("SendTrust off: %v", err)
	}
	if tm.Trusted() {
		t.Fatal("trust_off 后应回落锁死")
	}
	res, err = sess.CallTool(cctx, &mcp.CallToolParams{Name: "shell", Arguments: map[string]any{"command": "echo should-be-locked-again"}})
	if err != nil {
		t.Fatalf("call shell(relocked): %v", err)
	}
	if !res.IsError {
		t.Fatal("trust_off 后 shell 应再次被拒")
	}

	// 5) 审计落盘: 应有 trust_on / exec / trust_off 记录。
	data, rerr := os.ReadFile(auditPath)
	if rerr != nil {
		t.Fatalf("读审计失败: %v", rerr)
	}
	audit := string(data)
	for _, want := range []string{`"trust_on"`, `"exec"`, `"trust_off"`} {
		if !strings.Contains(audit, want) {
			t.Fatalf("审计缺少 %s, 全文:\n%s", want, audit)
		}
	}
}

func nodeInfo(srv *execrelay.Server, name string) *tunnel.NodeInfo {
	for _, n := range srv.R.Nodes() {
		if n.Name == name {
			nn := n
			return &nn
		}
	}
	return nil
}

func hasTool(tools []*mcp.Tool, name string) bool {
	for _, tl := range tools {
		if tl.Name == name {
			return true
		}
	}
	return false
}
