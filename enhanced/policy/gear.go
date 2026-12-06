package policy

import (
	"fmt"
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
	// cuaWindowRuleIDPrefix 是"按窗口/应用名"CUA 护栏规则的 ID 前缀 (阶段六 item6)。
	cuaWindowRuleIDPrefix = "enhanced-cua-window-"
)

// CUAWindowGuardRule 是一条"按窗口/应用名"的 CUA 图形操作护栏 (阶段六 item6)。
//
// 背景: 档位切换时, 标准/谨慎档用 emptyGuard、激进档用 destructiveGuard 整体替换 toolguard,
// 会把用户自加的"禁止 CUA 操作某些窗口/应用"的规则冲掉。本类型让这类护栏作为"持久规则"
// 并进每一个档位预设 (见 MergeWindowGuardRules), 从此切档不再丢失。
//
// 语义是 denylist (toolguard 是正则 Deny 引擎, Go RE2 无负向断言, 无法单条表达真正的
// "只允许这些窗口"白名单): 命中 Windows/Pattern 即拦。对"在线银行""密码管理器""生产控制台"
// 这类敏感窗口, 禁止任何工具触碰本就是期望行为。精确到"仅 CUA 工具"受 toolguard 候选串
// (工具名与参数分别成候选) 限制做不到单正则同时约束, 故匹配窗口/应用名出现处即拦,
// 这一点在部署文档里已说明。
type CUAWindowGuardRule struct {
	// ID 规则唯一标识 (省略则按序自动生成 enhanced-cua-window-N)。
	ID string `yaml:"id,omitempty" json:"id,omitempty"`
	// Name 人类可读名 (省略则用一个默认名)。
	Name string `yaml:"name,omitempty" json:"name,omitempty"`
	// Windows 要拦截的窗口/应用名字面量列表 (自动正则转义后或接, 大小写不敏感)。
	Windows []string `yaml:"windows,omitempty" json:"windows,omitempty"`
	// Pattern 高级: 直接给正则 (与 Windows 可同时给, 都会并入)。
	Pattern string `yaml:"pattern,omitempty" json:"pattern,omitempty"`
	// Message 命中时的中文提示 (省略用默认)。
	Message string `yaml:"message,omitempty" json:"message,omitempty"`
	// Enabled 省略 (nil) 视为 true。
	Enabled *bool `yaml:"enabled,omitempty" json:"enabled,omitempty"`
}

// CompileCUAWindowGuard 把高级的 CUAWindowGuardRule 列表编译成底层 toolguard.Rule 列表,
// 并整体做一次校验 (保证能被 toolguard.Compile 接受)。任一条非法则返回错误, 不污染现状。
func CompileCUAWindowGuard(rules []CUAWindowGuardRule) ([]toolguard.Rule, error) {
	out := make([]toolguard.Rule, 0, len(rules))
	for i, r := range rules {
		enabled := r.Enabled == nil || *r.Enabled

		var alts []string
		for _, w := range r.Windows {
			if w = strings.TrimSpace(w); w != "" {
				alts = append(alts, regexp.QuoteMeta(w))
			}
		}
		pattern := ""
		switch {
		case len(alts) > 0 && strings.TrimSpace(r.Pattern) != "":
			pattern = "(?i)(?:" + strings.Join(alts, "|") + ")|(?:" + strings.TrimSpace(r.Pattern) + ")"
		case len(alts) > 0:
			pattern = "(?i)(?:" + strings.Join(alts, "|") + ")"
		case strings.TrimSpace(r.Pattern) != "":
			pattern = strings.TrimSpace(r.Pattern)
		default:
			return nil, fmt.Errorf("CUA 窗口护栏规则[%d] 既没有 windows 也没有 pattern", i)
		}

		id := strings.TrimSpace(r.ID)
		if id == "" {
			id = fmt.Sprintf("%s%d", cuaWindowRuleIDPrefix, i+1)
		}
		name := strings.TrimSpace(r.Name)
		if name == "" {
			name = "CUA 窗口/应用名护栏"
		}
		msg := strings.TrimSpace(r.Message)
		if msg == "" {
			msg = "【CUA 窗口护栏 / 规则=" + name + "】检测到目标窗口/应用「{match}」在禁止清单内, 已拦截该图形操作。如确需操作: 调整 CUA 窗口护栏清单, 或改用隔离 VM 并由人工审批。"
		}
		out = append(out, toolguard.Rule{ID: id, Name: name, Enabled: enabled, Pattern: pattern, Message: msg})
	}
	// 整体校验 (含禁用规则): 任一非法则整体拒绝。
	if _, err := toolguard.Compile(toolguard.Config{Enabled: true, Rules: out}); err != nil {
		return nil, fmt.Errorf("CUA 窗口护栏规则校验失败: %w", err)
	}
	return out, nil
}

// MergeWindowGuardRules 把持久的 CUA 窗口护栏规则并进一个档位预设的 toolguard 配置 (阶段六 item6)。
// 这就是"并进 gear 预设"的落点: 无论哪个档位 (含 emptyGuard 的标准/谨慎档), 持久规则都保留,
// 从而切档不再冲掉。只要有任一启用规则, 整体 Enabled 置真。去重按规则 ID (持久规则优先保留)。
func MergeWindowGuardRules(base toolguard.Config, persistent []toolguard.Rule) toolguard.Config {
	if len(persistent) == 0 {
		return base
	}
	seen := make(map[string]struct{}, len(base.Rules)+len(persistent))
	merged := make([]toolguard.Rule, 0, len(base.Rules)+len(persistent))
	for _, r := range persistent {
		if _, ok := seen[r.ID]; ok {
			continue
		}
		seen[r.ID] = struct{}{}
		merged = append(merged, r)
	}
	for _, r := range base.Rules {
		if _, ok := seen[r.ID]; ok {
			continue
		}
		seen[r.ID] = struct{}{}
		merged = append(merged, r)
	}
	enabled := base.Enabled
	for _, r := range merged {
		if r.Enabled {
			enabled = true
			break
		}
	}
	return toolguard.Config{Enabled: enabled, Rules: merged}
}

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
