package policy

import (
	"regexp"
	"sort"
	"strings"

	"cyberstrike-ai/enhanced/risk"
	"cyberstrike-ai/internal/toolguard"
)

// Gear 是风控档位。三档本质 = 同一引擎挂三组固定预设。
type Gear string

const (
	// Aggressive 激进: 无人值守, 侦察+主动利用全自动; 仅硬拦 destructive(写盘/删改/
	// 对目标 RCE)。因为没有人在回路里, destructive 不能自动跑, 用 toolguard 直接拦。
	Aggressive Gear = "aggressive"
	// Standard 标准: 侦察类放行, state_change/destructive 走人审(有人在回路)。
	Standard Gear = "standard"
	// Cautious 谨慎: 几乎每个执行动作都过一遍人审。
	Cautious Gear = "cautious"
)

// 档位别名, 方便中文/简写输入。
var gearAliases = map[string]Gear{
	"aggressive": Aggressive, "激进": Aggressive, "aggr": Aggressive,
	"standard": Standard, "标准": Standard, "std": Standard, "normal": Standard,
	"cautious": Cautious, "谨慎": Cautious, "careful": Cautious, "safe": Cautious,
}

// ParseGear 规整档位输入。第二返回值表示是否识别。
func ParseGear(s string) (Gear, bool) {
	g, ok := gearAliases[strings.ToLower(strings.TrimSpace(s))]
	return g, ok
}

func (g Gear) Valid() bool {
	switch g {
	case Aggressive, Standard, Cautious:
		return true
	default:
		return false
	}
}

// GearPlan 是一个档位对应的三样上游配置, 由档位开关下发应用。
type GearPlan struct {
	Gear          Gear
	HITLMode      string           // off | approval | review_edit —— 写入 cfg.Hitl.DefaultMode
	ToolWhitelist []string         // 免审批白名单 —— 写入 cfg.Hitl.ToolWhitelist
	ToolGuard     toolguard.Config // toolguard 规则 —— Manager.Update
}

const (
	destructiveRuleID = "enhanced-gear-destructive"
	outOfNetRuleID    = "enhanced-gear-destructive-external"
)

// BuildGearPlan 用风险表把一个档位编译成 {HITL 模式, 免审批白名单, toolguard 规则}。
// 这是档位开关的核心: 纯数据映射, 不触发任何副作用 (副作用在 Controller.applyPlan)。
func BuildGearPlan(table *risk.Table, g Gear) GearPlan {
	plan := GearPlan{Gear: g}
	reconTools := table.ToolsByClass(risk.Recon)

	switch g {
	case Aggressive:
		// 无人值守: HITL 关; 侦察+state_change 自动跑; destructive 用 toolguard 硬拦。
		plan.HITLMode = "off"
		plan.ToolWhitelist = nil
		plan.ToolGuard = destructiveGuard(table)
	case Standard:
		// 有人在回路: 侦察免审批, 其余(state_change/destructive)走人审。
		// 不加 toolguard 硬拦 —— destructive 由人工在审批时决定, 更透明。
		plan.HITLMode = "approval"
		plan.ToolWhitelist = reconTools
		plan.ToolGuard = emptyGuard()
	case Cautious:
		// 几乎全走人审: 白名单近空(内置元工具仍由上游自动合并免审批)。
		plan.HITLMode = "approval"
		plan.ToolWhitelist = []string{}
		plan.ToolGuard = emptyGuard()
	}
	return plan
}

// emptyGuard 是"启用但无规则"的 toolguard 配置。关键: enabled 与 rules 都显式给出,
// 既满足上游校验 (tool_guard.go:23 要求两者同给), 又彻底盖掉上游默认的 .gov 规则,
// 让两开关成为唯一控制面 —— 这就是"接管上游风控"。
func emptyGuard() toolguard.Config {
	return toolguard.Config{Enabled: false, Rules: []toolguard.Rule{}}
}

// destructiveGuard 生成一条按工具名拦截 destructive 类工具的 toolguard 规则 (激进档用)。
// 规则锚定工具名 (^(?:a|b|...)$), 只命中"工具名"这个候选串, 不会误伤参数值。
func destructiveGuard(table *risk.Table) toolguard.Config {
	names := table.ToolsByClass(risk.Destructive)
	rules := make([]toolguard.Rule, 0, 2)
	if len(names) > 0 {
		quoted := make([]string, 0, len(names))
		for _, n := range names {
			quoted = append(quoted, regexp.QuoteMeta(n))
		}
		sort.Strings(quoted)
		rules = append(rules, toolguard.Rule{
			ID:      destructiveRuleID,
			Name:    "激进档·高危销毁类拦截",
			Enabled: true,
			Pattern: "(?i)^(?:" + strings.Join(quoted, "|") + ")$",
			Message: "【档位=激进 / 规则=高危销毁类拦截】工具「{match}」属 destructive(对目标 RCE/写盘/删改/C2 下发)。激进档为无人值守, 不自动执行销毁类动作, 已拦截。如确需执行: 切到「标准/谨慎」档由人工审批, 或临时在风险表调整该工具归类。",
		})
	}
	// 外部 MCP 中归为 destructive 的服务族 (如 cua-driver::*), 按前缀整族拦。
	extPrefixes := table.ExternalPrefixesByClass(risk.Destructive)
	if len(extPrefixes) > 0 {
		quoted := make([]string, 0, len(extPrefixes))
		for _, p := range extPrefixes {
			quoted = append(quoted, regexp.QuoteMeta(p))
		}
		sort.Strings(quoted)
		rules = append(rules, toolguard.Rule{
			ID:      outOfNetRuleID,
			Name:    "激进档·高危外部MCP族拦截",
			Enabled: true,
			Pattern: "(?i)^(?:" + strings.Join(quoted, "|") + ")" + regexp.QuoteMeta(risk.ExternalSeparator),
			Message: "【档位=激进 / 规则=高危外部MCP族】外部 MCP 工具「{match}…」(如 CUA 图形操作)归 destructive, 激进档无人值守已拦截。切到标准/谨慎档由人工审批后再用。",
		})
	}
	return toolguard.Config{Enabled: len(rules) > 0, Rules: rules}
}
