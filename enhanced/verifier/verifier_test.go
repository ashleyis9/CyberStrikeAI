package verifier

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"

	"cyberstrike-ai/enhanced/logsan"
	"cyberstrike-ai/enhanced/sandbox"
)

func procSandbox() *sandbox.Sandbox {
	return sandbox.New(sandbox.Policy{
		PreferProcess:         true,
		AllowProcessFallback:  true,
		DefaultTimeout:        10 * time.Second,
		DefaultMaxOutputBytes: 1 << 16,
	})
}

// 空计划: 按不通过处理 (防无验收直接交付)。
func TestEmptyPlanFails(t *testing.T) {
	v := New(nil, nil, nil)
	rep := v.Verify(context.Background(), Plan{}, Evidence{})
	if rep.Passed || rep.Overall != StatusError {
		t.Fatalf("空计划应不通过, 得 passed=%v overall=%s", rep.Passed, rep.Overall)
	}
}

// assert: 包含/不包含/正则/最小长度, 全满足则 PASS。
func TestAssertPass(t *testing.T) {
	v := New(nil, nil, nil)
	plan := Plan{Checks: []Check{{
		Name: "报告内容校验", Kind: KindAssert,
		Assert: &AssertSpec{
			Target:      "report",
			Contains:    []string{"CVE-2024", "已验证"},
			NotContains: []string{"error", "误报"},
			Regex:       []string{`\bHIGH\b`},
			MinLen:      10,
		},
	}}}
	ev := Evidence{Text: map[string]string{"report": "CVE-2024-1234 风险 HIGH, 已验证可利用。"}}
	rep := v.Verify(context.Background(), plan, ev)
	if !rep.Passed {
		t.Fatalf("断言应全满足, 却未通过: %+v", rep.Results)
	}
}

// assert 失败: 缺必含子串。
func TestAssertFail(t *testing.T) {
	v := New(nil, nil, nil)
	plan := Plan{Checks: []Check{{
		Name: "x", Kind: KindAssert,
		Assert: &AssertSpec{Target: "stdout", Contains: []string{"SUCCESS"}},
	}}}
	rep := v.Verify(context.Background(), plan, Evidence{Text: map[string]string{"stdout": "failed"}})
	if rep.Passed || rep.Overall != StatusFail {
		t.Fatalf("应 FAIL, 得 %+v", rep)
	}
}

// 目标证据不存在 -> FAIL。
func TestAssertMissingTarget(t *testing.T) {
	v := New(nil, nil, nil)
	plan := Plan{Checks: []Check{{Name: "x", Kind: KindAssert, Assert: &AssertSpec{Target: "nope"}}}}
	rep := v.Verify(context.Background(), plan, Evidence{Text: map[string]string{"stdout": "x"}})
	if rep.Passed {
		t.Fatal("目标缺失应 FAIL")
	}
}

// script: 退出码 0 => PASS。
func TestScriptPass(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("类 Unix 专用")
	}
	v := New(procSandbox(), nil, nil)
	plan := Plan{Checks: []Check{{
		Name: "verify 脚本", Kind: KindScript,
		Script: &ScriptSpec{Cmd: "sh", Args: []string{"verify.sh"}, ScriptFile: "verify.sh", ScriptBody: "echo ok; exit 0"},
	}}}
	rep := v.Verify(context.Background(), plan, Evidence{})
	if !rep.Passed {
		t.Fatalf("退出码0应通过: %+v", rep.Results)
	}
	if rep.Results[0].ExitCode == nil || *rep.Results[0].ExitCode != 0 {
		t.Fatalf("应记录退出码0")
	}
}

// script: 非期望退出码 => FAIL。
func TestScriptFail(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("类 Unix 专用")
	}
	v := New(procSandbox(), nil, nil)
	plan := Plan{Checks: []Check{{
		Name: "verify", Kind: KindScript,
		Script: &ScriptSpec{Cmd: "sh", Args: []string{"-c", "exit 3"}},
	}}}
	rep := v.Verify(context.Background(), plan, Evidence{})
	if rep.Passed {
		t.Fatalf("退出码3应 FAIL: %+v", rep.Results)
	}
}

// script: 自定义期望退出码。
func TestScriptCustomExpectExit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("类 Unix 专用")
	}
	v := New(procSandbox(), nil, nil)
	plan := Plan{Checks: []Check{{
		Name: "verify", Kind: KindScript,
		Script: &ScriptSpec{Cmd: "sh", Args: []string{"-c", "exit 2"}, ExpectExit: 2},
	}}}
	rep := v.Verify(context.Background(), plan, Evidence{})
	if !rep.Passed {
		t.Fatalf("退出码2==期望2应通过: %+v", rep.Results)
	}
}

// script 但未配置沙箱 -> ERROR。
func TestScriptNoSandbox(t *testing.T) {
	v := New(nil, nil, nil)
	plan := Plan{Checks: []Check{{Name: "x", Kind: KindScript, Script: &ScriptSpec{Cmd: "sh"}}}}
	rep := v.Verify(context.Background(), plan, Evidence{})
	if rep.Overall != StatusError {
		t.Fatalf("无沙箱应 ERROR, 得 %s", rep.Overall)
	}
}

// audit: 注入通过的评审器 => PASS; 评审器拿到证据上下文。
func TestAuditPass(t *testing.T) {
	var gotEvidence string
	audit := func(ctx context.Context, prompt, ev string) (bool, string, error) {
		gotEvidence = ev
		return true, "PoC 真实触发", nil
	}
	v := New(nil, audit, nil)
	plan := Plan{Checks: []Check{{Name: "AI评审", Kind: KindAudit, Audit: &AuditSpec{Prompt: "确认非误报"}}}}
	rep := v.Verify(context.Background(), plan, Evidence{Text: map[string]string{"poc": "返回了 5 行用户数据"}})
	if !rep.Passed {
		t.Fatalf("评审通过应 PASS: %+v", rep.Results)
	}
	if !strings.Contains(gotEvidence, "5 行用户数据") {
		t.Fatalf("评审器未拿到证据: %q", gotEvidence)
	}
}

// audit: 评审器出错 => ERROR; 未注入 => ERROR。
func TestAuditErrors(t *testing.T) {
	v := New(nil, func(ctx context.Context, p, e string) (bool, string, error) {
		return false, "", errors.New("llm 超时")
	}, nil)
	rep := v.Verify(context.Background(), Plan{Checks: []Check{{Name: "a", Kind: KindAudit, Audit: &AuditSpec{Prompt: "x"}}}}, Evidence{})
	if rep.Overall != StatusError {
		t.Fatalf("评审出错应 ERROR")
	}
	v2 := New(nil, nil, nil)
	rep2 := v2.Verify(context.Background(), Plan{Checks: []Check{{Name: "a", Kind: KindAudit, Audit: &AuditSpec{Prompt: "x"}}}}, Evidence{})
	if rep2.Overall != StatusError {
		t.Fatalf("未注入评审器应 ERROR")
	}
}

// 可选项失败不阻断整体。
func TestOptionalDoesNotBlock(t *testing.T) {
	v := New(nil, nil, nil)
	plan := Plan{Checks: []Check{
		{Name: "必过", Kind: KindAssert, Assert: &AssertSpec{Target: "s", Contains: []string{"ok"}}},
		{Name: "可选", Kind: KindAssert, Optional: true, Assert: &AssertSpec{Target: "s", Contains: []string{"bonus"}}},
	}}
	rep := v.Verify(context.Background(), plan, Evidence{Text: map[string]string{"s": "ok"}})
	if !rep.Passed {
		t.Fatalf("可选项失败不应阻断整体: %+v", rep.Results)
	}
}

// 多项组合: 一个 FAIL 则整体不通过。
func TestAggregateFail(t *testing.T) {
	v := New(nil, nil, nil)
	plan := Plan{Checks: []Check{
		{Name: "a", Kind: KindAssert, Assert: &AssertSpec{Target: "s", Contains: []string{"ok"}}},
		{Name: "b", Kind: KindAssert, Assert: &AssertSpec{Target: "s", Contains: []string{"missing"}}},
	}}
	rep := v.Verify(context.Background(), plan, Evidence{Text: map[string]string{"s": "ok"}})
	if rep.Passed {
		t.Fatal("有必须项 FAIL 应整体不通过")
	}
}

// 报告脱敏: 证据里的密钥不应原样出现在报告 detail/summary。
func TestReportSanitized(t *testing.T) {
	san := logsan.New()
	san.AddLiteral("SUPERSECRETKEY123456")
	v := New(nil, nil, san)
	plan := Plan{Checks: []Check{{Name: "x", Kind: KindAssert, Assert: &AssertSpec{Target: "s", Contains: []string{"NOPE"}}}}}
	// detail 会回显 contains 的子串; 这里把密钥放进一个会被回显的位置。
	plan.Checks[0].Assert.Contains = []string{"SUPERSECRETKEY123456"}
	rep := v.Verify(context.Background(), plan, Evidence{Text: map[string]string{"s": "x"}})
	for _, r := range rep.Results {
		if strings.Contains(r.Detail, "SUPERSECRETKEY123456") {
			t.Fatalf("报告未脱敏: %q", r.Detail)
		}
	}
}
