package trust

import (
	"context"
	"sync"
	"testing"
	"time"
)

// recordAuditor 收集审计事件供断言。
type recordAuditor struct {
	mu     sync.Mutex
	events []Event
}

func (a *recordAuditor) Log(e Event) {
	a.mu.Lock()
	a.events = append(a.events, e)
	a.mu.Unlock()
}

func (a *recordAuditor) actions() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]string, len(a.events))
	for i, e := range a.events {
		out[i] = e.Action
	}
	return out
}

func boolPtr(b bool) *bool { return &b }

func TestDefaultLockedAndGrantRevoke(t *testing.T) {
	au := &recordAuditor{}
	m := New("n1", Config{}, au)

	if m.Trusted() {
		t.Fatal("新建节点应默认锁死(trust_off)")
	}
	if !m.Eligible() {
		t.Fatal("默认应 eligible(可被远程 trust)")
	}

	st, err := m.Grant("alice", "conv-1", 0)
	if err != nil {
		t.Fatalf("Grant 应成功: %v", err)
	}
	if !st.Trusted || !m.Trusted() {
		t.Fatal("Grant 后应 trusted")
	}
	if st.Actor != "alice" || st.Session != "conv-1" {
		t.Fatalf("状态应记录触发者/会话, got %+v", st)
	}
	if !st.ExpiresAt.IsZero() {
		t.Fatal("ttl=0 且无默认 ttl 时不应有过期时间")
	}

	m.Revoke("alice", "conv-1", "manual")
	if m.Trusted() {
		t.Fatal("Revoke 后应回落锁死")
	}

	acts := au.actions()
	if len(acts) < 2 || acts[0] != ActionGrant || acts[1] != ActionRevoke {
		t.Fatalf("审计应含 trust_on + trust_off, got %v", acts)
	}
}

func TestNotEligibleRejectsGrant(t *testing.T) {
	au := &recordAuditor{}
	m := New("locked", Config{RemotelyToggleable: boolPtr(false)}, au)

	if m.Eligible() {
		t.Fatal("remotely_toggleable=false 应不可被远程 trust")
	}
	st, err := m.Grant("mallory", "conv-x", 0)
	if err != ErrNotEligible {
		t.Fatalf("应返回 ErrNotEligible, got %v", err)
	}
	if st.Trusted || m.Trusted() {
		t.Fatal("被拒后必须保持锁死")
	}
	acts := au.actions()
	if len(acts) != 1 || acts[0] != ActionReject {
		t.Fatalf("应审计一条 reject, got %v", acts)
	}
}

func TestTTLAutoRevoke(t *testing.T) {
	au := &recordAuditor{}
	m := New("n2", Config{}, au)

	var mu sync.Mutex
	var pushed []State
	m.SetOnChange(func(s State) {
		mu.Lock()
		pushed = append(pushed, s)
		mu.Unlock()
	})

	if _, err := m.Grant("bob", "conv-2", 60*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if !m.Trusted() {
		t.Fatal("Grant 后应 trusted")
	}
	time.Sleep(150 * time.Millisecond)
	if m.Trusted() {
		t.Fatal("ttl 到点应自动回落锁死")
	}
	acts := au.actions()
	if len(acts) < 2 || acts[len(acts)-1] != ActionExpire {
		t.Fatalf("应有一条 expire 审计, got %v", acts)
	}
	mu.Lock()
	n := len(pushed)
	mu.Unlock()
	if n < 2 {
		t.Fatalf("onChange 应至少推送 grant + expire 两次, got %d", n)
	}
}

func TestMaxDurationClamp(t *testing.T) {
	m := New("n3", Config{MaxDurationSeconds: 1}, nil)
	st, _ := m.Grant("a", "c", time.Hour) // 请求 1 小时, 应被夹到 1 秒
	if st.ExpiresAt.IsZero() {
		t.Fatal("应有过期时间")
	}
	d := time.Until(st.ExpiresAt)
	if d > 2*time.Second {
		t.Fatalf("过期应被 max_duration 夹到 ~1s, got %v", d)
	}
}

func TestShellGatedByTrust(t *testing.T) {
	m := New("n4", Config{Shell: ShellConfig{}}, nil)
	if !m.ShellEnabled() {
		t.Fatal("默认应暴露 shell 工具")
	}
	if m.ShellToolName() != "shell" {
		t.Fatalf("默认工具名应为 shell, got %q", m.ShellToolName())
	}

	// 锁死模式: 拒绝执行。
	if _, ran := m.RunShell(context.Background(), "echo hi", nil); ran {
		t.Fatal("锁死模式下 RunShell 必须拒绝(ran=false)")
	}

	// trust 开启后可执行。
	if _, err := m.Grant("a", "c", 0); err != nil {
		t.Fatal(err)
	}
	res, ran := m.RunShell(context.Background(), "echo cs2k-trust-ok", nil)
	if !ran {
		t.Fatal("trusted 后应可执行")
	}
	if res.ExitCode != 0 {
		t.Fatalf("echo 应退出 0, got %d (stderr=%s)", res.ExitCode, res.Stderr)
	}
	if want := "cs2k-trust-ok"; !contains(res.Stdout, want) {
		t.Fatalf("stdout 应含 %q, got %q", want, res.Stdout)
	}
}

func TestShellDisabled(t *testing.T) {
	m := New("n5", Config{Shell: ShellConfig{Enabled: boolPtr(false)}}, nil)
	if m.ShellEnabled() {
		t.Fatal("shell.enabled=false 时不应暴露 shell 工具")
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
