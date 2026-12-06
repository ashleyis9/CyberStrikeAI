package sandbox

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

// RegisterRoutes 把沙箱的运行时接口挂到给定路由组 (建议挂在需鉴权的 protected 组)。
//
//	GET  /enhanced/sandbox/status   查看后端可用性与当前策略
//	PUT  /enhanced/sandbox/policy    热切沙箱策略 body: Policy
//	POST /enhanced/sandbox/run       在沙箱里执行一次 body: Spec (危险操作, 受 RBAC/档位约束)
//
// 注: /run 会真正执行命令, 必须挂在鉴权组, 并建议仅在激进/标准档开放。
func (s *Sandbox) RegisterRoutes(rg gin.IRouter) {
	rg.GET("/enhanced/sandbox/status", func(ctx *gin.Context) {
		ctx.JSON(http.StatusOK, s.Status())
	})
	rg.PUT("/enhanced/sandbox/policy", func(ctx *gin.Context) {
		var p Policy
		if err := ctx.ShouldBindJSON(&p); err != nil {
			ctx.JSON(http.StatusBadRequest, gin.H{"error": "请求体需为 sandbox.Policy JSON"})
			return
		}
		s.SetPolicy(p)
		ctx.JSON(http.StatusOK, s.Status())
	})
	rg.POST("/enhanced/sandbox/run", func(ctx *gin.Context) {
		var spec Spec
		if err := ctx.ShouldBindJSON(&spec); err != nil {
			ctx.JSON(http.StatusBadRequest, gin.H{"error": "请求体需为 sandbox.Spec JSON"})
			return
		}
		if spec.Cmd == "" {
			ctx.JSON(http.StatusBadRequest, gin.H{"error": "spec.cmd 必填"})
			return
		}
		// HTTP 层给一个比任意 Spec 都宽松的硬保底总超时, 防止请求悬挂。
		rctx, cancel := context.WithTimeout(ctx.Request.Context(), 15*time.Minute)
		defer cancel()
		res, err := s.Run(rctx, spec)
		if err != nil {
			ctx.JSON(http.StatusBadGateway, gin.H{"error": err.Error(), "result": res})
			return
		}
		ctx.JSON(http.StatusOK, res)
	})
}
