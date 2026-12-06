package ai

import (
	"net/http"
	"strings"
	"sync"

	"cyberstrike-ai/internal/config"

	"github.com/gin-gonic/gin"
)

// Router 是"择优分配"薄层的运行时状态:持有 RouterConfig 并支持热切(启用/禁用、
// 替换渠道画像),对主循环只暴露一个纯函数式的 Select 接口,与阶段一的 policy.Controller
// 热切风格一致。
type Router struct {
	mu  sync.RWMutex
	cfg RouterConfig
}

// NewRouter 用给定的初始配置构造择优路由器(通常来自 LoadRouterConfig)。
func NewRouter(cfg RouterConfig) *Router {
	return &Router{cfg: cfg}
}

// Select 实现 handler.EnhancedChannelSelector 的函数签名([cfg, taskType] -> [channelID, ok]),
// 可直接作为 handler.EnhancedChannelSelector = router.Select 安装。
func (r *Router) Select(cfg *config.Config, taskType string) (string, bool) {
	r.mu.RLock()
	rc := r.cfg
	r.mu.RUnlock()
	return SelectBestChannel(cfg, rc, taskType, 0)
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
			RequiredContextWindow int    `json:"requiredContextWindow"`
		}
		_ = ctx.ShouldBindJSON(&req)
		r.mu.RLock()
		rc := r.cfg
		r.mu.RUnlock()
		id, ok := SelectBestChannel(cfg, rc, req.TaskType, req.RequiredContextWindow)
		ctx.JSON(http.StatusOK, gin.H{
			"ok":        ok,
			"channelId": id,
			"taskType":  strings.TrimSpace(req.TaskType),
		})
	})
}
