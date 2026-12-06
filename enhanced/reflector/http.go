package reflector

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// RegisterRoutes 把反思器的运行时接口挂到给定路由组 (建议挂在需鉴权的 protected 组)。
// 与阶段一/三的热切接口风格一致。
//
//	GET  /enhanced/reflector/config               查看默认阈值配置
//	PUT  /enhanced/reflector/config               热切默认阈值 (并同步到所有实例) body: Config
//	GET  /enhanced/reflector/status               查看所有任务线的统计快照
//	POST /enhanced/reflector/observe              上报一个动作并取裁决
//	                                              body: {"id":"任务ID","action":{...}}
//	POST /enhanced/reflector/reset                清空某任务线历史 body: {"id":"任务ID"}
func (m *Manager) RegisterRoutes(rg gin.IRouter) {
	rg.GET("/enhanced/reflector/config", func(ctx *gin.Context) {
		ctx.JSON(http.StatusOK, m.DefaultConfig())
	})
	rg.PUT("/enhanced/reflector/config", func(ctx *gin.Context) {
		var cfg Config
		if err := ctx.ShouldBindJSON(&cfg); err != nil {
			ctx.JSON(http.StatusBadRequest, gin.H{"error": "请求体需为 reflector.Config JSON"})
			return
		}
		m.SetDefaultConfig(cfg)
		ctx.JSON(http.StatusOK, m.DefaultConfig())
	})
	rg.GET("/enhanced/reflector/status", func(ctx *gin.Context) {
		ctx.JSON(http.StatusOK, gin.H{"sessions": m.Snapshots(), "autoObserve": m.AutoObserveEnabled()})
	})
	// 阶段六 item1: 自动观察主循环工具调用的总开关(默认关, 热切)。
	rg.GET("/enhanced/reflector/auto_observe", func(ctx *gin.Context) {
		ctx.JSON(http.StatusOK, gin.H{"enabled": m.AutoObserveEnabled()})
	})
	rg.PUT("/enhanced/reflector/auto_observe", func(ctx *gin.Context) {
		var req struct {
			Enabled bool `json:"enabled"`
		}
		if err := ctx.ShouldBindJSON(&req); err != nil {
			ctx.JSON(http.StatusBadRequest, gin.H{"error": "请求体需为 {\"enabled\": bool}"})
			return
		}
		m.SetAutoObserve(req.Enabled)
		ctx.JSON(http.StatusOK, gin.H{"enabled": m.AutoObserveEnabled()})
	})
	rg.POST("/enhanced/reflector/observe", func(ctx *gin.Context) {
		var req struct {
			ID     string `json:"id"`
			Action Action `json:"action"`
		}
		if err := ctx.ShouldBindJSON(&req); err != nil {
			ctx.JSON(http.StatusBadRequest, gin.H{"error": "请求体需为 {\"id\":\"...\",\"action\":{...}}"})
			return
		}
		if req.Action.Tool == "" && req.Action.Signature == "" {
			ctx.JSON(http.StatusBadRequest, gin.H{"error": "action.tool 或 action.signature 至少提供一个"})
			return
		}
		dec := m.Observe(req.ID, req.Action)
		ctx.JSON(http.StatusOK, dec)
	})
	rg.POST("/enhanced/reflector/reset", func(ctx *gin.Context) {
		var req struct {
			ID string `json:"id"`
		}
		if err := ctx.ShouldBindJSON(&req); err != nil {
			ctx.JSON(http.StatusBadRequest, gin.H{"error": "请求体需为 {\"id\":\"...\"}"})
			return
		}
		m.Reset(req.ID)
		ctx.JSON(http.StatusOK, gin.H{"status": "reset", "id": req.ID})
	})
}
