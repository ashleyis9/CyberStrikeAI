package policy

import (
	"context"
	"errors"
	"strings"
	"testing"

	"cyberstrike-ai/enhanced/risk"
	"cyberstrike-ai/internal/config"
	"cyberstrike-ai/internal/toolguard"
)

const gearRiskYAML = `
version: 1
default_class: state_change
external_prefixes:
  cua-driver: destructive
tools:
  nmap: { class: recon, targets: [target] }
  subfinder: { class: recon, targets: [domain] }
  sqlmap: { class: state_change, targets: [url] }
  webshell_exec: { class: destructive, targets: [] }
  c2_task: { class: destructive, targets: [] }
`

func gearTable(t *testing.T) *risk.Table {
	t.Helper()
	tab, err := risk.Parse([]byte(gearRiskYAML))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return tab
}

func TestBuildGearPlan(t *testing.T) {
	tab := gearTable(t)

	aggr := BuildGearPlan(tab, Aggressive)
	if aggr.HITLMode != "off" {
		t.Errorf("aggressive HITL mode = %q want off", aggr.HITLMode)
	}
	if !aggr.ToolGuard.Enabled || len(aggr.ToolGuard.Rules) == 0 {
		t.Errorf("aggressive should carry destructive toolguard rules: %+v", aggr.ToolGuard)
	}
	if _, err := toolguard.Compile(aggr.ToolGuard); err != nil {
		t.Errorf("aggressive toolguard config must compile: %v", err)
	}

	std := BuildGearPlan(tab, Standard)
	if std.HITLMode != "approval" {
		t.Errorf("standard HITL mode = %q want approval", std.HITLMode)
	}
	if !contains(std.ToolWhitelist, "nmap") || !contains(std.ToolWhitelist, "subfinder") {
		t.Errorf("standard whitelist should hold recon tools: %v", std.ToolWhitelist)
	}
	if contains(std.ToolWhitelist, "sqlmap") || contains(std.ToolWhitelist, "webshell_exec") {
		t.Errorf("standard whitelist must not hold non-recon: %v", std.ToolWhitelist)
	}
	if std.ToolGuard.Enabled {
		t.Errorf("standard should not hard-block via toolguard (human-in-loop): %+v", std.ToolGuard)
	}

	cau := BuildGearPlan(tab, Cautious)
	if cau.HITLMode != "approval" || len(cau.ToolWhitelist) != 0 {
		t.Errorf("cautious should be approval + empty whitelist: mode=%q wl=%v", cau.HITLMode, cau.ToolWhitelist)
	}
}

func TestAggressiveGuardBlocksDestructiveNotRecon(t *testing.T) {
	tab := gearTable(t)
	plan := BuildGearPlan(tab, Aggressive)
	pol, err := toolguard.Compile(plan.ToolGuard)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	if m := pol.Check("webshell_exec", nil); m == nil {
		t.Error("aggressive guard should block webshell_exec")
	}
	if m := pol.Check("c2_task", nil); m == nil {
		t.Error("aggressive guard should block c2_task")
	}
	if m := pol.Check("cua-driver::click", map[string]interface{}{"x": "1"}); m == nil {
		t.Error("aggressive guard should block cua-driver::* family")
	}
	if m := pol.Check("nmap", map[string]interface{}{"target": "10.0.0.1"}); m != nil {
		t.Errorf("aggressive guard must NOT block recon nmap, got %q", m.Message)
	}
	// 参数值里恰好出现 destructive 工具名也不应误伤 (规则锚定工具名候选)
	if m := pol.Check("nmap", map[string]interface{}{"target": "webshell_exec.example.com"}); m != nil {
		t.Errorf("rule must anchor on tool-name candidate, not arg values: %q", m.Message)
	}
}

func newTestController(t *testing.T, cfg *config.Config) *Controller {
	t.Helper()
	tab := gearTable(t)
	guard, err := toolguard.NewManager(toolguard.Config{Enabled: false, Rules: []toolguard.Rule{}})
	if err != nil {
		t.Fatalf("guard: %v", err)
	}
	ctl, _, err := NewController(tab, cfg, guard, Standard, false, nil)
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}
	return ctl
}

func TestApplyGearHotSwap(t *testing.T) {
	cfg := &config.Config{}
	ctl := newTestController(t, cfg)

	// 初始标准档: approval + recon 白名单
	if cfg.Hitl.DefaultMode != "approval" {
		t.Errorf("init mode = %q", cfg.Hitl.DefaultMode)
	}
	if !contains(cfg.Hitl.ToolWhitelist, "nmap") {
		t.Errorf("init whitelist = %v", cfg.Hitl.ToolWhitelist)
	}

	// 热切到激进: off + toolguard 拦 destructive
	if err := ctl.ApplyGear(Aggressive); err != nil {
		t.Fatalf("ApplyGear: %v", err)
	}
	if cfg.Hitl.DefaultMode != "off" {
		t.Errorf("after aggressive mode = %q want off", cfg.Hitl.DefaultMode)
	}
	if ctl.Gear() != Aggressive {
		t.Errorf("gear = %q", ctl.Gear())
	}

	// 热切到谨慎: approval + 空白名单
	if err := ctl.ApplyGear(Cautious); err != nil {
		t.Fatalf("ApplyGear cautious: %v", err)
	}
	if cfg.Hitl.DefaultMode != "approval" || len(cfg.Hitl.ToolWhitelist) != 0 {
		t.Errorf("cautious: mode=%q wl=%v", cfg.Hitl.DefaultMode, cfg.Hitl.ToolWhitelist)
	}
}

func TestWrapAuthorizerScope(t *testing.T) {
	cfg := &config.Config{}
	ctl := newTestController(t, cfg)

	innerErr := errors.New("RBAC: forbidden")
	innerCalled := 0
	inner := func(_ context.Context, _ string, _ map[string]interface{}) error {
		innerCalled++
		return nil
	}
	wrapped := ctl.WrapAuthorizer(inner)

	// scope 关: 任何目标放行
	if err := wrapped(context.Background(), "nmap", map[string]interface{}{"target": "8.8.8.8"}); err != nil {
		t.Errorf("scope off should allow: %v", err)
	}

	// 开 scope 到 10.0.1.0/24
	ctl.SetScope(true, []string{"10.0.1.0/24"})
	if err := wrapped(context.Background(), "nmap", map[string]interface{}{"target": "10.0.1.9"}); err != nil {
		t.Errorf("in-scope should allow: %v", err)
	}
	err := wrapped(context.Background(), "nmap", map[string]interface{}{"target": "8.8.8.8"})
	if err == nil {
		t.Fatal("out-of-scope should be blocked")
	}
	var oos OutOfScopeError
	if !errors.As(err, &oos) {
		t.Fatalf("expected OutOfScopeError, got %T: %v", err, err)
	}
	if !strings.Contains(err.Error(), "8.8.8.8") || !strings.Contains(err.Error(), "scope") {
		t.Errorf("block reason not readable: %v", err)
	}

	// inner(RBAC)错误要原样透传, scope 不越过它
	innerBad := ctl.WrapAuthorizer(func(_ context.Context, _ string, _ map[string]interface{}) error {
		return innerErr
	})
	if err := innerBad(context.Background(), "nmap", map[string]interface{}{"target": "10.0.1.9"}); !errors.Is(err, innerErr) {
		t.Errorf("inner RBAC error must pass through, got %v", err)
	}
	_ = innerCalled
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// 阶段六 item6: CUA 窗口护栏并进每个档位预设, 切档不被 emptyGuard/destructiveGuard 冲掉。
func TestCUAWindowGuardSurvivesGearSwitch(t *testing.T) {
	cfg := &config.Config{}
	tab := gearTable(t)
	guard, err := toolguard.NewManager(toolguard.Config{Enabled: false, Rules: []toolguard.Rule{}})
	if err != nil {
		t.Fatalf("guard: %v", err)
	}
	ctl, _, err := NewController(tab, cfg, guard, Standard, false, nil)
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}

	tru := true
	if err := ctl.SetCUAWindowRules([]CUAWindowGuardRule{
		{Name: "禁网银", Windows: []string{"Online Banking"}, Enabled: &tru},
	}); err != nil {
		t.Fatalf("SetCUAWindowRules: %v", err)
	}

	// 一次模拟 CUA 点击"Online Banking"窗口的调用参数。
	args := map[string]interface{}{"action": "click", "window": "Online Banking Portal"}

	for _, g := range []Gear{Standard, Cautious, Aggressive, Standard} {
		if err := ctl.ApplyGear(g); err != nil {
			t.Fatalf("ApplyGear %s: %v", g, err)
		}
		if m := guard.Check("cua-driver::click", args); m == nil {
			t.Fatalf("档位 %s: CUA 窗口护栏被冲掉了, 期望拦截 Online Banking", g)
		}
	}

	// 清空护栏后不再拦。
	if err := ctl.SetCUAWindowRules(nil); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if m := guard.Check("cua-driver::click", args); m != nil {
		t.Fatalf("清空后仍拦截: %v", m)
	}
	if ctl.Status().CUAWindowRules != 0 {
		t.Errorf("清空后计数非 0: %d", ctl.Status().CUAWindowRules)
	}
}

// 阶段六 item3: OnGearChange 回调在 ApplyGear 成功后触发, 带正确档位。
func TestOnGearChangeCallback(t *testing.T) {
	cfg := &config.Config{}
	ctl := newTestController(t, cfg)
	var got []Gear
	ctl.OnGearChange(func(g Gear) { got = append(got, g) })

	if err := ctl.ApplyGear(Aggressive); err != nil {
		t.Fatalf("ApplyGear: %v", err)
	}
	if err := ctl.ApplyGear(Cautious); err != nil {
		t.Fatalf("ApplyGear: %v", err)
	}
	if len(got) != 2 || got[0] != Aggressive || got[1] != Cautious {
		t.Fatalf("回调序列 = %v, 期望 [aggressive cautious]", got)
	}
}
