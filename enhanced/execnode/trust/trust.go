// Package trust 实现执行节点的"逐主机权限开关"(阶段十)。
//
// 默认每个节点处于**锁死模式**: 只跑白名单结构化工具(toolspec), 无裸 shell,
// 全程沙箱, 隧道只出不入, 被黑也驱动不了 VPS、越不出白名单。
//
// 用户在对话窗口输入 `@<节点编号> trust_on` 后, VPS 侧(execroute)经 relay 的
// loopback admin API 把一条 trust 指令经**已有反向隧道的控制流**(relay→node 方向)
// 下发到该节点。节点收到后把自己提升为**全权限模式**: 额外暴露一个受 trust 门控的
// 裸 shell 工具, 允许在该授权主机上执行任意命令(渗透操作拟真)。`trust_off` 回落锁死。
//
// 安全铁律(本包保证的部分):
//   - **节点无法自提权**: Manager 的 Grant 只能由 relay 下发的控制指令触发(节点作为
//     MCP server 只应答、不发起; relay 的 splice 还会丢弃节点发来的任何 JSON-RPC 请求)。
//     节点进程内没有任何路径让它给自己 Grant。
//   - **节点运营者可一票否决**: 配置 remotely_toggleable=false 时, 任何远程 trust 指令
//     都被拒绝, 该节点永远锁死(部署期由机器所有者决定该机是否允许被远程放开)。
//   - **重启即回落**: trust 状态只在内存, 节点重启/重连后恢复锁死默认。被黑后即使进程被
//     重启也不会"记住"曾经 trusted。
//   - **可选超时自动回落**: 配了 default_ttl / max_duration 时, 到点自动 trust_off。
//   - **全程审计**: grant/revoke/expire/exec/denied 全部经 Auditor 落盘可查。
package trust

import (
	"sync"
	"time"
)

// State 是一个节点当前的 trust 状态快照。
type State struct {
	Trusted   bool      `json:"trusted"`              // 是否处于全权限模式
	Eligible  bool      `json:"eligible"`             // 节点配置是否允许被远程 trust(运营者开关)
	Since     time.Time `json:"since,omitempty"`      // 本次 trusted 的开始时间
	ExpiresAt time.Time `json:"expires_at,omitempty"` // 自动回落时间(零值=不自动回落)
	Actor     string    `json:"actor,omitempty"`      // 触发本次 trust 的用户标识
	Session   string    `json:"session,omitempty"`    // 触发时的会话/对话 id
	Reason    string    `json:"reason,omitempty"`     // 最近一次状态变更的原因(如 "expired")
}

// Config 是节点侧 trust 行为配置(来自 runner 配置的 trust 段)。
type Config struct {
	// RemotelyToggleable 是否允许经对话指令远程开启 trust。nil=默认 true。
	// 设为 false 则该节点永远锁死, 任何远程 trust_on 都被拒绝(运营者一票否决)。
	RemotelyToggleable *bool `yaml:"remotely_toggleable,omitempty"`
	// DefaultTTLSeconds trust_on 未显式给 ttl 时的默认有效期(秒); 0=不自动回落。
	DefaultTTLSeconds int `yaml:"default_ttl_seconds,omitempty"`
	// MaxDurationSeconds trust 单次最长有效期(秒); 显式 ttl 与默认 ttl 都会被夹到此值。0=不设上限。
	MaxDurationSeconds int `yaml:"max_duration_seconds,omitempty"`
	// Shell 裸 shell 工具配置(trusted 时才生效)。
	Shell ShellConfig `yaml:"shell,omitempty"`
}

// toggleable 返回远程开关是否被允许(默认 true)。
func (c Config) toggleable() bool {
	if c.RemotelyToggleable == nil {
		return true
	}
	return *c.RemotelyToggleable
}

// Manager 管理单个节点进程的 trust 状态机(线程安全)。
type Manager struct {
	mu       sync.Mutex
	cfg      Config
	state    State
	timer    *time.Timer
	audit    Auditor
	onChange func(State)
	nodeName string
	now      func() time.Time // 可注入, 便于测试
}

// New 构造一个 trust Manager。默认锁死。audit 可为 nil(= 不落盘, 仍可用)。
func New(nodeName string, cfg Config, audit Auditor) *Manager {
	if audit == nil {
		audit = nopAuditor{}
	}
	m := &Manager{
		cfg:      cfg,
		audit:    audit,
		nodeName: nodeName,
		now:      time.Now,
	}
	m.state = State{Trusted: false, Eligible: cfg.toggleable()}
	return m
}

// SetOnChange 注册状态变更回调(用于把最新 trust 状态推给 relay/VPS)。
// 回调在不持锁时调用, 避免死锁。
func (m *Manager) SetOnChange(fn func(State)) {
	m.mu.Lock()
	m.onChange = fn
	m.mu.Unlock()
}

// State 返回当前状态快照。
func (m *Manager) State() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state
}

// Trusted 返回当前是否处于全权限模式(裸 shell 工具据此门控)。
func (m *Manager) Trusted() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state.Trusted
}

// Eligible 返回该节点是否允许被远程 trust。
func (m *Manager) Eligible() bool { return m.cfg.toggleable() }

// Grant 把节点提升为全权限模式。只应由 relay 下发的控制指令触发。
// 返回更新后的状态与错误(节点不允许远程 trust 时返回错误, 状态不变)。
func (m *Manager) Grant(actor, session string, ttl time.Duration) (State, error) {
	if !m.cfg.toggleable() {
		m.audit.Log(Event{
			Time: m.now(), Node: m.nodeName, Action: ActionReject,
			Actor: actor, Session: session, Allowed: false,
			Detail: "节点配置 remotely_toggleable=false, 拒绝远程 trust_on",
		})
		return m.State(), ErrNotEligible
	}
	ttl = m.clampTTL(ttl)

	m.mu.Lock()
	now := m.now()
	m.state = State{
		Trusted:  true,
		Eligible: true,
		Since:    now,
		Actor:    actor,
		Session:  session,
	}
	if ttl > 0 {
		m.state.ExpiresAt = now.Add(ttl)
	}
	m.rearmTimerLocked(ttl)
	st := m.state
	onChange := m.onChange
	m.mu.Unlock()

	detail := "trust_on"
	if ttl > 0 {
		detail = "trust_on ttl=" + ttl.String()
	}
	m.audit.Log(Event{
		Time: now, Node: m.nodeName, Action: ActionGrant,
		Actor: actor, Session: session, Allowed: true, Detail: detail,
	})
	if onChange != nil {
		onChange(st)
	}
	return st, nil
}

// Revoke 把节点回落到锁死默认模式。reason 用于审计(手动/过期)。
func (m *Manager) Revoke(actor, session, reason string) State {
	m.mu.Lock()
	wasTrusted := m.state.Trusted
	m.stopTimerLocked()
	m.state = State{Trusted: false, Eligible: m.cfg.toggleable(), Reason: reason}
	st := m.state
	onChange := m.onChange
	m.mu.Unlock()

	action := ActionRevoke
	if reason == reasonExpired {
		action = ActionExpire
	}
	// 只有确实发生状态变化(或显式手动回落)才记审计, 避免重复 trust_off 刷屏。
	if wasTrusted || action == ActionRevoke {
		m.audit.Log(Event{
			Time: m.now(), Node: m.nodeName, Action: action,
			Actor: actor, Session: session, Allowed: true, Detail: "trust_off: " + reason,
		})
	}
	if onChange != nil {
		onChange(st)
	}
	return st
}

// AuditExec 记录一次 trusted 裸 shell 执行(由 shell 工具调用)。
func (m *Manager) AuditExec(session, command string, exitCode int, allowed bool, note string) {
	action := ActionExec
	if !allowed {
		action = ActionDenied
	}
	m.audit.Log(Event{
		Time: m.now(), Node: m.nodeName, Action: action,
		Session: session, Allowed: allowed,
		Command: command, ExitCode: exitCode, Detail: note,
	})
}

// clampTTL 把 ttl 夹到配置区间: 0 时用 default_ttl; 再按 max_duration 封顶。
func (m *Manager) clampTTL(ttl time.Duration) time.Duration {
	if ttl <= 0 && m.cfg.DefaultTTLSeconds > 0 {
		ttl = time.Duration(m.cfg.DefaultTTLSeconds) * time.Second
	}
	if m.cfg.MaxDurationSeconds > 0 {
		maxd := time.Duration(m.cfg.MaxDurationSeconds) * time.Second
		if ttl <= 0 || ttl > maxd {
			ttl = maxd
		}
	}
	return ttl
}

// rearmTimerLocked 重置自动回落定时器(持锁调用)。ttl<=0 不设。
func (m *Manager) rearmTimerLocked(ttl time.Duration) {
	m.stopTimerLocked()
	if ttl <= 0 {
		return
	}
	m.timer = time.AfterFunc(ttl, func() {
		m.Revoke("system", "", reasonExpired)
	})
}

func (m *Manager) stopTimerLocked() {
	if m.timer != nil {
		m.timer.Stop()
		m.timer = nil
	}
}

const reasonExpired = "expired"
