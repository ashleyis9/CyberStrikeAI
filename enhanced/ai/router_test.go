package ai

import (
	"testing"

	"cyberstrike-ai/internal/config"
)

func mkCfg(channels map[string]config.AIChannelConfig) *config.Config {
	return &config.Config{AI: config.AIConfig{Channels: channels}}
}

func ch(apiKey, baseURL string, contextWindow int) config.AIChannelConfig {
	return config.AIChannelConfig{APIKey: apiKey, BaseURL: baseURL, ContextWindow: contextWindow}
}

func TestSelectBestChannel_DisabledReturnsNotOK(t *testing.T) {
	cfg := mkCfg(map[string]config.AIChannelConfig{"a": ch("k", "", 0)})
	if _, ok := SelectBestChannel(cfg, RouterConfig{Enabled: false}, "", 0); ok {
		t.Fatal("expected ok=false when router disabled")
	}
}

func TestSelectBestChannel_NoChannelsReturnsNotOK(t *testing.T) {
	cfg := mkCfg(nil)
	if _, ok := SelectBestChannel(cfg, RouterConfig{Enabled: true}, "", 0); ok {
		t.Fatal("expected ok=false when no channels configured")
	}
}

func TestSelectBestChannel_SkipsPlaceholderChannels(t *testing.T) {
	cfg := mkCfg(map[string]config.AIChannelConfig{
		"placeholder": ch("", "", 0), // no key, no base_url -> skipped
	})
	if _, ok := SelectBestChannel(cfg, RouterConfig{Enabled: true}, "", 0); ok {
		t.Fatal("expected ok=false when only placeholder channels exist")
	}
}

func TestSelectBestChannel_PrefersLowerCostWeight(t *testing.T) {
	cfg := mkCfg(map[string]config.AIChannelConfig{
		"cheap":      ch("k1", "", 0),
		"expensive":  ch("k2", "", 0),
		"unprofiled": ch("k3", "", 0),
	})
	router := RouterConfig{
		Enabled: true,
		Profiles: []ChannelProfile{
			{ChannelID: "cheap", CostWeight: 0.2},
			{ChannelID: "expensive", CostWeight: 2.0},
		},
	}
	id, ok := SelectBestChannel(cfg, router, "", 0)
	if !ok {
		t.Fatal("expected ok=true")
	}
	if id != "cheap" {
		t.Fatalf("expected cheapest channel 'cheap', got %q", id)
	}
}

func TestSelectBestChannel_FiltersByTaskTag(t *testing.T) {
	cfg := mkCfg(map[string]config.AIChannelConfig{
		"recon-ch":   ch("k1", "", 0),
		"exploit-ch": ch("k2", "", 0),
	})
	router := RouterConfig{
		Enabled: true,
		Profiles: []ChannelProfile{
			{ChannelID: "recon-ch", TaskTags: []string{TaskRecon}, CostWeight: 1.0},
			{ChannelID: "exploit-ch", TaskTags: []string{TaskExploit}, CostWeight: 0.1}, // cheaper but wrong tag
		},
	}
	id, ok := SelectBestChannel(cfg, router, TaskRecon, 0)
	if !ok {
		t.Fatal("expected ok=true")
	}
	if id != "recon-ch" {
		t.Fatalf("expected task-tag match 'recon-ch', got %q", id)
	}
}

func TestSelectBestChannel_FiltersByContextWindow(t *testing.T) {
	cfg := mkCfg(map[string]config.AIChannelConfig{
		"small": ch("k1", "", 8000),
		"large": ch("k2", "", 200000),
	})
	router := RouterConfig{
		Enabled: true,
		Profiles: []ChannelProfile{
			{ChannelID: "small", CostWeight: 0.1}, // cheapest, but fails context requirement
			{ChannelID: "large", CostWeight: 1.0},
		},
	}
	id, ok := SelectBestChannel(cfg, router, "", 100000)
	if !ok {
		t.Fatal("expected ok=true")
	}
	if id != "large" {
		t.Fatalf("expected context-sufficient channel 'large', got %q", id)
	}
}

func TestSelectBestChannel_TaskDefaultOverridesWhenCandidateAvailable(t *testing.T) {
	cfg := mkCfg(map[string]config.AIChannelConfig{
		"cheap":  ch("k1", "", 0),
		"forced": ch("k2", "", 0),
	})
	router := RouterConfig{
		Enabled: true,
		Profiles: []ChannelProfile{
			{ChannelID: "cheap", CostWeight: 0.01},
			{ChannelID: "forced", CostWeight: 5.0},
		},
		TaskDefaults: map[string]string{TaskDefault: "forced"},
	}
	id, ok := SelectBestChannel(cfg, router, "", 0)
	if !ok {
		t.Fatal("expected ok=true")
	}
	if id != "forced" {
		t.Fatalf("expected task_defaults override 'forced', got %q", id)
	}
}

func TestSelectBestChannel_NormalizesChannelIDCase(t *testing.T) {
	cfg := mkCfg(map[string]config.AIChannelConfig{
		"Cheap_Relay": ch("k1", "", 0),
	})
	router := RouterConfig{
		Enabled: true,
		Profiles: []ChannelProfile{
			{ChannelID: "cheap-relay", TaskTags: []string{TaskRecon}, CostWeight: 0.1},
		},
	}
	id, ok := SelectBestChannel(cfg, router, TaskRecon, 0)
	if !ok {
		t.Fatal("expected ok=true")
	}
	if id != "cheap-relay" {
		t.Fatalf("expected normalized id 'cheap-relay', got %q", id)
	}
}

func TestRouter_SelectDelegatesToConfig(t *testing.T) {
	cfg := mkCfg(map[string]config.AIChannelConfig{"only": ch("k", "", 0)})
	r := NewRouter(RouterConfig{Enabled: true})
	id, ok := r.Select(cfg, "")
	if !ok || id != "only" {
		t.Fatalf("expected ('only', true), got (%q, %v)", id, ok)
	}

	r2 := NewRouter(RouterConfig{Enabled: false})
	if _, ok := r2.Select(cfg, ""); ok {
		t.Fatal("expected ok=false when router disabled")
	}
}
