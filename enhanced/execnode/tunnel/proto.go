package tunnel

import (
	"bufio"
	"encoding/json"
	"io"
	"sync"
	"time"

	"github.com/hashicorp/yamux"
)

// Hello 是节点连上 relay 后在控制流上报的身份与能力。
// 注意: relay 对"身份"以 mTLS 证书 CN/指纹为准; Hello 里的 Name 仅供参考/展示,
// 真实命名空间用证书 CN。
type Hello struct {
	Name          string      `json:"name"`             // 节点自报名(展示用)
	OS            string      `json:"os"`               // runtime.GOOS
	Arch          string      `json:"arch"`             // runtime.GOARCH
	Hostname      string      `json:"hostname"`         // 主机名
	Version       string      `json:"version"`          // runner 版本
	Tools         []string    `json:"tools"`            // 暴露的工具名(已排序)
	Egress        string      `json:"egress,omitempty"` // 出口模式摘要(切片3填充)
	TrustEligible bool        `json:"trust_eligible"`   // 节点是否允许被远程 trust(阶段十)
	Trust         *TrustState `json:"trust,omitempty"`  // 初始 trust 状态(阶段十; 通常锁死)
}

// Heartbeat 节点在控制流上周期发送, relay 收到即刷新 last-seen。
type Heartbeat struct {
	T    int64 `json:"t"`              // unix 毫秒
	Load int   `json:"load,omitempty"` // 当前在跑的工具数(可选)
}

// 控制流帧类型。Hello(第一帧, 节点→relay)之后的所有控制帧都包成 CtrlFrame。
// 控制流是**全双工**: 心跳/trust 状态是 node→relay; trust 指令是 relay→node。
const (
	CtrlHeartbeat  = "heartbeat"   // node→relay 周期心跳
	CtrlTrustCmd   = "trust_cmd"   // relay→node 下发 trust 开/关指令(唯一的 relay→node 控制帧)
	CtrlTrustAck   = "trust_ack"   // node→relay 对 trust_cmd 的应答(带关联 id)
	CtrlTrustState = "trust_state" // node→relay 主动推送状态变化(如超时自动回落)
)

// CtrlFrame 是控制流上(Hello 之后)的统一帧。
type CtrlFrame struct {
	Type  string      `json:"type"`
	ID    string      `json:"id,omitempty"` // trust_cmd / trust_ack 关联 id
	HB    *Heartbeat  `json:"hb,omitempty"`
	Cmd   *TrustCmd   `json:"cmd,omitempty"`
	State *TrustState `json:"state,omitempty"`
	Error string      `json:"error,omitempty"` // trust_ack 携带的错误(如节点不允许远程 trust)
}

// TrustCmd 是 relay→node 的 trust 指令(由用户经对话指令在 VPS 侧发起)。
type TrustCmd struct {
	Action     string `json:"action"`                // "on" | "off"
	Actor      string `json:"actor,omitempty"`       // 触发用户
	Session    string `json:"session,omitempty"`     // 会话/对话 id
	TTLSeconds int    `json:"ttl_seconds,omitempty"` // 可选有效期(0=按节点默认)
}

// TrustState 是节点 trust 状态的线上表示(unix 毫秒时间戳便于跨进程)。
type TrustState struct {
	Trusted   bool   `json:"trusted"`
	Eligible  bool   `json:"eligible"`
	Since     int64  `json:"since,omitempty"`
	ExpiresAt int64  `json:"expires_at,omitempty"`
	Actor     string `json:"actor,omitempty"`
	Session   string `json:"session,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// defaultYamuxConfig 返回带 keepalive、静默日志的 yamux 配置。
func defaultYamuxConfig(logOut io.Writer) *yamux.Config {
	c := yamux.DefaultConfig()
	c.EnableKeepAlive = true
	c.KeepAliveInterval = 20 * time.Second
	c.ConnectionWriteTimeout = 15 * time.Second
	if logOut != nil {
		c.LogOutput = logOut
	}
	return c
}

// ctrlWriter 串行化对控制流的写(心跳/指令/应答可能来自不同 goroutine)。
type ctrlWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func newCtrlWriter(w io.Writer) *ctrlWriter { return &ctrlWriter{w: w} }

func (c *ctrlWriter) write(v any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return writeJSONLine(c.w, v)
}

// writeJSONLine 写一行 JSON(换行分隔), 与 MCP IOTransport 的 ndjson 帧一致。
func writeJSONLine(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	_, err = w.Write(b)
	return err
}

// readJSONLine 读一行并解析 JSON。
func readJSONLine(r *bufio.Reader, v any) error {
	line, err := r.ReadBytes('\n')
	if err != nil {
		return err
	}
	return json.Unmarshal(line, v)
}
