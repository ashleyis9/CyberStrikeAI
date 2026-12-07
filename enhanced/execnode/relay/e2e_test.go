package relay_test

import (
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"cyberstrike-ai/enhanced/execnode/node"
	execrelay "cyberstrike-ai/enhanced/execnode/relay"
	"cyberstrike-ai/enhanced/execnode/toolspec"
	"cyberstrike-ai/enhanced/execnode/tunnel"
	"cyberstrike-ai/enhanced/sandbox"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestEndToEnd 端到端验证: 生成 PKI → 起 relay(loopback) → 节点反向拨出注册 →
// 经 relay splice 用 MCP client 列工具/调工具 → 校验沙箱真的执行了命令。
func TestEndToEnd(t *testing.T) {
	dir := t.TempDir()
	// 1) PKI
	if err := tunnel.GenerateCA(dir, 1); err != nil {
		t.Fatalf("gen ca: %v", err)
	}
	ca := filepath.Join(dir, "ca.crt")
	caKey := filepath.Join(dir, "ca.key")
	if err := tunnel.GenerateCert(dir, ca, caKey, "relay", []string{"127.0.0.1"}, true, 1); err != nil {
		t.Fatalf("gen relay cert: %v", err)
	}
	if err := tunnel.GenerateCert(dir, ca, caKey, "node_test", nil, false, 1); err != nil {
		t.Fatalf("gen node cert: %v", err)
	}

	// 2) relay: loopback TCP 隧道 listener + unix socket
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

	// 3) 节点: 清单含一个 echo 工具, 用进程后端(不依赖 Docker)
	echoFalse := false
	manifest := &toolspec.Manifest{Tools: []toolspec.Tool{{
		Name:        "echo",
		Description: "回显",
		Cmd:         "echo",
		Network:     &echoFalse,
		Params: []toolspec.Param{
			{Name: "msg", Type: "string", Required: true},
		},
	}}}
	if err := manifest.Validate(); err != nil {
		t.Fatalf("manifest: %v", err)
	}
	pol := sandbox.DefaultPolicy()
	pol.PreferProcess = true
	pol.AllowProcessFallback = true
	pol.AllowNetwork = true
	sb := sandbox.New(pol)
	n, err := node.New(node.Options{Name: "node_test", Manifest: manifest, Sandbox: sb})
	if err != nil {
		t.Fatalf("node new: %v", err)
	}
	nc := tunnel.NodeConfig{
		RelayAddr:  relayAddr,
		ServerName: "127.0.0.1",
		TLS:        tunnel.TLSFiles{CAFile: ca, CertFile: filepath.Join(dir, "node_test.crt"), KeyFile: filepath.Join(dir, "node_test.key")},
		Hello:      n.Hello(),
		Handler:    n.Handle,
	}
	go nc.Run(ctx)

	// 4) 等节点上线
	if !waitNode(srv, "node_test", 5*time.Second) {
		t.Fatalf("节点未在超时内上线, 当前: %+v", srv.R.Nodes())
	}

	// 5) 经 connect 路径(unix socket + 请求行)用 MCP client 列工具/调工具
	conn, err := net.Dial("unix", socketPath)
	if err != nil {
		t.Fatalf("dial socket: %v", err)
	}
	defer conn.Close()
	reqLine, _ := json.Marshal(execrelay.ConnectRequest{Node: "node_test"})
	reqLine = append(reqLine, '\n')
	if _, err := conn.Write(reqLine); err != nil {
		t.Fatalf("write req: %v", err)
	}

	client := mcp.NewClient(&mcp.Implementation{Name: "cs2k-test", Version: "0"}, nil)
	cctx, ccancel := context.WithTimeout(ctx, 10*time.Second)
	defer ccancel()
	sess, err := client.Connect(cctx, &mcp.IOTransport{Reader: conn, Writer: conn}, nil)
	if err != nil {
		t.Fatalf("mcp connect: %v", err)
	}
	defer sess.Close()

	tools, err := sess.ListTools(cctx, &mcp.ListToolsParams{})
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	if len(tools.Tools) != 1 || tools.Tools[0].Name != "echo" {
		t.Fatalf("工具列表不符: %+v", tools.Tools)
	}

	res, err := sess.CallTool(cctx, &mcp.CallToolParams{Name: "echo", Arguments: map[string]any{"msg": "hello-cs2k"}})
	if err != nil {
		t.Fatalf("call tool: %v", err)
	}
	text := contentText(res)
	if !strings.Contains(text, "hello-cs2k") {
		t.Fatalf("结果不含预期输出, 得到: %q", text)
	}
}

func waitNode(srv *execrelay.Server, name string, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		for _, n := range srv.R.Nodes() {
			if n.Name == name {
				return true
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}

func contentText(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}
