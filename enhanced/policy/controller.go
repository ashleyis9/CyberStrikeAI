// Package policy 实现红队自用的"两开关"透明控制面:
//
//	档位开关 (档位: 激进/标准/谨慎) —— 把一档映射到上游现成的三样东西并热应用:
//	   HITL 模式 + 免审批白名单 + toolguard 规则。
//	scope 开关 (开/关)            —— 自定义授权器, 从工具参数抽目标, 判断是否在
//	   授权清单(CIDR/域名)内; 出界即拦并给出清晰原因。
//
// 设计要点 (对应定稿方案 §3/§4):
//   - 包住不替换: scope 授权器组合进上游唯一的 SetToolAuthorizer 槽, 先跑上游
//     mcpToolAuthorizer 保留 RBAC, 再附加 scope 判定 (server.go 单槽, 替换会丢 RBAC)。
//   - 接管上游风控: 档位应用时用我们的 toolguard 配置整体覆盖, 盖掉上游默认 .gov 规则,
//     让两开关成为唯一控制面。
//   - 透明: 任何拦截都返回一眼可读的原因 (哪个开关/哪条规则)。
package policy

import (
	"context"
	"fmt"
	"sync"

	"cyberstrike-ai/enhanced/risk"
	"cyberstrike-ai/internal/config"
	"cyberstrike-ai/internal/toolguard"
)

// AuthorizeFunc 是上游 SetToolAuthorizer 的函数签名。
type AuthorizeFunc = func(context.Context, string, map[string]interface{}) error

// OutOfScopeError 是 scope 开关的拦截原因, 实现 error, 信息面向人可读。
type OutOfScopeError struct {
	Tool   string
	Target string
	Scope  string
}

func (e OutOfScopeError) Error() string {
	return fmt.Sprintf(
		"【scope 开关·出界拦截】工具「%s」的目标「%s」不在本次授权清单内, 已拦截。授权清单: %s。"+
			"如需打该目标: 把它加入 scope 清单, 或临时关闭 scope 开关(关=不设边界)。",
		e.Tool, e.Target, e.Scope)
}

// Controller 持有两开关的运行时状态, 可并发使用。
type Controller struct {
	mu sync.RWMutex

	table *risk.Table
	cfg   *config.Config     // 共享配置指针; 热改 Hitl 字段即被上游实时读到 (hitl.go 模式)
	guard *toolguard.Manager // toolguard 热更新句柄

	gear         Gear
	scopeEnabled bool
	scope        *Scope

	// gearHooks 是档位变更回调(阶段六 item3)。ApplyGear 成功后依次触发, 让 reflector/
	// sandbox/verifier 等 enhanced 模块自动对齐同一档位预设, 不必各自手动热切。
	gearHooks []func(Gear)
}

// NewController 创建控制器并应用初始档位。scopeEntries 为初始 scope 清单。
// 返回控制器、scope 解析告警、错误。
func NewController(table *risk.Table, cfg *config.Config, guard *toolguard.Manager,
	initGear Gear, scopeEnabled bool, scopeEntries []string) (*Controller, []string, error) {

	if table == nil || cfg == nil || guard == nil {
		return nil, nil, fmt.Errorf("NewController: table/cfg/guard 均不能为空")
	}
	if !initGear.Valid() {
		initGear = Standard
	}
	scope, warnings := ParseScope(scopeEntries)
	c := &Controller{
		table:        table,
		cfg:          cfg,
		guard:        guard,
		scopeEnabled: scopeEnabled,
		scope:        scope,
	}
	if err := c.ApplyGear(initGear); err != nil {
		return nil, warnings, err
	}
	return c, warnings, nil
}

// ApplyGear 热切换档位: 把档位编译成三样上游配置并应用, 无需重启。
func (c *Controller) ApplyGear(g Gear) error {
	if !g.Valid() {
		return fmt.Errorf("未知档位: %q (可用: aggressive/standard/cautious)", g)
	}
	plan := BuildGearPlan(c.table, g)

	c.mu.Lock()

	// 1) toolguard 规则 (先校验再原子替换; 失败则保留原策略, 不污染状态)
	if err := c.guard.Update(plan.ToolGuard); err != nil {
		c.mu.Unlock()
		return fmt.Errorf("应用档位 %s 的 toolguard 规则失败: %w", g, err)
	}
	// 2) HITL 模式 + 3) 免审批白名单 —— 整表替换 (赋新切片, 读方不会读到撕裂值)。
	c.cfg.Hitl.DefaultMode = plan.HITLMode
	wl := make([]string, len(plan.ToolWhitelist))
	copy(wl, plan.ToolWhitelist)
	c.cfg.Hitl.ToolWhitelist = wl

	c.gear = g
	// 复制回调后释放锁再触发, 避免回调里回查控制器造成重入死锁。
	hooks := make([]func(Gear), len(c.gearHooks))
	copy(hooks, c.gearHooks)
	c.mu.Unlock()

	for _, h := range hooks {
		h(g)
	}
	return nil
}

// OnGearChange 注册一个档位变更回调。ApplyGear 成功应用后(锁已释放)按注册顺序触发。
// 多次调用可注册多个回调。传 nil 忽略。
func (c *Controller) OnGearChange(fn func(Gear)) {
	if fn == nil {
		return
	}
	c.mu.Lock()
	c.gearHooks = append(c.gearHooks, fn)
	c.mu.Unlock()
}

// SetScope 热更新 scope 开关 (开关状态 + 清单)。返回解析告警。
func (c *Controller) SetScope(enabled bool, entries []string) []string {
	scope, warnings := ParseScope(entries)
	c.mu.Lock()
	c.scopeEnabled = enabled
	c.scope = scope
	c.mu.Unlock()
	return warnings
}

// SetScopeEnabled 只切开关、不改清单。
func (c *Controller) SetScopeEnabled(enabled bool) {
	c.mu.Lock()
	c.scopeEnabled = enabled
	c.mu.Unlock()
}

// WrapAuthorizer 把 scope 判定组合进上游授权器 (先 RBAC 后 scope, 包住不替换)。
func (c *Controller) WrapAuthorizer(inner AuthorizeFunc) AuthorizeFunc {
	return func(ctx context.Context, toolName string, args map[string]interface{}) error {
		if inner != nil {
			if err := inner(ctx, toolName, args); err != nil {
				return err // 保留上游 RBAC/资源边界的原始原因
			}
		}
		return c.checkScope(toolName, args)
	}
}

// checkScope 是 scope 开关的判定: 开启时, 工具目标必须全部在授权清单内。
func (c *Controller) checkScope(toolName string, args map[string]interface{}) error {
	c.mu.RLock()
	enabled := c.scopeEnabled
	scope := c.scope
	c.mu.RUnlock()

	if !enabled || scope.Empty() {
		return nil // scope 关 = 不设边界 (现状)
	}
	for _, target := range extractTargets(c.table, toolName, args) {
		if !scope.Contains(target) {
			return OutOfScopeError{Tool: toolName, Target: target, Scope: scope.Describe()}
		}
	}
	return nil
}

// ---- 状态查询 (供 HTTP / IM 回传 "一眼看清当前控制面") ----

// Status 是两开关的当前状态快照。
type Status struct {
	Gear             Gear     `json:"gear"`
	HITLMode         string   `json:"hitlMode"`
	ScopeEnabled     bool     `json:"scopeEnabled"`
	ScopeEntries     []string `json:"scopeEntries"`
	ReconCount       int      `json:"reconToolCount"`
	DestructiveCount int      `json:"destructiveToolCount"`
}

// Status 返回当前两开关状态。
func (c *Controller) Status() Status {
	c.mu.RLock()
	defer c.mu.RUnlock()
	var entries []string
	if c.scope != nil {
		entries = append(entries, c.scope.raw...)
	}
	return Status{
		Gear:             c.gear,
		HITLMode:         c.cfg.Hitl.DefaultMode,
		ScopeEnabled:     c.scopeEnabled,
		ScopeEntries:     entries,
		ReconCount:       len(c.table.ToolsByClass(risk.Recon)),
		DestructiveCount: len(c.table.ToolsByClass(risk.Destructive)),
	}
}

// Gear 返回当前档位。
func (c *Controller) Gear() Gear {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.gear
}
