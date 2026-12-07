package reflector

import (
	"sync"
	"sync/atomic"
)

// Manager 按任务/会话 ID 管理多个 Reflector 实例, 便于 HTTP 接口或循环钩子
// 对不同任务线各自独立地反思。并发安全。新实例用 Manager 当前的默认配置创建。
type Manager struct {
	mu   sync.Mutex
	def  Config
	byID map[string]*Reflector

	// autoObserve 是"自动观察主循环每步工具调用"的总开关(阶段六 item1)。
	// 默认 false: 即便 app.go 把观察器注入了 agent.ToolObserver, 关闭时观察器也是空操作,
	// 保证默认行为不变。运行时可经 HTTP 热切。
	autoObserve atomic.Bool

	// onVerdict 是可选的裁决回调(reflector 保持"不 import 主循环/日志库"的纯净:
	// 由 app.go 注入一个记日志的函数)。ChangeStrategy/Halt 时触发, Continue 不触发。
	onVerdict func(taskID string, d Decision)
}

// NewManager 创建管理器, def 为新建 Reflector 的默认配置。
func NewManager(def Config) *Manager {
	return &Manager{def: def.sanitize(), byID: make(map[string]*Reflector)}
}

// SetAutoObserve 热切"自动观察"总开关。
func (m *Manager) SetAutoObserve(on bool) { m.autoObserve.Store(on) }

// AutoObserveEnabled 返回"自动观察"是否开启。
func (m *Manager) AutoObserveEnabled() bool { return m.autoObserve.Load() }

// SetVerdictCallback 注入裁决回调(仅在 ChangeStrategy/Halt 时触发)。传 nil 清除。
func (m *Manager) SetVerdictCallback(fn func(taskID string, d Decision)) {
	m.mu.Lock()
	m.onVerdict = fn
	m.mu.Unlock()
}

func (m *Manager) verdictCallback() func(taskID string, d Decision) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.onVerdict
}

// DefaultConfig 返回当前默认配置。
func (m *Manager) DefaultConfig() Config {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.def
}

// SetDefaultConfig 热切默认配置, 并同步到所有已存在的实例 (档位切换时用)。
func (m *Manager) SetDefaultConfig(cfg Config) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.def = cfg.sanitize()
	for _, r := range m.byID {
		r.SetConfig(m.def)
	}
}

// Get 返回指定 ID 的 Reflector, 不存在则用默认配置新建。id 为空时用 "default"。
func (m *Manager) Get(id string) *Reflector {
	if id == "" {
		id = "default"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.byID[id]
	if !ok {
		r = New(m.def)
		m.byID[id] = r
	}
	return r
}

// Observe 是 Get(id).Observe(a) 的便捷封装。
func (m *Manager) Observe(id string, a Action) Decision {
	return m.Get(id).Observe(a)
}

// Reset 清空指定 ID 的历史 (实例保留)。id 不存在则无操作。
func (m *Manager) Reset(id string) {
	if id == "" {
		id = "default"
	}
	m.mu.Lock()
	r := m.byID[id]
	m.mu.Unlock()
	if r != nil {
		r.Reset()
	}
}

// Remove 彻底移除指定 ID 的实例 (任务结束后回收内存)。
func (m *Manager) Remove(id string) {
	if id == "" {
		id = "default"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.byID, id)
}

// Snapshots 返回所有实例的统计快照 (供状态接口)。
func (m *Manager) Snapshots() map[string]Metrics {
	m.mu.Lock()
	ids := make([]string, 0, len(m.byID))
	refs := make([]*Reflector, 0, len(m.byID))
	for id, r := range m.byID {
		ids = append(ids, id)
		refs = append(refs, r)
	}
	m.mu.Unlock()
	out := make(map[string]Metrics, len(ids))
	for i, id := range ids {
		out[id] = refs[i].Snapshot()
	}
	return out
}
