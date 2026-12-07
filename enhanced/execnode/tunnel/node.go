package tunnel

import (
	"bufio"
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
	// Hello 上报身份(Name/Tools/Egress/Trust 等由 node 包填好传入)。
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

	// TrustHandler 处理 relay→node 的 trust 指令(阶段十), 返回执行后的状态供应答,
	// error 非空表示指令被拒(如节点不允许远程 trust), 作为 trust_ack.Error 回传。
	// nil 表示本节点不支持 trust(收到指令直接回错)。
	TrustHandler func(cmd TrustCmd) (TrustState, error)
	// TrustPush 节点主动向 relay 推送 trust 状态变化(如超时自动回落)的通道。
	// 由 node 包把 trust.Manager 的 onChange 非阻塞地喂进来; 可为 nil。
	TrustPush <-chan TrustState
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

	// 控制流: 节点开, 首帧上报 Hello(含 trust 初始状态), 之后全双工收发 CtrlFrame。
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
	cw := newCtrlWriter(ctrl)
	go c.heartbeat(sessCtx, cw)
	go c.trustPushLoop(sessCtx, cw)
	go c.readCtrl(sessCtx, ctrl, cw, sessCancel)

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

func (c NodeConfig) heartbeat(ctx context.Context, cw *ctrlWriter) {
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
			hb := Heartbeat{T: time.Now().UnixMilli()}
			if err := cw.write(CtrlFrame{Type: CtrlHeartbeat, HB: &hb}); err != nil {
				return
			}
		}
	}
}

// trustPushLoop 把 trust.Manager 的状态变化(如超时自动回落)作为 CtrlTrustState 帧推给 relay。
func (c NodeConfig) trustPushLoop(ctx context.Context, cw *ctrlWriter) {
	if c.TrustPush == nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case st, ok := <-c.TrustPush:
			if !ok {
				return
			}
			s := st
			if err := cw.write(CtrlFrame{Type: CtrlTrustState, State: &s}); err != nil {
				return
			}
		}
	}
}

// readCtrl 读 relay→node 的控制帧。目前只有 trust_cmd; 处理后回 trust_ack。
// 控制流断开即视为连接结束, 触发 sessCancel 让本次连接整体重连。
func (c NodeConfig) readCtrl(ctx context.Context, ctrl net.Conn, cw *ctrlWriter, sessCancel context.CancelFunc) {
	br := bufio.NewReaderSize(ctrl, 64<<10)
	for {
		if ctx.Err() != nil {
			return
		}
		var f CtrlFrame
		if err := readJSONLine(br, &f); err != nil {
			sessCancel()
			return
		}
		if f.Type != CtrlTrustCmd || f.Cmd == nil {
			continue // 未知/非法控制帧直接忽略
		}
		ack := CtrlFrame{Type: CtrlTrustAck, ID: f.ID}
		if c.TrustHandler == nil {
			ack.Error = "本节点未启用 trust(无 TrustHandler)"
		} else {
			st, herr := c.TrustHandler(*f.Cmd)
			s := st
			ack.State = &s
			if herr != nil {
				ack.Error = herr.Error()
			}
		}
		_ = cw.write(ack)
	}
}
