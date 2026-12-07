package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"time"

	"cyberstrike-ai/enhanced/execnode/relay"
)

// cmdConnect 是 CyberStrike 作为 stdio 外部 MCP server 派生的极薄桥:
// stdin/stdout ↔ relay unix socket 的指定节点数据流。
// 它本身不做任何 MCP 解析, JSON-RPC 方向过滤由 relay 侧统一做(保 VPS 第一)。
func cmdConnect(argv []string) error {
	fs := flag.NewFlagSet("connect", flag.ContinueOnError)
	socketPath := fs.String("socket", "/run/cs2k/relay.sock", "relay 的 loopback unix socket")
	nodeName := fs.String("node", "", "目标执行节点名(= 节点证书 CN)")
	if err := fs.Parse(argv); err != nil {
		return err
	}
	if *nodeName == "" {
		return fmt.Errorf("--node 不能为空")
	}
	d := net.Dialer{Timeout: 10 * time.Second}
	conn, err := d.Dial("unix", *socketPath)
	if err != nil {
		return fmt.Errorf("连接 relay socket 失败: %w", err)
	}
	defer conn.Close()

	// 第一行: 请求指定节点。
	req, _ := json.Marshal(relay.ConnectRequest{Node: *nodeName})
	req = append(req, '\n')
	if _, err := conn.Write(req); err != nil {
		return err
	}

	done := make(chan struct{}, 2)
	go func() { io.Copy(conn, os.Stdin); done <- struct{}{} }()
	go func() { io.Copy(os.Stdout, conn); done <- struct{}{} }()
	<-done
	return nil
}
