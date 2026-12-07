package tunnel

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"github.com/hashicorp/yamux"
)

// NodeInfo 是 relay 侧对一个已连接节点的视图(快照)。
type NodeInfo struct {
	Name          string      `json:"name"`        // 以 mTLS 证书 CN 为准的身份(= 节点编号, 寻址用)
	Fingerprint   string      `json:"fingerprint"` // 节点证书 SHA-256 指纹(抗冒充的加密身份)
	OS            string      `json:"os"`
	Arch          string      `json:"arch"`
	Hostname      string      `json:"hostname"`
	Version       string      `json:"version"`
	Tools         []string    `json:"tools"`
	Egress        string      `json:"egress,omitempty"`
	TrustEligible bool        `json:"trust_eligible"`  // 节点是否允许被远程 trust(阶段十)
	Trust         *TrustState `json:"trust,omitempty"` // 当前 trust 状态(阶段十)
	ConnectedAt   time.Time   `json:"connected_at"`
	LastSeen      time.Time   `json:"last_seen"`
	RemoteAddr    string      `json:"remote_addr"`
}

type nodeConn struct {
	info    NodeInfo
	session *yamux.Session
	cw      *ctrlWriter // 写 relay→node 控制帧(trust 指令)

	mu      sync.Mutex
	pending map[string]chan CtrlFrame // trust_cmd id → ack 通道
}

// Relay 维护所有已连接节点, 并能按节点名开 MCP 数据流。
type Relay struct {
	mu       sync.RWMutex
	nodes    map[string]*nodeConn // key = 证书 CN
	logOut   io.Writer
	onEvent  func(event, node string) // 可选: connect/disconnect 事件回调
	frameMax int
}

// NewRelay 创建一个空 relay。logOut 为 yamux 日志出口(可 nil)。
func NewRelay(logOut io.Writer) *Relay {
	return &Relay{
		nodes:    map[string]*nodeConn{},
		logOut:   logOut,
		frameMax: 4 << 20, // 单帧上限 4MiB, 防恶意节点超大帧
	}
}

// SetEventHook 设置连接/断开事件回调(日志用)。
func (r *Relay) SetEventHook(fn func(event, node string)) { r.onEvent = fn }

// Serve 在 listener 上接受节点反向拨出(已是 TLS listener 或裸 listener+tlsConf)。
func (r *Relay) Serve(ctx context.Context, ln net.Listener, tlsConf *tls.Config) error {
	go func() {
		<-ctx.Done()
		ln.Close()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		go r.handleNode(ctx, conn, tlsConf)
	}
}

func (r *Relay) handleNode(ctx context.Context, conn net.Conn, tlsConf *tls.Config) {
	defer conn.Close()
	var tlsConn *tls.Conn
	if tlsConf != nil {
		tlsConn = tls.Server(conn, tlsConf)
	} else if tc, ok := conn.(*tls.Conn); ok {
		tlsConn = tc
	} else {
		return // 非 TLS 连接一律拒绝
	}
	hsCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := tlsConn.HandshakeContext(hsCtx); err != nil {
		return
	}
	state := tlsConn.ConnectionState()
	cn := PeerCommonName(state)
	fp := PeerFingerprint(state)
	if cn == "" {
		return // 证书无 CN, 无法作身份
	}

	session, err := yamux.Server(tlsConn, defaultYamuxConfig(r.logOut))
	if err != nil {
		return
	}
	defer session.Close()

	// 第一条被接受的流 = 节点的控制流。
	ctrl, err := session.AcceptStream()
	if err != nil {
		return
	}
	br := bufio.NewReaderSize(ctrl, 64<<10)
	var hello Hello
	if err := readJSONLine(br, &hello); err != nil {
		return
	}
	now := time.Now()
	info := NodeInfo{
		Name:          cn,
		Fingerprint:   fp,
		OS:            hello.OS,
		Arch:          hello.Arch,
		Hostname:      hello.Hostname,
		Version:       hello.Version,
		Tools:         hello.Tools,
		Egress:        hello.Egress,
		TrustEligible: hello.TrustEligible,
		Trust:         hello.Trust,
		ConnectedAt:   now,
		LastSeen:      now,
		RemoteAddr:    conn.RemoteAddr().String(),
	}
	nc := &nodeConn{
		info:    info,
		session: session,
		cw:      newCtrlWriter(ctrl),
		pending: map[string]chan CtrlFrame{},
	}
	r.register(cn, nc)
	if r.onEvent != nil {
		r.onEvent("connect", cn)
	}
	defer func() {
		r.deregister(cn, session)
		if r.onEvent != nil {
			r.onEvent("disconnect", cn)
		}
	}()

	// 读控制帧: 心跳刷新 last-seen; trust_ack 路由给等待者; trust_state 更新状态。
	for {
		if ctx.Err() != nil {
			return
		}
		var f CtrlFrame
		if err := readJSONLine(br, &f); err != nil {
			return
		}
		switch f.Type {
		case CtrlHeartbeat:
			r.touch(cn)
		case CtrlTrustAck:
			r.routeAck(nc, f)
		case CtrlTrustState:
			if f.State != nil {
				r.setTrust(cn, *f.State)
			}
		default:
			// 兼容: 老式裸 Heartbeat 帧(无 type)也刷新 last-seen。
			r.touch(cn)
		}
	}
}

func (r *Relay) register(cn string, nc *nodeConn) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if old, ok := r.nodes[cn]; ok && old.session != nc.session {
		old.session.Close()
	}
	r.nodes[cn] = nc
}

func (r *Relay) deregister(cn string, session *yamux.Session) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if nc, ok := r.nodes[cn]; ok && nc.session == session {
		delete(r.nodes, cn)
	}
}

func (r *Relay) touch(cn string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if nc, ok := r.nodes[cn]; ok {
		nc.info.LastSeen = time.Now()
	}
}

func (r *Relay) setTrust(cn string, st TrustState) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if nc, ok := r.nodes[cn]; ok {
		s := st
		nc.info.Trust = &s
		nc.info.TrustEligible = st.Eligible
		nc.info.LastSeen = time.Now()
	}
}

func (r *Relay) routeAck(nc *nodeConn, f CtrlFrame) {
	nc.mu.Lock()
	ch, ok := nc.pending[f.ID]
	nc.mu.Unlock()
	if ok {
		select {
		case ch <- f:
		default:
		}
	}
	if f.State != nil {
		r.setTrust(nc.info.Name, *f.State)
	}
}

// Nodes 返回当前在线节点快照(按名排序由调用方负责)。
func (r *Relay) Nodes() []NodeInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]NodeInfo, 0, len(r.nodes))
	for _, nc := range r.nodes {
		out = append(out, nc.info)
	}
	return out
}

// SendTrust 把一条 trust 指令下发给指定节点, 等待其应答(带超时)。
// 返回节点执行后的最新状态; 节点不在线/不允许远程 trust/超时均返回错误。
func (r *Relay) SendTrust(nodeName string, cmd TrustCmd, timeout time.Duration) (TrustState, error) {
	r.mu.RLock()
	nc, ok := r.nodes[nodeName]
	r.mu.RUnlock()
	if !ok {
		return TrustState{}, fmt.Errorf("节点不在线: %q", nodeName)
	}
	if nc.session.IsClosed() {
		return TrustState{}, fmt.Errorf("节点会话已关闭: %q", nodeName)
	}
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	id := genCtrlID()
	ch := make(chan CtrlFrame, 1)
	nc.mu.Lock()
	nc.pending[id] = ch
	nc.mu.Unlock()
	defer func() {
		nc.mu.Lock()
		delete(nc.pending, id)
		nc.mu.Unlock()
	}()

	c := cmd
	if err := nc.cw.write(CtrlFrame{Type: CtrlTrustCmd, ID: id, Cmd: &c}); err != nil {
		return TrustState{}, fmt.Errorf("下发 trust 指令失败: %w", err)
	}
	select {
	case ack := <-ch:
		if ack.Error != "" {
			return TrustState{}, errors.New(ack.Error)
		}
		var st TrustState
		if ack.State != nil {
			st = *ack.State
		}
		return st, nil
	case <-time.After(timeout):
		return TrustState{}, fmt.Errorf("节点 %q trust 指令超时未应答", nodeName)
	}
}

func genCtrlID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// OpenMCPStream 对指定节点开一条新数据流(= 一个 MCP 会话)。
func (r *Relay) OpenMCPStream(nodeName string) (net.Conn, error) {
	r.mu.RLock()
	nc, ok := r.nodes[nodeName]
	r.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("节点不在线: %q", nodeName)
	}
	if nc.session.IsClosed() {
		return nil, fmt.Errorf("节点会话已关闭: %q", nodeName)
	}
	return nc.session.OpenStream()
}

// Splice 把一个客户端连接(connect 桥的 unix socket 端)与指定节点的新数据流对接。
// 关键安全栏杆(保 VPS 第一): node→client 方向经 guardNodeToClient 过滤,
// **丢弃节点发来的任何 JSON-RPC 请求(method+id)**, 只放行响应/安全通知,
// 防止被黑的节点用 MCP sampling/elicitation/roots 反向驱动 VPS。
// 注意: trust 全权限只放宽"节点自己本地执行的范围", 这条反向过滤**不受 trust 影响**,
// 被 trust 的节点一旦被黑, 仍然驱动不了 VPS。
func (r *Relay) Splice(ctx context.Context, nodeName string, client net.Conn) error {
	stream, err := r.OpenMCPStream(nodeName)
	if err != nil {
		return err
	}
	defer stream.Close()

	done := make(chan struct{}, 2)
	go func() {
		io.Copy(stream, client)
		stream.Close()
		done <- struct{}{}
	}()
	go func() {
		guardNodeToClient(client, stream, r.frameMax)
		client.Close()
		done <- struct{}{}
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
		return nil
	}
}

// guardNodeToClient 逐行(ndjson, 与 MCP IOTransport 帧一致)转发 node→client,
// 丢弃节点发来的"请求"(同时含 method 与 id)。
func guardNodeToClient(dst io.Writer, src io.Reader, frameMax int) {
	br := bufio.NewReaderSize(src, 64<<10)
	for {
		line, err := readFrameLine(br, frameMax)
		if len(line) > 0 {
			if isNodeToClientAllowed(line) {
				if _, werr := dst.Write(line); werr != nil {
					return
				}
			}
		}
		if err != nil {
			return
		}
	}
}

func readFrameLine(br *bufio.Reader, frameMax int) ([]byte, error) {
	line, err := br.ReadBytes('\n')
	if frameMax > 0 && len(line) > frameMax {
		return nil, fmt.Errorf("帧超长 %d > %d", len(line), frameMax)
	}
	return line, err
}

func isNodeToClientAllowed(line []byte) bool {
	var msg struct {
		Method *string         `json:"method"`
		ID     json.RawMessage `json:"id"`
	}
	if err := json.Unmarshal(trimFrame(line), &msg); err != nil {
		return false
	}
	hasMethod := msg.Method != nil
	hasID := len(msg.ID) > 0 && string(msg.ID) != "null"
	switch {
	case hasMethod && hasID:
		return false
	default:
		return true
	}
}

func trimFrame(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r' || b[len(b)-1] == ' ') {
		b = b[:len(b)-1]
	}
	return b
}
