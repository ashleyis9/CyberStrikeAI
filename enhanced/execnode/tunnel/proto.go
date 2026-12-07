package tunnel

import (
	"bufio"
	"encoding/json"
	"io"
	"time"

	"github.com/hashicorp/yamux"
)

// Hello 是节点连上 relay 后在控制流上报的身份与能力。
// 注意: relay 对"身份"以 mTLS 证书 CN/指纹为准; Hello 里的 Name 仅供参考/展示,
// 真实命名空间用证书 CN。
type Hello struct {
	Name     string   `json:"name"`             // 节点自报名(展示用)
	OS       string   `json:"os"`               // runtime.GOOS
	Arch     string   `json:"arch"`             // runtime.GOARCH
	Hostname string   `json:"hostname"`         // 主机名
	Version  string   `json:"version"`          // runner 版本
	Tools    []string `json:"tools"`            // 暴露的工具名(已排序)
	Egress   string   `json:"egress,omitempty"` // 出口模式摘要(切片3填充)
}

// Heartbeat 节点在控制流上周期发送, relay 收到即刷新 last-seen。
type Heartbeat struct {
	T    int64 `json:"t"`              // unix 毫秒
	Load int   `json:"load,omitempty"` // 当前在跑的工具数(可选)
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
