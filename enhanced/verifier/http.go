package verifier

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

// RegisterRoutes 把交付验收接口挂到给定路由组 (建议挂在需鉴权的 protected 组)。
//
//	POST /enhanced/verifier/verify   执行一次交付验收 (推送前闸门)
//	                                 body: {"plan":{...},"evidence":{...}}
//	                                 返回 Report; Report.passed 为真才应放行推送。
//	GET  /enhanced/verifier/status   查看验收器能力 (是否配置沙箱/审计器)
func (v *Verifier) RegisterRoutes(rg gin.IRouter) {
	rg.POST("/enhanced/verifier/verify", func(ctx *gin.Context) {
		var req struct {
			Plan     Plan     `json:"plan"`
			Evidence Evidence `json:"evidence"`
		}
		if err := ctx.ShouldBindJSON(&req); err != nil {
			ctx.JSON(http.StatusBadRequest, gin.H{"error": "请求体需为 {\"plan\":{...},\"evidence\":{...}}"})
			return
		}
		rctx, cancel := context.WithTimeout(ctx.Request.Context(), 20*time.Minute)
		defer cancel()
		rep := v.Verify(rctx, req.Plan, req.Evidence)
		// 验收不通过返回 200 + passed=false (验收"成功地判定为不通过"不是 HTTP 错误);
		// 调用方按 body.passed 决定是否放行。
		ctx.JSON(http.StatusOK, rep)
	})
	rg.GET("/enhanced/verifier/status", func(ctx *gin.Context) {
		ctx.JSON(http.StatusOK, gin.H{
			"sandbox_configured": v.sb != nil,
			"audit_configured":   v.audit != nil,
		})
	})
}
