package ai

import (
	"testing"

	"cyberstrike-ai/internal/config"
)

func TestClassifyTask(t *testing.T) {
	cases := map[string]string{
		"帮我对 10.0.0.1 做端口扫描和子域名枚举": TaskRecon,
		"写一个 SQL 注入的 exploit payload 拿下目标":  TaskExploit,
		"请输出一份本次渗透的交付报告":                   TaskReport,
		"分析这个架构的根因并给出多步规划方案":              TaskDeepThink,
		"今天天气怎么样":                          TaskDefault,
		"":                                 TaskDefault,
	}
	for in, want := range cases {
		if got := ClassifyTask(in); got != want {
			t.Errorf("ClassifyTask(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestUsageLedgerDynamicCost(t *testing.T) {
	l := NewUsageLedger()
	if _, ok := l.AvgCostPerCall("c1"); ok {
		t.Fatal("空账本不应有成本")
	}
	// c1: 便宜, c2: 贵。各调用一次。
	l.Record("c1", 1000, 1000, 1.0, 1.0) // cost=2
	l.Record("c2", 1000, 1000, 5.0, 5.0) // cost=10
	if c, ok := l.AvgCostPerCall("c1"); !ok || c != 2.0 {
		t.Errorf("c1 avg = %v,%v want 2", c, ok)
	}
	if c, ok := l.AvgCostPerCall("c2"); !ok || c != 10.0 {
		t.Errorf("c2 avg = %v,%v want 10", c, ok)
	}
}

func TestSelectBestChannelWithCostDynamicOverride(t *testing.T) {
	cfg := &config.Config{}
	cfg.AI.Channels = map[string]config.AIChannelConfig{
		"cheap": {APIKey: "k"},
		"pricey": {APIKey: "k"},
	}
	rc := RouterConfig{
		Enabled: true,
		// 手填权重故意让 pricey 更便宜, 验证实测成本能反转它。
		Profiles: []ChannelProfile{
			{ChannelID: "cheap", CostWeight: 10},
			{ChannelID: "pricey", CostWeight: 1},
		},
	}
	// 无动态成本: 按手填, pricey(1) 胜。
	if id, ok := SelectBestChannel(cfg, rc, "", 0); !ok || id != "pricey" {
		t.Fatalf("静态择优 = %q,%v want pricey", id, ok)
	}
	// 动态成本: cheap 实测更便宜, 应反转选 cheap。
	costOf := func(id string) (float64, bool) {
		switch id {
		case "cheap":
			return 1.0, true
		case "pricey":
			return 100.0, true
		}
		return 0, false
	}
	if id, ok := SelectBestChannelWithCost(cfg, rc, "", 0, costOf); !ok || id != "cheap" {
		t.Fatalf("动态择优 = %q,%v want cheap", id, ok)
	}
}
