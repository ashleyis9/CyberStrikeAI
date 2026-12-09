package config

import "testing"

func TestVisionConfig_OpenAICfgEffective_fallbackToMain(t *testing.T) {
	main := OpenAIConfig{
		APIKey:   "main-key",
		BaseURL:  "https://main.example/v1",
		Model:    "main-model",
		Provider: "openai",
	}
	v := VisionConfig{Model: "qwen-vl-max"}
	out := v.OpenAICfgEffective(main)
	if out.APIKey != main.APIKey || out.BaseURL != main.BaseURL || out.Provider != main.Provider {
		t.Fatalf("expected openai fallback, got key=%q url=%q provider=%q", out.APIKey, out.BaseURL, out.Provider)
	}
	if out.Model != "qwen-vl-max" {
		t.Fatalf("model: %s", out.Model)
	}
}

func TestVisionConfig_OpenAICfgEffective(t *testing.T) {
	main := OpenAIConfig{
		APIKey:  "main-key",
		BaseURL: "https://main.example/v1",
		Model:   "main-model",
		Provider: "openai",
		Reasoning: OpenAIReasoningConfig{Mode: "on"},
	}
	v := VisionConfig{
		Model:    "vl-model",
		APIKey:   "vl-key",
		BaseURL:  "https://vl.example/v1",
		Provider: "claude",
	}
	out := v.OpenAICfgEffective(main)
	if out.APIKey != "vl-key" || out.BaseURL != "https://vl.example/v1" || out.Model != "vl-model" {
		t.Fatalf("unexpected merge: %+v", out)
	}
	if out.Provider != "claude" {
		t.Fatalf("provider: %s", out.Provider)
	}
	if out.Reasoning.Mode != "off" {
		t.Fatalf("reasoning should be off for vision, got %s", out.Reasoning.Mode)
	}
}

func TestVisionConfig_Ready(t *testing.T) {
	if (VisionConfig{Enabled: true, Model: "x"}).Ready() != true {
		t.Fatal("expected ready with explicit model")
	}
	// 启用即可注册：留空=auto，跟随默认通道，运行时解析。
	if (VisionConfig{Enabled: true}).Ready() != true {
		t.Fatal("expected ready when enabled (auto follow default)")
	}
	if (VisionConfig{Enabled: false, Model: "x"}).Ready() != false {
		t.Fatal("expected not ready when disabled")
	}
}

func TestVisionConfig_ModelIsAuto(t *testing.T) {
	cases := []struct {
		model string
		want  bool
	}{
		{"", true},
		{"  ", true},
		{"auto", true},
		{"AUTO", true},
		{" Auto ", true},
		{"qwen-vl-max", false},
	}
	for _, tc := range cases {
		if got := (VisionConfig{Model: tc.model}).ModelIsAuto(); got != tc.want {
			t.Fatalf("ModelIsAuto(%q)=%v want %v", tc.model, got, tc.want)
		}
	}
}

func TestVisionConfig_OpenAICfgEffective_autoFollowsMain(t *testing.T) {
	main := OpenAIConfig{
		APIKey:  "main-key",
		BaseURL: "https://main.example/v1",
		Model:   "default-channel-model",
	}
	if out := (VisionConfig{}).OpenAICfgEffective(main); out.Model != "default-channel-model" {
		t.Fatalf("empty model should follow main, got %q", out.Model)
	}
	if out := (VisionConfig{Model: "auto"}).OpenAICfgEffective(main); out.Model != "default-channel-model" {
		t.Fatalf("auto model should follow main, got %q", out.Model)
	}
	if out := (VisionConfig{Model: "pinned-vl"}).OpenAICfgEffective(main); out.Model != "pinned-vl" {
		t.Fatalf("explicit model should be kept, got %q", out.Model)
	}
}
