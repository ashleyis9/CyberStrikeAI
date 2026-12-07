// Package relay 是 VPS 侧的 relay 进程逻辑:
//   - 公网 mTLS 端口: 接受各节点反向拨出(唯一入站口, 只收工具结果数据)。
//   - loopback unix socket: 接受 CyberStrike 派生的 `cs2k-runner connect` 桥, 按节点名拼到其数据流。
//   - loopback admin HTTP: 给 execroute(切片2) 读在线节点列表。
package relay

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"sort"
	"time"

	"cyberstrike-ai/enhanced/execnode/tunnel"
)

// ConnectRequest 是 connect 桥连上 unix socket 后发的第一行请求。
type ConnectRequest struct {
	Node string `json:"node"`
}

// Server 组合 tunnel.Relay 与三个监听面。
type Server struct {
	R      *tunnel.Relay
	logOut io.Writer
}

// New 创建 relay 服务。logOut 供 yamux 日志(可 nil)。
func New(logOut io.Writer) *Server {
	return &Server{R: tunnel.NewRelay(logOut), logOut: logOut}
}

// ServeTunnel 在公网地址上接受节点反向拨出(mTLS)。tlsConf 由 tunnel.TLSFiles.ServerTLS() 构造。
func (s *Server) ServeTunnel(ctx context.Context, addr string, tlsConf *tls.Config) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	return s.R.Serve(ctx, ln, tlsConf)
}

// ServeTunnelListener 在已有 listener 上接受(便于测试: 可传 loopback listener)。
func (s *Server) ServeTunnelListener(ctx context.Context, ln net.Listener, tlsConf *tls.Config) error {
	return s.R.Serve(ctx, ln, tlsConf)
}

// ServeConnectSocket 在 loopback unix socket 上接受 connect 桥。
func (s *Server) ServeConnectSocket(ctx context.Context, socketPath string) error {
	_ = os.Remove(socketPath) // 清理残留
	ln, err := net.Listen("unix", socketPath)
	if err != nil {
		return err
	}
	_ = os.Chmod(socketPath, 0o600) // 只有本机当前用户可连
	go func() {
		<-ctx.Done()
		ln.Close()
		_ = os.Remove(socketPath)
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		go s.handleConnect(ctx, conn)
	}
}

func (s *Server) handleConnect(ctx context.Context, conn net.Conn) {
	// 读第一行请求(节点名)。给个短超时防挂死。
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	br := bufio.NewReader(conn)
	line, err := br.ReadBytes('\n')
	if err != nil {
		conn.Close()
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	var reqMsg ConnectRequest
	if err := json.Unmarshal(line, &reqMsg); err != nil || reqMsg.Node == "" {
		conn.Close()
		return
	}
	// br 可能已缓冲了请求行之后的字节, 用 bufferedConn 保证不丢。
	bc := &bufferedConn{Conn: conn, r: br}
	if err := s.R.Splice(ctx, reqMsg.Node, bc); err != nil {
		conn.Close()
	}
}

// ServeAdmin 在 loopback 上提供节点列表 API + trust 指令下发(阶段十)。
// 仅监听 loopback, 且 VPS 侧 execroute 只在用户经对话指令发起时才调用 trust 接口
// (HITL): relay/execroute 内部没有任何自动循环会调它, 节点侧也无法自己触发。
func (s *Server) ServeAdmin(ctx context.Context, addr string) error {
	mux := http.NewServeMux()
	mux.HandleFunc("/nodes", func(w http.ResponseWriter, r *http.Request) {
		nodes := s.R.Nodes()
		sort.Slice(nodes, func(i, j int) bool { return nodes[i].Name < nodes[j].Name })
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"nodes": nodes})
	})
	// POST /trust  body: {"node":"<编号>","action":"on|off","actor":"...","session":"...","ttl_seconds":N}
	// 下发 trust 指令并等待节点应答, 返回节点执行后的最新状态。
	mux.HandleFunc("/trust", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "仅支持 POST", http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			Node       string `json:"node"`
			Action     string `json:"action"`
			Actor      string `json:"actor"`
			Session    string `json:"session"`
			TTLSeconds int    `json:"ttl_seconds"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Node == "" {
			http.Error(w, "请求体需为 {node, action, ...}", http.StatusBadRequest)
			return
		}
		if body.Action != "on" && body.Action != "off" {
			http.Error(w, "action 需为 on|off", http.StatusBadRequest)
			return
		}
		st, err := s.R.SendTrust(body.Node, tunnel.TrustCmd{
			Action:     body.Action,
			Actor:      body.Actor,
			Session:    body.Session,
			TTLSeconds: body.TTLSeconds,
		}, 8*time.Second)
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error(), "state": st})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "state": st})
	})
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()
	err := srv.ListenAndServe()
	if err == http.ErrServerClosed {
		return nil
	}
	return err
}

// bufferedConn 把 bufio.Reader 已缓冲的字节和底层 conn 合成一个 net.Conn。
type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (b *bufferedConn) Read(p []byte) (int, error) { return b.r.Read(p) }
