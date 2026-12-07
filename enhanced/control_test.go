package enhanced

import (
	"testing"

	"cyberstrike-ai/enhanced/policy"
	"cyberstrike-ai/enhanced/risk"
	"cyberstrike-ai/internal/toolguard"
)

// TestRealRiskTableLoads 加载仓库里真实的 enhanced/config/tool_risk.yaml,
// 既校验 YAML 无语法/归类错误, 也确保三档能据此编译出合法的 toolguard 规则。
func TestRealRiskTableLoads(t *testing.T) {
	tab, err := risk.Load("config/tool_risk.yaml")
	if err != nil {
		t.Fatalf("加载真实风险表失败: %v", err)
	}
	if tab.Len() < 80 {
		t.Errorf("已归类工具数 = %d, 预期 ≥80", tab.Len())
	}
	// 关键工具归类抽检
	checks := map[string]risk.Class{
		"nmap":          risk.Recon,
		"masscan":       risk.Recon,
		"sqlmap":        risk.StateChange,
		"metasploit":    risk.StateChange,
		"webshell_exec": risk.Destructive,
		"c2_task":       risk.Destructive,
	}
	for tool, want := range checks {
		if got := tab.ClassOf(tool); got != want {
			t.Errorf("ClassOf(%q)=%q want %q", tool, got, want)
		}
	}
	// 外部 CUA 族默认高危
	if tab.ClassOf("cua-driver::screenshot") != risk.Destructive {
		t.Error("cua-driver::* 应归 destructive")
	}

	// 三档都要能编译出合法 toolguard 配置
	for _, g := range []policy.Gear{policy.Aggressive, policy.Standard, policy.Cautious} {
		plan := policy.BuildGearPlan(tab, g)
		if _, err := toolguard.Compile(plan.ToolGuard); err != nil {
			t.Errorf("档位 %s 的 toolguard 配置非法: %v", g, err)
		}
	}

	if len(tab.Debatables()) == 0 {
		t.Error("预期存在带争议标记的工具 (供人工复核)")
	}
}
