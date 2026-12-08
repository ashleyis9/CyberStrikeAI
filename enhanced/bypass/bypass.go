// Package bypass 实现「旁路提问」(side-channel ask):对话进行中,用户可以针对某个
// 中间过程块(推理过程 / 规划 / 调用工具 等),或整段当前对话上下文(主对话层总入口),
// 就地追问、讨论,把相应内容作为上下文连同问题发给模型拿回答。
//
// 设计要点(与 enhanced/ 其它薄层一致,不碰主对话循环):
//   - 旁路问答**持久化、可回看、可手动清空**,但**独立于主对话历史存储**——它写进本层
//     自己的 JSON 存储(enhanced/bypass 的 Store),绝不并入主对话消息,不影响主对话上下文/
//     主任务执行(主任务照跑)。
//   - 复用平台既有渠道:channelId 走当前对话选中的 ai.channels 渠道
//     (config.ResolveAIChannel),与主对话同一套中转站/模型配置。
//   - scope 标识一个旁路会话:主对话层总入口固定 "conversation";过程块入口由前端按块内容
//     算一个稳定哈希当 scopeId(刷新后仍指向同一块)。按 (conversationId, scopeId) 持久化。
//   - 暴露:POST /enhanced/bypass/ask(问,追加并落库,返回全部轮次)、
//     GET /enhanced/bypass/history(拉某 scope 已存轮次)、POST /enhanced/bypass/clear(清空
//     某 scope 或整个会话)、GET /enhanced/bypass/scopes(列某会话下的旁路会话,供回看)。
//     均注册在 protected 组下,沿用平台既有鉴权。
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
	// 旁路问答单次调用上限:上下文内容最多截到这么多字符(主对话层会带较完整近期历史,放宽些)。
	maxBlockContentChars = 60000
	// 问题本身的长度上限。
	maxQuestionChars = 8000
	// 发给模型的历史最多带这么多轮(user+assistant 合计)。
	maxHistoryMessages = 24
	// 单条历史消息内容截断上限。
	maxHistoryItemChars = 8000
	// 一次性问答的整体超时。
	askTimeout = 3 * time.Minute
	// 回答的最大生成 token。
	maxAnswerTokens = 2048
)

// Message 是前端传上来的一轮(role=user|assistant),用于无会话(未落库)时的临时历史。
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// AskRequest 是 POST /enhanced/bypass/ask 的请求体。
type AskRequest struct {
	ChannelID      string    `json:"channelId"`      // 要走的 AI 渠道(与当前对话一致);留空=默认渠道
	ConversationID string    `json:"conversationId"` // 当前对话 ID;为空=不落库(临时,历史由前端带上)
	ScopeID        string    `json:"scopeId"`        // 旁路会话标识:"conversation" 或 块内容哈希
	BlockKind      string    `json:"blockKind"`      // 过程块类型:reasoning|plan|tool|note|conversation
	BlockLabel     string    `json:"blockLabel"`     // 人类可读标题
	BlockContent   string    `json:"blockContent"`   // 上下文内容(块正文 / 近期对话上下文)
	Question       string    `json:"question"`       // 本轮提问
	History        []Message `json:"history"`        // 仅无会话(不落库)时用的临时历史
}

// AskResponse 是回答结果:答案 + 该 scope 的全部轮次(前端据此渲染)。
type AskResponse struct {
	Answer    string `json:"answer"`
	ChannelID string `json:"channelId"`
	ScopeID   string `json:"scopeId"`
	Persisted bool   `json:"persisted"`
	Turns     []Turn `json:"turns"`
}

// RegisterRoutes 把旁路问答相关接口注册到给定路由组(应为已鉴权的 protected 组)。
// cfg 为平台实时配置指针(按 channelId 解析渠道);store 为旁路问答持久化存储。
func RegisterRoutes(rg gin.IRouter, cfg *config.Config, store *Store) {
	rg.POST("/enhanced/bypass/ask", func(ctx *gin.Context) {
		var req AskRequest
		if err := ctx.ShouldBindJSON(&req); err != nil {
			ctx.JSON(http.StatusBadRequest, gin.H{"error": "请求体需为 {channelId, conversationId, scopeId, blockKind, blockLabel, blockContent, question, history}"})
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

		convID := strings.TrimSpace(req.ConversationID)
		scopeID := strings.TrimSpace(req.ScopeID)
		persist := store != nil && convID != "" && scopeID != ""

		// 历史来源:能落库时以存储为准(多端/刷新后一致);否则用前端带上的临时历史。
		var prior []Turn
		if persist {
			prior = store.Get(convID, scopeID)
		} else {
			for _, m := range req.History {
				role := strings.TrimSpace(m.Role)
				if (role == "user" || role == "assistant") && strings.TrimSpace(m.Content) != "" {
					prior = append(prior, Turn{Role: role, Content: strings.TrimSpace(m.Content)})
				}
			}
		}

		messages := buildMessages(&req, prior)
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

		now := time.Now().UnixMilli()
		turns := append(prior,
			Turn{Role: "user", Content: question, At: now},
			Turn{Role: "assistant", Content: answer, At: now},
		)
		if persist {
			label := strings.TrimSpace(req.BlockLabel)
			if label == "" {
				label = strings.TrimSpace(req.BlockKind)
			}
			_ = store.Save(convID, scopeID, label, turns)
			turns = store.Get(convID, scopeID) // 读回裁剪后的权威副本
		}

		ctx.JSON(http.StatusOK, AskResponse{
			Answer:    answer,
			ChannelID: resolvedID,
			ScopeID:   scopeID,
			Persisted: persist,
			Turns:     turns,
		})
	})

	// 拉某 scope 已存的旁路讨论(前端打开弹层时预载)。
	rg.GET("/enhanced/bypass/history", func(ctx *gin.Context) {
		if store == nil {
			ctx.JSON(http.StatusOK, gin.H{"turns": []Turn{}})
			return
		}
		turns := store.Get(ctx.Query("conversationId"), ctx.Query("scopeId"))
		if turns == nil {
			turns = []Turn{}
		}
		ctx.JSON(http.StatusOK, gin.H{"turns": turns})
	})

	// 手动清空:scopeId 给了清该 scope;scopeId 为空清整个会话的全部旁路讨论。
	rg.POST("/enhanced/bypass/clear", func(ctx *gin.Context) {
		var req struct {
			ConversationID string `json:"conversationId"`
			ScopeID        string `json:"scopeId"`
		}
		_ = ctx.ShouldBindJSON(&req)
		if store == nil {
			ctx.JSON(http.StatusOK, gin.H{"cleared": 0})
			return
		}
		n, err := store.Clear(req.ConversationID, req.ScopeID)
		if err != nil {
			ctx.JSON(http.StatusInternalServerError, gin.H{"error": "清空旁路问答失败: " + err.Error()})
			return
		}
		ctx.JSON(http.StatusOK, gin.H{"cleared": n})
	})

	// 列某会话下的旁路会话概览(供回看/管理)。
	rg.GET("/enhanced/bypass/scopes", func(ctx *gin.Context) {
		if store == nil {
			ctx.JSON(http.StatusOK, gin.H{"scopes": []any{}})
			return
		}
		ctx.JSON(http.StatusOK, gin.H{"scopes": store.ListScopes(ctx.Query("conversationId"))})
	})
}

// buildMessages 组装发给模型的消息:系统提示(含待讨论内容)+ 历史旁路讨论 + 本轮提问。
func buildMessages(req *AskRequest, prior []Turn) []map[string]interface{} {
	label := strings.TrimSpace(req.BlockLabel)
	if label == "" {
		label = strings.TrimSpace(req.BlockKind)
	}
	if label == "" {
		label = "中间过程块"
	}
	content := clip(req.BlockContent, maxBlockContentChars)

	var sb strings.Builder
	sb.WriteString("你是红队渗透测试平台的「旁路提问」助手。用户正在查看一次自主运行中的内容(某个中间过程块,")
	sb.WriteString("或当前对话的近期上下文),现在就这些内容向你追问,目的是搞清楚原因、展开讨论。请遵守:\n")
	sb.WriteString("1. 依据下面给出的「上下文」作答;上下文里没有的信息不要臆造,需要推断时明确说明是推断。\n")
	sb.WriteString("2. 这是一个附属的旁路讨论,不影响、也不要试图改动主对话的执行流程。\n")
	sb.WriteString("3. 回答简洁、直接,默认用中文(用户用其它语言提问时用对应语言)。\n\n")
	sb.WriteString("===待讨论的上下文(")
	sb.WriteString(label)
	sb.WriteString(")===\n")
	if strings.TrimSpace(content) == "" {
		sb.WriteString("(无文本内容)")
	} else {
		sb.WriteString(content)
	}

	messages := []map[string]interface{}{
		{"role": "system", "content": sb.String()},
	}

	history := prior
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
