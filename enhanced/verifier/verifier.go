// Package verifier 是 CyberStrike 二开 enhanced 层的"交付验收"组件
// (用户核心诉求, 定稿方案 v2 §7 唯一全新设计, 阶段四第 3 块)。
//
// 定位: 挂在"推送/交付完成"之前当闸门 —— 只有验收 PASS 才算真正交付。
// 配合 Reflector(继续/熔断) 与 sandbox(安全地跑 verify 脚本): Reflector 管"别卡死",
// verifier 管"产出到底对不对"。
//
// 支持三种验收标准 (可组合, 借鉴 BugHunter 的 verifier.py / cbh triage /
// pentest-verification 技能思路):
//   - assert: 对证据做断言 (包含/不包含/正则/最小长度)。零外部依赖, 最快。
//   - script: 在 sandbox 里跑一段 verify 脚本, 按退出码判定 (0=PASS, 或自定义期望码)。
//   - audit:  交给 audit_agent (AI 评审) 判定 PASS/FAIL, 需注入 AuditFunc。
//
// 聚合语义: 所有"必须项"(非 Optional) 全 PASS 才整体 PASS; 任一必须项 FAIL/ERROR 则整体不通过。
// 报告输出前经 logsan 脱敏。纯库, 不 import 主循环。
package verifier

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"cyberstrike-ai/enhanced/logsan"
	"cyberstrike-ai/enhanced/sandbox"
)

// Status 是单项或整体验收结论。
type Status string

const (
	StatusPass    Status = "pass"
	StatusFail    Status = "fail"
	StatusError   Status = "error"   // 验收过程本身出错 (脚本启动失败、无审计器等)
	StatusSkipped Status = "skipped" // 可选项未运行或条件不满足
)

// CheckKind 是验收项类型。
type CheckKind string

const (
	KindAssert CheckKind = "assert"
	KindScript CheckKind = "script"
	KindAudit  CheckKind = "audit"
)

// Evidence 是交付证据, 验收项据此判定。
type Evidence struct {
	// Text 命名文本证据 (如 "stdout"、"report"、"poc_output")。assert 的 Target 指向其键。
	Text map[string]string `json:"text"`
	// Values 命名标量 (如 "status_code"="200")。
	Values map[string]string `json:"values"`
	// Files 交给 script 验收时投喂进沙箱工作目录的文件 (相对路径 -> 内容)。
	Files map[string]string `json:"files"`
}

// AssertSpec 是断言验收配置。
type AssertSpec struct {
	// Target 指向 Evidence.Text 的键; 空时默认 "stdout"。
	Target string `json:"target"`
	// Contains 目标文本必须包含的全部子串。
	Contains []string `json:"contains"`
	// NotContains 目标文本必须不包含的子串 (如报错关键词)。
	NotContains []string `json:"not_contains"`
	// Regex 目标文本必须全部匹配的正则。
	Regex []string `json:"regex"`
	// MinLen 目标文本最小长度 (防空交付)。
	MinLen int `json:"min_len"`
}

// ScriptSpec 是脚本验收配置 (在 sandbox 里执行)。
type ScriptSpec struct {
	Cmd  string   `json:"cmd"`  // 解释器/可执行文件, 如 "python3"、"sh"
	Args []string `json:"args"` // 参数, 如 ["verify.py"]
	// ScriptFile+ScriptBody: 把脚本正文写进沙箱工作目录的该文件 (便于 Args 引用)。
	ScriptFile string   `json:"script_file"`
	ScriptBody string   `json:"script_body"`
	Stdin      string   `json:"stdin"`
	Env        []string `json:"env"`
	// ExpectExit 期望退出码 (默认 0)。
	ExpectExit int `json:"expect_exit"`
	// Network 是否申请网络 (还需沙箱档位总闸放开)。
	Network bool `json:"network"`
	// Timeout 单脚本超时; <=0 用沙箱档位默认。
	Timeout time.Duration `json:"timeout_ns"`
}

// AuditSpec 是 AI 评审验收配置。
type AuditSpec struct {
	// Prompt 评审要点 (如"确认该 SQL 注入 PoC 真实触发了数据返回, 而非误报")。
	Prompt string `json:"prompt"`
	// EvidenceKeys 要喂给评审的 Evidence.Text 键 (空=全部文本证据)。
	EvidenceKeys []string `json:"evidence_keys"`
}

// Check 是一个验收项。按 Kind 取对应的 *Spec。
type Check struct {
	Name   string      `json:"name"`
	Kind   CheckKind   `json:"kind"`
	Assert *AssertSpec `json:"assert,omitempty"`
	Script *ScriptSpec `json:"script,omitempty"`
	Audit  *AuditSpec  `json:"audit,omitempty"`
	// Optional 为真时该项不阻断整体结论 (FAIL 仅记为告警)。
	Optional bool `json:"optional"`
}

// Plan 是一次交付验收的全部项。
type Plan struct {
	Checks []Check `json:"checks"`
}

// CheckResult 是单项验收结果。
type CheckResult struct {
	Name     string    `json:"name"`
	Kind     CheckKind `json:"kind"`
	Status   Status    `json:"status"`
	Optional bool      `json:"optional"`
	Detail   string    `json:"detail"`              // 人类可读的中文结论 (已脱敏)
	ExitCode *int      `json:"exit_code,omitempty"` // script 项的退出码
}

// Report 是整体验收报告。
type Report struct {
	Passed   bool          `json:"passed"` // 是否可放行交付
	Overall  Status        `json:"overall"`
	Summary  string        `json:"summary"` // 一句话结论 (已脱敏)
	Results  []CheckResult `json:"results"`
	Duration time.Duration `json:"duration_ns"`
}

// AuditFunc 是 audit_agent 评审回调。返回 (是否通过, 原因, 过程错误)。
// 由 app.go 在启动时用项目已有的 HITL audit_agent / 子代理能力注入 (未注入则 audit 项报 ERROR)。
type AuditFunc func(ctx context.Context, prompt, evidence string) (pass bool, reason string, err error)

// Verifier 执行验收。持有沙箱 (跑 script 项)、可选审计器、脱敏器。
type Verifier struct {
	sb    *sandbox.Sandbox
	audit AuditFunc
	san   *logsan.Sanitizer
}

// New 创建验收器。sb 为空时 script 项会报 ERROR; audit 为空时 audit 项会报 ERROR。
// san 为空时用一个新的默认脱敏器。
func New(sb *sandbox.Sandbox, audit AuditFunc, san *logsan.Sanitizer) *Verifier {
	if san == nil {
		san = logsan.New()
	}
	return &Verifier{sb: sb, audit: audit, san: san}
}

// SetAudit 热切审计器。
func (v *Verifier) SetAudit(a AuditFunc) { v.audit = a }

// Verify 执行整个计划并汇总。这是"交付闸门": 调用方应仅在 Report.Passed 为真时才放行推送。
func (v *Verifier) Verify(ctx context.Context, plan Plan, ev Evidence) Report {
	start := time.Now()
	rep := Report{Overall: StatusPass, Passed: true}

	if len(plan.Checks) == 0 {
		rep.Overall = StatusError
		rep.Passed = false
		rep.Summary = "验收计划为空: 未定义任何验收项, 按'不通过'处理 (防止无验收直接交付)"
		rep.Duration = time.Since(start)
		return rep
	}

	var failed, errored int
	for _, chk := range plan.Checks {
		res := v.runCheck(ctx, chk, ev)
		rep.Results = append(rep.Results, res)
		if res.Status == StatusPass || res.Status == StatusSkipped || res.Optional {
			if res.Optional && (res.Status == StatusFail || res.Status == StatusError) {
				// 可选项失败不阻断, 但在摘要里体现。
			}
			continue
		}
		switch res.Status {
		case StatusFail:
			failed++
		case StatusError:
			errored++
		}
	}

	switch {
	case errored > 0 && failed > 0:
		rep.Overall, rep.Passed = StatusError, false
	case errored > 0:
		rep.Overall, rep.Passed = StatusError, false
	case failed > 0:
		rep.Overall, rep.Passed = StatusFail, false
	default:
		rep.Overall, rep.Passed = StatusPass, true
	}
	rep.Summary = v.san.Sanitize(summarize(rep, failed, errored))
	rep.Duration = time.Since(start)
	return rep
}

func summarize(rep Report, failed, errored int) string {
	total := len(rep.Results)
	if rep.Passed {
		return fmt.Sprintf("交付验收通过: %d 项全部满足, 可放行推送", total)
	}
	return fmt.Sprintf("交付验收未通过: 共 %d 项, 失败 %d 项, 验收过程出错 %d 项, 已拦截推送", total, failed, errored)
}

// runCheck 分发并执行单项。
func (v *Verifier) runCheck(ctx context.Context, chk Check, ev Evidence) CheckResult {
	res := CheckResult{Name: chk.Name, Kind: chk.Kind, Optional: chk.Optional}
	switch chk.Kind {
	case KindAssert:
		v.runAssert(chk, ev, &res)
	case KindScript:
		v.runScript(ctx, chk, ev, &res)
	case KindAudit:
		v.runAudit(ctx, chk, ev, &res)
	default:
		res.Status = StatusError
		res.Detail = fmt.Sprintf("未知验收类型: %q", chk.Kind)
	}
	res.Detail = v.san.Sanitize(res.Detail)
	return res
}

func (v *Verifier) runAssert(chk Check, ev Evidence, res *CheckResult) {
	spec := chk.Assert
	if spec == nil {
		res.Status, res.Detail = StatusError, "assert 验收项缺少 assert 配置"
		return
	}
	target := spec.Target
	if target == "" {
		target = "stdout"
	}
	text, ok := ev.Text[target]
	if !ok {
		res.Status, res.Detail = StatusFail, fmt.Sprintf("证据中不存在目标 %q", target)
		return
	}
	var fails []string
	if spec.MinLen > 0 && len(text) < spec.MinLen {
		fails = append(fails, fmt.Sprintf("长度 %d < 要求最小 %d", len(text), spec.MinLen))
	}
	for _, sub := range spec.Contains {
		if !strings.Contains(text, sub) {
			fails = append(fails, fmt.Sprintf("缺少必含子串 %q", sub))
		}
	}
	for _, sub := range spec.NotContains {
		if strings.Contains(text, sub) {
			fails = append(fails, fmt.Sprintf("出现了禁止子串 %q", sub))
		}
	}
	for _, expr := range spec.Regex {
		re, err := regexp.Compile(expr)
		if err != nil {
			fails = append(fails, fmt.Sprintf("正则 %q 非法: %v", expr, err))
			continue
		}
		if !re.MatchString(text) {
			fails = append(fails, fmt.Sprintf("未匹配正则 %q", expr))
		}
	}
	if len(fails) == 0 {
		res.Status, res.Detail = StatusPass, fmt.Sprintf("断言全部满足 (目标 %q)", target)
	} else {
		res.Status, res.Detail = StatusFail, "断言不满足: "+strings.Join(fails, "; ")
	}
}

func (v *Verifier) runScript(ctx context.Context, chk Check, ev Evidence, res *CheckResult) {
	spec := chk.Script
	if spec == nil {
		res.Status, res.Detail = StatusError, "script 验收项缺少 script 配置"
		return
	}
	if v.sb == nil {
		res.Status, res.Detail = StatusError, "未配置沙箱, 无法执行 script 验收"
		return
	}
	if strings.TrimSpace(spec.Cmd) == "" {
		res.Status, res.Detail = StatusError, "script.cmd 为空"
		return
	}
	// 组装沙箱文件: 证据文件 + 脚本正文。
	files := map[string]string{}
	for k, val := range ev.Files {
		files[k] = val
	}
	if spec.ScriptFile != "" && spec.ScriptBody != "" {
		files[spec.ScriptFile] = spec.ScriptBody
	}
	sp := sandbox.Spec{
		Cmd:     spec.Cmd,
		Args:    spec.Args,
		Stdin:   spec.Stdin,
		Env:     spec.Env,
		Files:   files,
		Network: spec.Network,
		Timeout: spec.Timeout,
	}
	sr, err := v.sb.Run(ctx, sp)
	if err != nil {
		res.Status, res.Detail = StatusError, "沙箱执行失败: "+err.Error()
		return
	}
	ec := sr.ExitCode
	res.ExitCode = &ec
	switch {
	case sr.TimedOut:
		res.Status, res.Detail = StatusFail, fmt.Sprintf("verify 脚本超时 (后端 %s)", sr.Backend)
	case sr.ExitCode == spec.ExpectExit:
		res.Status, res.Detail = StatusPass, fmt.Sprintf("verify 脚本退出码 %d 符合期望 (后端 %s)。输出: %s", sr.ExitCode, sr.Backend, snippet(sr.Stdout))
	default:
		res.Status, res.Detail = StatusFail, fmt.Sprintf("verify 脚本退出码 %d != 期望 %d (后端 %s)。stderr: %s", sr.ExitCode, spec.ExpectExit, sr.Backend, snippet(sr.Stderr))
	}
}

func (v *Verifier) runAudit(ctx context.Context, chk Check, ev Evidence, res *CheckResult) {
	spec := chk.Audit
	if spec == nil {
		res.Status, res.Detail = StatusError, "audit 验收项缺少 audit 配置"
		return
	}
	if v.audit == nil {
		res.Status, res.Detail = StatusError, "未注入 audit_agent 评审器, 无法执行 AI 评审验收"
		return
	}
	evText := collectEvidence(ev, spec.EvidenceKeys)
	pass, reason, err := v.audit(ctx, spec.Prompt, evText)
	if err != nil {
		res.Status, res.Detail = StatusError, "audit_agent 评审出错: "+err.Error()
		return
	}
	if pass {
		res.Status, res.Detail = StatusPass, "audit_agent 评审通过: "+reason
	} else {
		res.Status, res.Detail = StatusFail, "audit_agent 评审未通过: "+reason
	}
}

// collectEvidence 把指定 (或全部) 文本证据拼成给评审器的上下文。
func collectEvidence(ev Evidence, keys []string) string {
	var b strings.Builder
	write := func(k, val string) {
		b.WriteString("### ")
		b.WriteString(k)
		b.WriteString("\n")
		b.WriteString(val)
		b.WriteString("\n\n")
	}
	if len(keys) == 0 {
		for k, val := range ev.Text {
			write(k, val)
		}
	} else {
		for _, k := range keys {
			if val, ok := ev.Text[k]; ok {
				write(k, val)
			}
		}
	}
	for k, val := range ev.Values {
		write("value:"+k, val)
	}
	return b.String()
}

// snippet 截断过长输出, 便于放进报告 (真正脱敏在 runCheck 出口统一做)。
func snippet(s string) string {
	const max = 500
	s = strings.TrimSpace(s)
	if len(s) > max {
		return s[:max] + "…(截断)"
	}
	return s
}
