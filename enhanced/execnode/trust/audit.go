package trust

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// ErrNotEligible 表示该节点配置不允许被远程 trust。
var ErrNotEligible = errors.New("节点不允许被远程 trust(remotely_toggleable=false)")

// 审计动作常量。
const (
	ActionGrant  = "trust_on"  // 开启全权限
	ActionRevoke = "trust_off" // 手动回落锁死
	ActionExpire = "expire"    // 超时自动回落
	ActionExec   = "exec"      // trusted 模式下执行了一条裸命令
	ActionDenied = "denied"    // 锁死模式下裸 shell 被拒
	ActionReject = "reject"    // trust_on 被拒(节点不允许远程 trust)
)

// Event 是一条 trust 审计记录。
type Event struct {
	Time     time.Time `json:"time"`
	Node     string    `json:"node"`
	Action   string    `json:"action"`
	Actor    string    `json:"actor,omitempty"`   // 触发用户(来自 VPS 侧)
	Session  string    `json:"session,omitempty"` // 会话/对话 id
	Allowed  bool      `json:"allowed"`           // 动作是否被允许
	Command  string    `json:"command,omitempty"` // exec 时的命令全文
	ExitCode int       `json:"exit_code,omitempty"`
	Detail   string    `json:"detail,omitempty"`
}

// Auditor 是 trust 审计落地接口。
type Auditor interface {
	Log(Event)
}

// nopAuditor 不落盘(仍满足接口)。
type nopAuditor struct{}

func (nopAuditor) Log(Event) {}

// FileAuditor 把审计以 JSON Lines 追加到文件, 同时可选回调(供日志打印)。
// 并发安全。文件打不开时降级为仅回调, 不致命。
type FileAuditor struct {
	mu       sync.Mutex
	f        *os.File
	echo     func(Event)
	path     string
	maxBytes int64
	size     int64
}

// NewFileAuditor 打开(或创建)审计文件并追加写。path 为空=仅回调。
func NewFileAuditor(path string, echo func(Event)) (*FileAuditor, error) {
	a := &FileAuditor{echo: echo, path: path, maxBytes: 10 << 20}
	if path == "" {
		return a, nil
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		_ = os.MkdirAll(dir, 0o700)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return a, err // 返回 a(仅回调可用) + 错误, 调用方自行决定是否致命
	}
	a.f = f
	if st, serr := f.Stat(); serr == nil {
		a.size = st.Size()
	}
	return a, nil
}

// Log 写一条审计(JSONL)。
func (a *FileAuditor) Log(e Event) {
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	if a.echo != nil {
		a.echo(e)
	}
	if a.f == nil {
		return
	}
	b, err := json.Marshal(e)
	if err != nil {
		return
	}
	b = append(b, '\n')
	a.mu.Lock()
	n, _ := a.f.Write(b)
	a.size += int64(n)
	if a.maxBytes > 0 && a.size >= a.maxBytes {
		a.rotate()
	}
	a.mu.Unlock()
}

// rotate 关闭当前文件, 重命名为 .1(覆盖旧备份), 重开空文件。调用方须持有 mu。
func (a *FileAuditor) rotate() {
	if a.f == nil || a.path == "" {
		return
	}
	_ = a.f.Close()
	_ = os.Rename(a.path, a.path+".1")
	f, err := os.OpenFile(a.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		a.f = nil
		return
	}
	a.f = f
	a.size = 0
}

// Close 关闭审计文件。
func (a *FileAuditor) Close() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.f != nil {
		err := a.f.Close()
		a.f = nil
		return err
	}
	return nil
}
