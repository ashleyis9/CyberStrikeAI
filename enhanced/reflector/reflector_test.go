package reflector

import (
	"testing"
	"time"
)

func act(tool, args string, ok bool, prog string) Action {
	return Action{Tool: tool, Args: args, Success: ok, ProgressKey: prog}
}

// 正常推进: 每步都是不同动作且带新进展, 应始终 Continue。
func TestContinueOnHealthyProgress(t *testing.T) {
	r := New(DefaultConfig())
	for i := 0; i < 20; i++ {
		d := r.Observe(Action{Tool: "scan", Args: string(rune('a' + i)), Success: true, ProgressKey: string(rune('A' + i))})
		if d.Verdict != Continue {
			t.Fatalf("step %d: 期望 Continue, 得到 %s (%s)", i, d.Verdict, d.Reason)
		}
	}
}

// 同一动作重复: 先 ChangeStrategy 再 Halt。
func TestRepeatEscalates(t *testing.T) {
	cfg := DefaultConfig()
	r := New(cfg)
	var sawChange, sawHalt bool
	for i := 0; i < cfg.RepeatHaltThreshold+1; i++ {
		d := r.Observe(act("nmap", "-sV 10.0.0.1", true, ""))
		switch {
		case i+1 == cfg.RepeatChangeThreshold:
			if d.Verdict != ChangeStrategy {
				t.Fatalf("第 %d 次重复期望 ChangeStrategy, 得 %s", i+1, d.Verdict)
			}
			sawChange = true
		case i+1 >= cfg.RepeatHaltThreshold:
			if d.Verdict != Halt {
				t.Fatalf("第 %d 次重复期望 Halt, 得 %s", i+1, d.Verdict)
			}
			sawHalt = true
		}
	}
	if !sawChange || !sawHalt {
		t.Fatalf("未同时观察到 ChangeStrategy(%v) 和 Halt(%v)", sawChange, sawHalt)
	}
}

// 错误连发触发熔断。
func TestErrorStreakHalts(t *testing.T) {
	cfg := DefaultConfig()
	r := New(cfg)
	var d Decision
	// 用不同指纹避免重复检测抢先触发, 只测错误连发。
	for i := 0; i < cfg.ErrorStreakHalt; i++ {
		d = r.Observe(act("exploit", string(rune('a'+i)), false, ""))
	}
	if d.Verdict != Halt || d.Signal != "error_streak" {
		t.Fatalf("期望 error_streak Halt, 得 %s/%s", d.Verdict, d.Signal)
	}
	// 一次成功应清零错误连发 — 用新实例验证恢复语义。
	r2 := New(cfg)
	r2.Observe(act("a", "1", false, ""))
	r2.Observe(act("b", "2", false, ""))
	d2 := r2.Observe(act("c", "3", true, "P")) // 成功, 清零
	if d2.Metrics.ErrorStreak != 0 {
		t.Fatalf("成功后错误连发应清零, 得 %d", d2.Metrics.ErrorStreak)
	}
}

// 无进展连发: 成功但 ProgressKey 一直不变。
func TestNoProgressHalts(t *testing.T) {
	cfg := DefaultConfig()
	r := New(cfg)
	var d Decision
	// 首个动作建立进展基线 (不算无进展), 故需 NoProgressHalt+1 步才熔断。
	for i := 0; i <= cfg.NoProgressHalt; i++ {
		// 不同指纹 (避免重复/振荡抢先), 成功, 但进展键恒定。
		d = r.Observe(act("probe", string(rune('a'+i)), true, "SAME"))
	}
	if d.Verdict != Halt || d.Signal != "no_progress" {
		t.Fatalf("期望 no_progress Halt, 得 %s/%s (noProgRun=%d)", d.Verdict, d.Signal, d.Metrics.NoProgressRun)
	}
}

// 振荡: 在 A/B 两个动作间来回, 应 ChangeStrategy。
func TestOscillationDetected(t *testing.T) {
	cfg := DefaultConfig()
	cfg.RepeatChangeThreshold = 0 // 关掉重复检测, 隔离振荡
	cfg.RepeatHaltThreshold = 0
	r := New(cfg)
	var got Verdict
	seq := []string{"A", "B", "A", "B", "A", "B", "A", "B"}
	for i, s := range seq {
		d := r.Observe(act(s, "", true, "p"+string(rune('a'+i)))) // 带新进展, 隔离无进展检测
		got = d.Verdict
		if d.Signal == "oscillation" && d.Verdict == ChangeStrategy {
			return // 命中
		}
	}
	t.Fatalf("未检测到振荡, 末次裁决=%s", got)
}

// 总量熔断。
func TestMaxActionsHalts(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxActions = 5
	r := New(cfg)
	var d Decision
	for i := 0; i < 5; i++ {
		d = r.Observe(act("t", string(rune('a'+i)), true, string(rune('A'+i))))
	}
	if d.Verdict != Halt || d.Signal != "max_actions" {
		t.Fatalf("期望 max_actions Halt, 得 %s/%s", d.Verdict, d.Signal)
	}
}

// 时长熔断。
func TestWallClockHalts(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxWallClock = time.Minute
	r := New(cfg)
	base := time.Now()
	d := r.Observe(Action{Tool: "a", Success: true, ProgressKey: "P1", At: base})
	if d.Verdict != Continue {
		t.Fatalf("首步应 Continue")
	}
	d = r.Observe(Action{Tool: "b", Success: true, ProgressKey: "P2", At: base.Add(2 * time.Minute)})
	if d.Verdict != Halt || d.Signal != "wall_clock" {
		t.Fatalf("期望 wall_clock Halt, 得 %s/%s", d.Verdict, d.Signal)
	}
}

// 熔断粘滞: Halt 后持续 Halt, Reset 后恢复。
func TestTrippedStickyUntilReset(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxActions = 2
	r := New(cfg)
	r.Observe(act("a", "1", true, "A"))
	d := r.Observe(act("b", "2", true, "B"))
	if d.Verdict != Halt {
		t.Fatalf("第二步应触发总量熔断")
	}
	// 再来一个健康动作, 仍应 Halt。
	d = r.Observe(act("c", "3", true, "C"))
	if d.Verdict != Halt || d.Signal != "tripped" {
		t.Fatalf("熔断应粘滞, 得 %s/%s", d.Verdict, d.Signal)
	}
	r.Reset()
	d = r.Observe(act("d", "4", true, "D"))
	if d.Verdict != Continue {
		t.Fatalf("Reset 后应恢复 Continue, 得 %s", d.Verdict)
	}
}

// 档位预设: 谨慎档阈值应比激进档更紧。
func TestGearPresets(t *testing.T) {
	ag := ConfigForGear("aggressive")
	ca := ConfigForGear("cautious")
	st := ConfigForGear("standard")
	if !(ca.RepeatHaltThreshold < st.RepeatHaltThreshold && st.RepeatHaltThreshold < ag.RepeatHaltThreshold) {
		t.Fatalf("重复熔断阈值应 谨慎<标准<激进, 得 %d/%d/%d", ca.RepeatHaltThreshold, st.RepeatHaltThreshold, ag.RepeatHaltThreshold)
	}
	if !(ca.MaxWallClock < st.MaxWallClock && st.MaxWallClock < ag.MaxWallClock) {
		t.Fatalf("时长上限应 谨慎<标准<激进")
	}
	if _, ok := ConfigForGear("不存在").sanitize(), true; !ok {
		_ = ag
	}
}

// sanitize: Halt<Change 时应抬升 Halt。
func TestSanitizeFixesInversions(t *testing.T) {
	c := Config{RepeatChangeThreshold: 8, RepeatHaltThreshold: 3, HistoryCap: 0, OscillationWindow: 10}.sanitize()
	if c.RepeatHaltThreshold < c.RepeatChangeThreshold {
		t.Fatalf("sanitize 未修正 Halt<Change")
	}
	if c.HistoryCap < c.OscillationWindow {
		t.Fatalf("HistoryCap 应至少容纳振荡窗口")
	}
}

// Manager: 不同 ID 相互独立, 默认配置热切同步到已有实例。
func TestManagerIsolationAndSync(t *testing.T) {
	m := NewManager(DefaultConfig())
	m.Observe("task-1", act("a", "1", true, "A"))
	m.Observe("task-2", act("b", "2", true, "B"))
	if len(m.Snapshots()) != 2 {
		t.Fatalf("应有 2 个任务线")
	}
	m.SetDefaultConfig(ConfigForGear("cautious"))
	if got := m.Get("task-1").Config().RepeatHaltThreshold; got != ConfigForGear("cautious").RepeatHaltThreshold {
		t.Fatalf("热切默认配置未同步到已有实例, 得 %d", got)
	}
	m.Remove("task-1")
	if len(m.Snapshots()) != 1 {
		t.Fatalf("Remove 后应剩 1 个")
	}
}

func TestNormalizeSignature(t *testing.T) {
	if got := normalizeSignature("  nmap  scan ", " -sV   10.0.0.1 "); got != "nmap scan|-sV 10.0.0.1" {
		t.Fatalf("归一化结果异常: %q", got)
	}
	if got := normalizeSignature("tool", ""); got != "tool" {
		t.Fatalf("空参数应只留工具名, 得 %q", got)
	}
}
