package policy

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// RegisterRoutes 把两开关的运行时热切接口挂到给定路由组 (建议挂在需鉴权的 protected 组)。
//
//	GET  /enhanced/status  查看当前档位 + scope 状态 (供 UI / IM 回传)
//	PUT  /enhanced/gear     切换档位         body: {"gear":"aggressive|standard|cautious"}
//	PUT  /enhanced/scope    切换 scope 开关   body: {"enabled":true,"entries":["10.0.1.0/24","*.lab.local"]}
func (c *Controller) RegisterRoutes(rg gin.IRouter) {
	rg.GET("/enhanced/status", c.handleStatus)
	rg.PUT("/enhanced/gear", c.handleSetGear)
	rg.PUT("/enhanced/scope", c.handleSetScope)
	// 阶段六 item6: CUA 窗口/应用名持久护栏 (随档位存活)。
	rg.GET("/enhanced/cua/window_guard", c.handleGetCUAWindowGuard)
	rg.PUT("/enhanced/cua/window_guard", c.handleSetCUAWindowGuard)
}

func (c *Controller) handleStatus(ctx *gin.Context) {
	ctx.JSON(http.StatusOK, c.Status())
}

func (c *Controller) handleSetGear(ctx *gin.Context) {
	var req struct {
		Gear string `json:"gear"`
	}
	if err := ctx.ShouldBindJSON(&req); err != nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": "请求体需为 {\"gear\": \"...\"}"})
		return
	}
	g, ok := ParseGear(req.Gear)
	if !ok {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": "未知档位, 可用: aggressive/standard/cautious (激进/标准/谨慎)"})
		return
	}
	if err := c.ApplyGear(g); err != nil {
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	ctx.JSON(http.StatusOK, c.Status())
}

func (c *Controller) handleGetCUAWindowGuard(ctx *gin.Context) {
	ctx.JSON(http.StatusOK, gin.H{"rules": c.CUAWindowRules()})
}

func (c *Controller) handleSetCUAWindowGuard(ctx *gin.Context) {
	var req struct {
		Rules []CUAWindowGuardRule `json:"rules"`
	}
	if err := ctx.ShouldBindJSON(&req); err != nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": "请求体需为 {\"rules\":[{\"windows\":[\"...\"],\"pattern\":\"...\",\"name\":\"...\"}]}"})
		return
	}
	if err := c.SetCUAWindowRules(req.Rules); err != nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	ctx.JSON(http.StatusOK, gin.H{"rules": c.CUAWindowRules(), "status": c.Status()})
}

func (c *Controller) handleSetScope(ctx *gin.Context) {
	var req struct {
		Enabled bool     `json:"enabled"`
		Entries []string `json:"entries"`
	}
	if err := ctx.ShouldBindJSON(&req); err != nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": "请求体需为 {\"enabled\": bool, \"entries\": [\"...\"]}"})
		return
	}
	warnings := c.SetScope(req.Enabled, req.Entries)
	resp := gin.H{"status": c.Status()}
	if len(warnings) > 0 {
		resp["warnings"] = warnings
	}
	ctx.JSON(http.StatusOK, resp)
}
