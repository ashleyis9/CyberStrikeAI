// Package bypass 实现「旁路提问」(side-channel ask):对话进行中,用户可以针对某个
// 中间过程块(推理过程 / 规划 / 调用工具 等)就地追问、讨论,把该块内容作为上下文连同
// 问题发给模型拿回答。
//
// 设计要点(与 enhanced/ 其它薄层一致,不碰主对话循环、不写主历史):
//   - 完全无状态、不落库:旁路问答不写进任何会话/消息存储,不影响主对话上下文。
//     多轮讨论的历史由前端自己持有、每次请求带上来。
//   - 复用平台既有渠道:channelId 走当前对话选中的 ai.channels 渠道
//     (config.ResolveAIChannel),与主对话同一套中转站/模型配置。
//   - 只暴露一个一次性问答接口 POST /enhanced/bypass/ask,注册在 protected 组下,
//     沿用平台既有鉴权。
package bypass

import (
	"context"
	"net/http"
	"strings"
	"time"

	"cyberstrike-ai/internal/config"
	"cyberstrike-ai/internal/openai"

	"github.com/gin-gonic/gin"
)

const (
	// 旁路问答单次调用上限:过程块内容最多截到这么多字符,防止超大工具输出撑爆上下文。
	maxBlockContentChars = 24000
	// 问题本身的长度上限。
	maxQuestionChars = 8000
	// 旁路讨论历史最多带这么多轮(user+assistant 合计),再多的早期轮次前端应自行裁掉。
	maxHistoryMessages = 20
	// 单条历史消息内容截断上限。
	maxHistoryItemChars = 8000
	// 一次性问答的整体超时。
	askTimeout = 3 * time.Minute
	// 回答的最大生成 token。
	maxAnswerTokens = 2048
)

// Message 是旁路讨论里的一轮(role=user|assistant)。
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// AskRequest 是 POST /enhanced/bypass/ask 的请求体。
type AskRequest struct {
	// ChannelID 要走的 AI 渠道(与当前对话一致);留空则用默认渠道。
	ChannelID string `json:"channelId"`
	// BlockKind 过程块类型标识:reasoning | plan | tool | note 等(仅用于提示,可空)。
	BlockKind string `json:"blockKind"`
	// BlockLabel 过程块的人类可读标题,如「推理过程」「规划」「调用工具: execute」。
	BlockLabel string `json:"blockLabel"`
	// BlockContent 过程块的正文内容(推理文本 / 规划文本 / 工具参数+结果 等)。
	BlockContent string `json:"blockContent"`
	// Question 用户这一轮的提问。
	Question string `json:"question"`
	// History 本次旁路讨论之前的多轮对话(前端持有并带上;后端不存)。
	History []Message `json:"history"`
}

// AskResponse 是回答结果。
type AskResponse struct {
	Answer    string `json:"answer"`
	ChannelID string `json:"channelId"`
}

// RegisterRoutes 把旁路问答接口注册到给定路由组(应为已鉴权的 protected 组)。
// cfg 为平台实时配置指针,用于按 channelId 解析渠道(与 enhanced/ai 同样的持有方式)。
func RegisterRoutes(rg gin.IRouter, cfg *config.Config) {
	rg.POST("/enhanced/bypass/ask", func(ctx *gin.Context) {
		var req AskRequest
		if err := ctx.ShouldBindJSON(&req); err != nil {
			ctx.JSON(http.StatusBadRequest, gin.H{"error": "请求体需为 {channelId, blockKind, blockLabel, blockContent, question, history}"})
			return
		}
		question := strings.TrimSpace(req.Question)
		if question == "" {
			ctx.JSON(http.StatusBadRequest, gin.H{"error": "question 不能为空"})
			return
		}
		if cfg == nil {
			ctx.JSON(http.StatusInternalServerError, gin.H{"error": "服务器配置未加载"})
			return
		}

		oa, resolvedID, ok := cfg.ResolveAIChannel(strings.TrimSpace(req.ChannelID))
		if !ok {
			ctx.JSON(http.StatusBadRequest, gin.H{"error": "AI 通道不存在或未配置: " + resolvedID})
			return
		}
		if strings.TrimSpace(oa.APIKey) == "" || strings.TrimSpace(oa.Model) == "" {
			ctx.JSON(http.StatusBadRequest, gin.H{"error": "所选 AI 渠道缺少 api_key 或 model,无法进行旁路提问"})
			return
		}

		messages := buildMessages(&req)
		payload := map[string]interface{}{
			"model":                 strings.TrimSpace(oa.Model),
			"messages":              messages,
			"temperature":           0.3,
			"max_completion_tokens": maxAnswerTokens,
		}

		callCtx, cancel := context.WithTimeout(ctx.Request.Context(), askTimeout)
		defer cancel()

		var apiResp struct {
			Choices []struct {
				Message struct {
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
				} `json:"message"`
			} `json:"choices"`
		}
		client := openai.NewClient(&oa, nil, nil)
		if err := client.ChatCompletion(callCtx, payload, &apiResp); err != nil {
			ctx.JSON(http.StatusBadGateway, gin.H{"error": "旁路提问调用模型失败: " + err.Error()})
			return
		}
		if len(apiResp.Choices) == 0 {
			ctx.JSON(http.StatusBadGateway, gin.H{"error": "模型无有效响应"})
			return
		}
		answer := strings.TrimSpace(apiResp.Choices[0].Message.Content)
		if answer == "" {
			answer = strings.TrimSpace(apiResp.Choices[0].Message.ReasoningContent)
		}
		if answer == "" {
			ctx.JSON(http.StatusBadGateway, gin.H{"error": "模型返回空回答"})
			return
		}

		ctx.JSON(http.StatusOK, AskResponse{Answer: answer, ChannelID: resolvedID})
	})
}

// buildMessages 组装发给模型的消息:系统提示(含待讨论过程块)+ 历史旁路讨论 + 本轮提问。
func buildMessages(req *AskRequest) []map[string]interface{} {
	label := strings.TrimSpace(req.BlockLabel)
	if label == "" {
		label = strings.TrimSpace(req.BlockKind)
	}
	if label == "" {
		label = "中间过程块"
	}
	content := clip(req.BlockContent, maxBlockContentChars)

	var sb strings.Builder
	sb.WriteString("你是红队渗透测试平台的「旁路提问」助手。用户正在查看一次自主运行中的某个中间过程块,")
	sb.WriteString("现在就这个块的内容向你追问,目的是搞清楚原因、展开讨论。请遵守:\n")
	sb.WriteString("1. 只针对下面给出的「过程块内容」作答;块里没有的信息不要臆造,需要推断时明确说明是推断。\n")
	sb.WriteString("2. 这是一个附属的旁路讨论,不影响、也不要试图改动主对话的执行流程。\n")
	sb.WriteString("3. 回答简洁、直接,默认用中文(用户用其它语言提问时用对应语言)。\n\n")
	sb.WriteString("===待讨论的过程块(类型: ")
	sb.WriteString(label)
	sb.WriteString(")===\n")
	if strings.TrimSpace(content) == "" {
		sb.WriteString("(该块无文本内容)")
	} else {
		sb.WriteString(content)
	}

	messages := []map[string]interface{}{
		{"role": "system", "content": sb.String()},
	}

	history := req.History
	if len(history) > maxHistoryMessages {
		history = history[len(history)-maxHistoryMessages:]
	}
	for _, m := range history {
		role := strings.TrimSpace(m.Role)
		if role != "user" && role != "assistant" {
			continue
		}
		text := strings.TrimSpace(m.Content)
		if text == "" {
			continue
		}
		messages = append(messages, map[string]interface{}{
			"role":    role,
			"content": clip(text, maxHistoryItemChars),
		})
	}

	messages = append(messages, map[string]interface{}{
		"role":    "user",
		"content": clip(strings.TrimSpace(req.Question), maxQuestionChars),
	})
	return messages
}

// clip 按字符(rune)数截断,超长时在末尾标注省略,避免把超大内容整块发给模型。
func clip(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "\n…(内容过长,已截断)"
}
