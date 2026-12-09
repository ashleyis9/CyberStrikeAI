package handler

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cyberstrike-ai/internal/config"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// TestUpdateConfigCreatesAIChannel 覆盖「添加渠道」入口(如 Claude 订阅号/经桥)所需的
// create=true 新建通道能力:既要能落盘生效,又不能破坏已有通道及其密钥,ID 冲突/缺失要报错。
func TestUpdateConfigCreatesAIChannel(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "config.yaml")
	initial := `ai:
  default_channel: primary
  channels:
    primary:
      name: Primary
      model: model-one
      api_key: fixture-primary
`
	if err := os.WriteFile(path, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	h := &ConfigHandler{configPath: path, config: cfg, logger: zap.NewNop()}
	router := gin.New()
	router.PUT("/config", h.UpdateConfig)
	update := func(body string, status int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPut, "/config", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("status = %d, want %d: %s", res.Code, status, res.Body.String())
		}
	}

	// 没有 create 标志时,新 ID 仍应被拒绝(保持历史行为)。
	update(`{"ai_channel":{"channel_id":"claude-sub","model":"x"}}`, http.StatusBadRequest)
	// 带 create 新建一条经桥渠道。
	update(`{"ai_channel":{"channel_id":"Claude 订阅","create":true,"provider":"openai_compatible","name":"Claude 主力","base_url":"http://127.0.0.1:8787/v1","api_key":"sk-bridge","model":"claude-opus-4-1","context_window":200000,"max_completion_tokens":32000}}`, http.StatusOK)
	// 新 ID 规范化后撞上已有通道(Primary -> primary)应报错,不覆盖已存在的。
	update(`{"ai_channel":{"channel_id":"Primary","create":true,"model":"x"}}`, http.StatusBadRequest)
	// 空 ID 应报错。
	update(`{"ai_channel":{"channel_id":"  ","create":true,"model":"x"}}`, http.StatusBadRequest)

	saved, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.AI.Channels) != 2 {
		t.Fatalf("channels = %d, want 2 (primary + new)", len(saved.AI.Channels))
	}
	id := config.NormalizeAIChannelID("Claude 订阅")
	created, ok := saved.AI.Channels[id]
	if !ok {
		t.Fatalf("new channel %q not persisted; channels=%v", id, saved.AI.Channels)
	}
	if created.BaseURL != "http://127.0.0.1:8787/v1" || created.APIKey != "sk-bridge" || created.Model != "claude-opus-4-1" {
		t.Fatalf("new channel fields wrong: %+v", created)
	}
	if created.Provider != "openai_compatible" || created.ContextWindow != 200000 || created.MaxCompletionTokens != 32000 {
		t.Fatalf("new channel provider/limits wrong: %+v", created)
	}
	// 新建不改默认通道,也不动已有通道的密钥。
	if saved.AI.DefaultChannel != "primary" {
		t.Fatalf("default_channel = %q, want primary (create must not change default)", saved.AI.DefaultChannel)
	}
	if primary := saved.AI.Channels["primary"]; primary.APIKey != "fixture-primary" || primary.Model != "model-one" {
		t.Fatalf("create clobbered primary: %+v", primary)
	}
}
