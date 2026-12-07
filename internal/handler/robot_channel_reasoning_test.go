package handler

import (
	"strings"
	"testing"

	"cyberstrike-ai/internal/config"

	"go.uber.org/zap"
)

func testAIConfig() config.AIConfig {
	return config.AIConfig{
		DefaultChannel: "primary",
		Channels: map[string]config.AIChannelConfig{
			"primary": {Name: "Primary Channel", Model: "gpt-4.1"},
			"backup":  {Name: "Backup Channel", Model: "claude-sonnet"},
		},
	}
}

func TestRobotChannelSwitch(t *testing.T) {
	h := NewRobotHandler(&config.Config{AI: testAIConfig()}, nil, nil, zap.NewNop())

	if got := h.cmdChannels("lark", "user-1"); !strings.Contains(got, "primary") || !strings.Contains(got, "（默认）") {
		t.Fatalf("unexpected channel list: %s", got)
	}
	if got := h.cmdSwitchChannel("lark", "user-1", "backup"); !strings.Contains(got, "backup") {
		t.Fatalf("unexpected switch response: %s", got)
	}
	if got := h.getAIChannel("lark", "user-1"); got != "backup" {
		t.Fatalf("channel = %q, want backup", got)
	}
	if got := h.cmdSwitchChannel("lark", "user-1", "默认"); !strings.Contains(got, "默认渠道") {
		t.Fatalf("unexpected reset response: %s", got)
	}
	if got := h.getAIChannel("lark", "user-1"); got != "" {
		t.Fatalf("channel override not cleared, got %q", got)
	}
}

func TestRobotChannelSwitchByName(t *testing.T) {
	h := NewRobotHandler(&config.Config{AI: testAIConfig()}, nil, nil, zap.NewNop())
	if got := h.cmdSwitchChannel("lark", "user-1", "Backup Channel"); !strings.Contains(got, "backup") {
		t.Fatalf("unexpected switch-by-name response: %s", got)
	}
	if got := h.getAIChannel("lark", "user-1"); got != "backup" {
		t.Fatalf("channel = %q, want backup", got)
	}
}

func TestRobotChannelSwitchRejectsUnknown(t *testing.T) {
	h := NewRobotHandler(&config.Config{AI: testAIConfig()}, nil, nil, zap.NewNop())
	if got := h.cmdSwitchChannel("lark", "user-1", "nope"); !strings.Contains(got, "不存在") {
		t.Fatalf("unexpected response for unknown channel: %s", got)
	}
}

func TestRobotThinkingSetAndQuery(t *testing.T) {
	h := NewRobotHandler(&config.Config{}, nil, nil, zap.NewNop())

	if got := h.cmdSetThinking("lark", "user-1", "开启 high"); !strings.Contains(got, "开启") || !strings.Contains(got, "high") {
		t.Fatalf("unexpected set-thinking response: %s", got)
	}
	if mode := h.getReasoningMode("lark", "user-1"); mode != "on" {
		t.Fatalf("mode = %q, want on", mode)
	}
	if effort := h.getReasoningEffort("lark", "user-1"); effort != "high" {
		t.Fatalf("effort = %q, want high", effort)
	}
	if got := h.cmdThinking("lark", "user-1"); !strings.Contains(got, "开启") || !strings.Contains(got, "high") {
		t.Fatalf("unexpected thinking status: %s", got)
	}

	if got := h.cmdSetThinking("lark", "user-1", "关闭"); !strings.Contains(got, "关闭") {
		t.Fatalf("unexpected disable response: %s", got)
	}
	if mode := h.getReasoningMode("lark", "user-1"); mode != "off" {
		t.Fatalf("mode = %q, want off", mode)
	}
	if effort := h.getReasoningEffort("lark", "user-1"); effort != "" {
		t.Fatalf("effort should be cleared when switching mode without effort, got %q", effort)
	}
}

func TestRobotThinkingRejectsUnknownValues(t *testing.T) {
	h := NewRobotHandler(&config.Config{}, nil, nil, zap.NewNop())
	if got := h.cmdSetThinking("lark", "user-1", "unknown"); !strings.Contains(got, "不支持的思考模式") {
		t.Fatalf("unexpected response for unknown mode: %s", got)
	}
	if got := h.cmdSetThinking("lark", "user-1", "开启 unknown"); !strings.Contains(got, "不支持的思考强度") {
		t.Fatalf("unexpected response for unknown effort: %s", got)
	}
}

func TestParseRobotReasoningEffortAcceptsAllValidLevels(t *testing.T) {
	for _, level := range []string{"minimal", "low", "medium", "high", "xhigh", "max", "ultra"} {
		if got, ok := parseRobotReasoningEffort(level); !ok || got != level {
			t.Fatalf("parseRobotReasoningEffort(%q) = (%q,%v), want (%q,true)", level, got, ok, level)
		}
	}
	if got, ok := parseRobotReasoningEffort("bogus"); ok || got != "" {
		t.Fatalf("parseRobotReasoningEffort(bogus) = (%q,%v), want empty,false", got, ok)
	}
}

func TestRobotChannelAndThinkingCommandPermissions(t *testing.T) {
	cases := map[string]string{
		"渠道":        "agent:execute",
		"channel":   "agent:execute",
		"渠道 backup": "agent:execute",
		"思考":        "agent:execute",
		"thinking":  "agent:execute",
		"思考 开启 high": "agent:execute",
	}
	for command, want := range cases {
		permission, recognized := robotCommandPermission(command)
		if !recognized || permission != want {
			t.Fatalf("command %q returned permission=%q recognized=%v, want %q,true", command, permission, recognized, want)
		}
	}
}
