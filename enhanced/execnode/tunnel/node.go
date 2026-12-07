package tunnel

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"time"

	"github.com/hashicorp/yamux"
)

// StreamHandler 处理 relay 开过来的一条数据流(= 一个 MCP 会话)。
// node 包传入一个"在流上跑 MCP server"的实现。handler 返回即关闭该流。
type StreamHandler func(ctx context.Context, stream net.Conn)

// NodeConfig 配置节点的反向拨出行为。
type NodeConfig struct {
	// RelayAddr relay 的公网地址 host:port。
	RelayAddr string
	// ServerName 校验 relay 证书用的名字(空则用 RelayAddr 的 host)。
	ServerName string
	// TLS 节点证书材料。
	TLS TLSFiles
	// Hello 上报身份(Name/Tools/Egress 等由 node 包填好传入)。
	Hello Hello
	// Handler 每条数据流的处理器。
	Handler StreamHandler
	// HeartbeatInterval 心跳间隔(默认 20s)。
	HeartbeatInterval time.Duration
	// ReconnectMin/Max 断线重连退避(默认 1s..30s)。
	ReconnectMin, ReconnectMax time.Duration
	// LogOutput yamux 日志出口(默认 io.Discard)。
	LogOutput io.Writer
	// OnConnect/OnDisconnect 可选回调(供日志/状态)。
	OnConnect    func()
	OnDisconnect func(error)
}

// Run 持续维持与 relay 的反向隧道, 断线自动重连, 直到 ctx 取消。
// 节点**只出站**: 全程不监听任何本地端口。
func (c NodeConfig) Run(ctx context.Context) error {
	min := c.ReconnectMin
	if min <= 0 {
		min = time.Second
	}
	max := c.ReconnectMax
	if max <= 0 {
		max = 30 * time.Second
	}
	backoff := min
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := c.dialAndServe(ctx)
		if c.OnDisconnect != nil {
			c.OnDisconnect(err)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// 退避重连
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(backoff):
		}
		backoff *= 2
		if backoff > max {
			backoff = max
		}
	}
}

func (c NodeConfig) dialAndServe(ctx context.Context) error {
	serverName := c.ServerName
	if serverName == "" {
		if h, _, err := net.SplitHostPort(c.RelayAddr); err == nil {
			serverName = h
		}
	}
	tlsConf, err := c.TLS.ClientTLS(serverName)
	if err != nil {
		return err
	}
	d := &net.Dialer{Timeout: 15 * time.Second}
	rawConn, err := d.DialContext(ctx, "tcp", c.RelayAddr)
	if err != nil {
		return err
	}
	tlsConn := tls.Client(rawConn, tlsConf)
	hsCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := tlsConn.HandshakeContext(hsCtx); err != nil {
		rawConn.Close()
		return err
	}

	session, err := yamux.Client(tlsConn, defaultYamuxConfig(c.LogOutput))
	if err != nil {
		tlsConn.Close()
		return err
	}
	defer session.Close()

	// 控制流: 节点开, 上报 Hello + 周期心跳。
	ctrl, err := session.OpenStream()
	if err != nil {
		return err
	}
	if err := writeJSONLine(ctrl, c.Hello); err != nil {
		return err
	}
	if c.OnConnect != nil {
		c.OnConnect()
	}

	sessCtx, sessCancel := context.WithCancel(ctx)
	defer sessCancel()
	go c.heartbeat(sessCtx, ctrl)

	// 接受 relay 开过来的数据流, 每条跑一个 MCP 会话。
	for {
		stream, err := session.AcceptStream()
		if err != nil {
			return err
		}
		go func(s net.Conn) {
			defer s.Close()
			c.Handler(sessCtx, s)
		}(stream)
	}
}

func (c NodeConfig) heartbeat(ctx context.Context, ctrl net.Conn) {
	interval := c.HeartbeatInterval
	if interval <= 0 {
		interval = 20 * time.Second
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := writeJSONLine(ctrl, Heartbeat{T: time.Now().UnixMilli()}); err != nil {
				return
			}
		}
	}
}
