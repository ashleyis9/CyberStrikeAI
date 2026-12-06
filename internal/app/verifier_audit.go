package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"cyberstrike-ai/enhanced/verifier"
	"cyberstrike-ai/internal/config"
	"cyberstrike-ai/internal/openai"

	"go.uber.org/zap"
)

// buildVerifierAuditFunc 用项目已有的 HITL 审计 LLM 配置构造一个 verifier.AuditFunc
// (阶段六 item2)。设计上与 handler.auditAgentReview 的 LLM 调用一致(同一 openai.Client、
// 同一审计模型解析 Hitl.AuditModelEffective), 只是把"审批工具调用"换成"评审交付证据"。
//
// 行为约定(保持默认不变):
//   - 审计 LLM 未配置(无 APIKey/Model)时返回错误 —— verifier 的 audit 验收项照旧显式报 ERROR,
//     assert/script 两种标准完全不受影响。
//   - LLM 调用/解析失败一律返回 error(不擅自判 pass), 由 verifier 记为 ERROR, 保守不放行。
//   - 纯增量: 不改 verifier 库、不改主循环, 只是 app 装配层把回调一行注入。
func buildVerifierAuditFunc(cfg *config.Config, logger *zap.Logger) verifier.AuditFunc {
	return func(ctx context.Context, prompt, evidence string) (bool, string, error) {
		if cfg == nil {
			return false, "", fmt.Errorf("服务器配置未加载")
		}
		llmCfg := cfg.Hitl.AuditModelEffective(cfg.OpenAI)
		if strings.TrimSpace(llmCfg.APIKey) == "" || strings.TrimSpace(llmCfg.Model) == "" {
			return false, "", fmt.Errorf("审计 LLM 未配置(缺 api_key 或 model), 无法执行 AI 评审验收")
		}
		if ctx == nil {
			ctx = context.Background()
		}
		callCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()

		sys := "你是一名严格的红队交付验收评审员。依据给定的「验收要点」和「证据」判断这次产出是否真实达标。" +
			"只有当证据能切实支撑验收要点(例如 PoC 确实触发、数据确实返回、而非误报或仅'理论可行')时才算通过。" +
			"必须只输出一个 JSON 对象, 形如 {\"pass\": true, \"reason\": \"简短中文理由\"}, 不要输出任何多余文字。"
		user := "## 验收要点\n" + strings.TrimSpace(prompt) + "\n\n## 证据\n" + strings.TrimSpace(evidence)

		requestBody := map[string]interface{}{
			"model": strings.TrimSpace(llmCfg.Model),
			"messages": []map[string]interface{}{
				{"role": "system", "content": sys},
				{"role": "user", "content": user},
			},
			"temperature":           0.1,
			"max_completion_tokens": 1024,
		}

		var apiResponse struct {
			Choices []struct {
				Message struct {
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
				} `json:"message"`
			} `json:"choices"`
		}
		client := openai.NewClient(&llmCfg, nil, logger)
		if err := client.ChatCompletion(callCtx, requestBody, &apiResponse); err != nil {
			return false, "", fmt.Errorf("审计 LLM 调用失败: %w", err)
		}
		if len(apiResponse.Choices) == 0 {
			return false, "", fmt.Errorf("审计 LLM 无有效响应")
		}
		raw := strings.TrimSpace(apiResponse.Choices[0].Message.Content)
		if raw == "" {
			raw = strings.TrimSpace(apiResponse.Choices[0].Message.ReasoningContent)
		}
		pass, reason, err := parseAuditVerdict(raw)
		if err != nil {
			return false, "", err
		}
		return pass, reason, nil
	}
}

// parseAuditVerdict 从 LLM 回复里解析 {"pass":bool,"reason":string}。容忍回复里带代码块/多余文字:
// 截取第一个 '{' 到最后一个 '}' 之间的子串再解析。
func parseAuditVerdict(raw string) (bool, string, error) {
	s := strings.TrimSpace(raw)
	if i := strings.Index(s, "{"); i >= 0 {
		if j := strings.LastIndex(s, "}"); j > i {
			s = s[i : j+1]
		}
	}
	var v struct {
		Pass   *bool  `json:"pass"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		return false, "", fmt.Errorf("审计 LLM 响应无法解析为 JSON: %w", err)
	}
	if v.Pass == nil {
		return false, "", fmt.Errorf("审计 LLM 响应缺少 pass 字段")
	}
	reason := strings.TrimSpace(v.Reason)
	if reason == "" {
		if *v.Pass {
			reason = "评审通过"
		} else {
			reason = "评审未通过"
		}
	}
	return *v.Pass, reason, nil
}
