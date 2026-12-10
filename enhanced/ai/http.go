package ai

import (
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"cyberstrike-ai/internal/config"

	"github.com/gin-gonic/gin"
)

// Router 是"择优分配"薄层的运行时状态:持有 RouterConfig 并支持热切(启用/禁用、
// 替换渠道画像),对主循环只暴露一个纯函数式的 Select 接口,与阶段一的 policy.Controller
// 热切风格一致。
type Router struct {
	mu     sync.RWMutex
	cfg    RouterConfig
	lister UsageLister  // 可选: 落库记录读取钩子
	sink   UsageSink    // 可选: 用量持久化钩子(nil=仅内存)
	ledger *UsageLedger // 阶段六 item5: 真实用量账本, 支撑动态成本择优
}

// NewRouter 用给定的初始配置构造择优路由器(通常来自 LoadRouterConfig)。
func NewRouter(cfg RouterConfig) *Router {
	return &Router{cfg: cfg, ledger: NewUsageLedger()}
}

// costOf 返回"按实测用量算每次调用成本"的提供者(阶段六 item5), 供 SelectBestChannelWithCost
// 动态覆盖手填 cost_weight。账本无该渠道用量时返回 ok=false, 择优回落手填值。
func (r *Router) costOf() func(string) (float64, bool) {
	return func(id string) (float64, bool) { return r.ledger.AvgCostPerCall(id) }
}

// Select 实现 handler.EnhancedChannelSelector 的函数签名([cfg, taskType] -> [channelID, ok]),
// 可直接作为 handler.EnhancedChannelSelector = router.Select 安装。启用真实用量计费后, 成本
// 按账本实测动态覆盖手填 cost_weight。
func (r *Router) Select(cfg *config.Config, taskType string) (string, bool) {
	r.mu.RLock()
	rc := r.cfg
	r.mu.RUnlock()
	return SelectBestChannelWithCost(cfg, rc, taskType, 0, r.costOf())
}

// SelectByContent 先对请求内容自动分类任务类型(阶段六 item5 的自动打标签), 再择优。
// 可直接作为 handler.EnhancedChannelSelectorByContent 安装。
func (r *Router) SelectByContent(cfg *config.Config, content string) (string, bool) {
	return r.Select(cfg, ClassifyTask(content))
}

// SetUsageSink 安装用量持久化钩子, 每次 RecordUsage 后同步调用(钩子应自行处理错误, 不得 panic)。
func (r *Router) SetUsageSink(s UsageSink) {
	r.mu.Lock()
	r.sink = s
	r.mu.Unlock()
}

// SetUsageLister 安装落库记录读取钩子(供 GET /enhanced/ai/usage/log)。
func (r *Router) SetUsageLister(l UsageLister) {
	r.mu.Lock()
	r.lister = l
	r.mu.Unlock()
}

// RecordUsageDetail 同 RecordUsage, 但额外携带模型名与 conversation_id 供落库。
func (r *Router) RecordUsageDetail(channelID, model, conversationID string, promptTokens, completionTokens int) {
	want := config.NormalizeAIChannelID(channelID)
	r.mu.RLock()
	var inP, outP float64
	for _, p := range r.cfg.Profiles {
		if config.NormalizeAIChannelID(p.ChannelID) == want {
			inP, outP = p.InputPricePer1K, p.OutputPricePer1K
			break
		}
	}
	sink := r.sink
	r.mu.RUnlock()
	r.ledger.Record(channelID, promptTokens, completionTokens, inP, outP)
	if sink == nil || want == "" {
		return
	}
	if promptTokens < 0 {
		promptTokens = 0
	}
	if completionTokens < 0 {
		completionTokens = 0
	}
	sink(UsageEvent{
		Time: time.Now(), ChannelID: want, Model: model, ConversationID: conversationID,
		PromptTokens: promptTokens, CompletionTokens: completionTokens,
		TotalTokens: promptTokens + completionTokens,
		Cost:        float64(promptTokens)/1000.0*inP + float64(completionTokens)/1000.0*outP,
	})
}

// RecordUsage 上报一次调用的真实 token 用量(阶段六 item5)。单价取自该渠道当前画像
// (InputPricePer1K/OutputPricePer1K); 未配单价则只累计 token、成本记 0(不参与动态成本)。
func (r *Router) RecordUsage(channelID string, promptTokens, completionTokens int) {
	r.RecordUsageDetail(channelID, "", "", promptTokens, completionTokens)
}

// Status 返回当前路由配置快照(供 UI/状态接口展示)。
func (r *Router) Status() RouterConfig {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.cfg
}

// RegisterRoutes 挂载择优路由的运行时接口(建议挂在需鉴权的 protected 组):
//
//	GET  /enhanced/ai/router  查看当前择优路由配置(启用状态 + 渠道画像 + 任务默认)
//	PUT  /enhanced/ai/router  热切 enabled / profiles / task_defaults(不落盘,重启回落文件配置)
//	POST /enhanced/ai/select  手动试跑择优算法: body {"taskType":"recon","requiredContextWindow":32000}
//
// cfg 是服务启动时加载的全局配置指针;其 AI.Channels 由运行时配置接口原地更新,
// 因此这里直接复用同一个指针,不需要额外的"取最新配置"回调。
func (r *Router) RegisterRoutes(rg gin.IRouter, cfg *config.Config) {
	rg.GET("/enhanced/ai/router", func(ctx *gin.Context) {
		ctx.JSON(http.StatusOK, r.Status())
	})
	rg.PUT("/enhanced/ai/router", func(ctx *gin.Context) {
		var req struct {
			Enabled      *bool             `json:"enabled,omitempty"`
			Profiles     []ChannelProfile  `json:"profiles,omitempty"`
			TaskDefaults map[string]string `json:"taskDefaults,omitempty"`
		}
		if err := ctx.ShouldBindJSON(&req); err != nil {
			ctx.JSON(http.StatusBadRequest, gin.H{"error": `请求体需为 {"enabled":bool,"profiles":[...],"taskDefaults":{...}}`})
			return
		}
		r.mu.Lock()
		if req.Enabled != nil {
			r.cfg.Enabled = *req.Enabled
		}
		if req.Profiles != nil {
			r.cfg.Profiles = req.Profiles
		}
		if req.TaskDefaults != nil {
			r.cfg.TaskDefaults = req.TaskDefaults
		}
		out := r.cfg
		r.mu.Unlock()
		ctx.JSON(http.StatusOK, out)
	})
	rg.POST("/enhanced/ai/select", func(ctx *gin.Context) {
		var req struct {
			TaskType              string `json:"taskType"`
			Content               string `json:"content"` // 阶段六 item5: 给内容则自动分类任务类型(taskType 为空时)
			RequiredContextWindow int    `json:"requiredContextWindow"`
		}
		_ = ctx.ShouldBindJSON(&req)
		taskType := strings.TrimSpace(req.TaskType)
		if taskType == "" && strings.TrimSpace(req.Content) != "" {
			taskType = ClassifyTask(req.Content)
		}
		r.mu.RLock()
		rc := r.cfg
		r.mu.RUnlock()
		id, ok := SelectBestChannelWithCost(cfg, rc, taskType, req.RequiredContextWindow, r.costOf())
		ctx.JSON(http.StatusOK, gin.H{
			"ok":        ok,
			"channelId": id,
			"taskType":  taskType,
		})
	})

	// 阶段六 item5: 真实用量账本 —— 查看 / 上报 / 清空。
	rg.GET("/enhanced/ai/usage", func(ctx *gin.Context) {
		ctx.JSON(http.StatusOK, gin.H{"usage": r.ledger.Snapshot()})
	})
	rg.POST("/enhanced/ai/usage", func(ctx *gin.Context) {
		var req struct {
			ChannelID        string `json:"channelId"`
			PromptTokens     int    `json:"promptTokens"`
			CompletionTokens int    `json:"completionTokens"`
			Model            string `json:"model"`
			ConversationID   string `json:"conversationId"`
		}
		if err := ctx.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.ChannelID) == "" {
			ctx.JSON(http.StatusBadRequest, gin.H{"error": `请求体需为 {"channelId":"...","promptTokens":N,"completionTokens":N}`})
			return
		}
		r.RecordUsageDetail(req.ChannelID, strings.TrimSpace(req.Model), strings.TrimSpace(req.ConversationID), req.PromptTokens, req.CompletionTokens)
		ctx.JSON(http.StatusOK, gin.H{"usage": r.ledger.Snapshot()})
	})
	rg.GET("/enhanced/ai/usage/log", func(ctx *gin.Context) {
		r.mu.RLock()
		lister := r.lister
		r.mu.RUnlock()
		if lister == nil {
			ctx.JSON(http.StatusServiceUnavailable, gin.H{"error": "用量落库未启用"})
			return
		}
		limit, _ := strconv.Atoi(ctx.Query("limit"))
		rows, err := lister(strings.TrimSpace(ctx.Query("channel")), limit)
		if err != nil {
			ctx.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		ctx.JSON(http.StatusOK, gin.H{"log": rows})
	})
	rg.DELETE("/enhanced/ai/usage", func(ctx *gin.Context) {
		r.ledger.Reset(strings.TrimSpace(ctx.Query("channelId")))
		ctx.JSON(http.StatusOK, gin.H{"usage": r.ledger.Snapshot()})
	})
}
