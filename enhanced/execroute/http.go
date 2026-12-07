package execroute

import (
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"
)

// deniedf 构造一个"被路由约束拒绝"的错误。
func deniedf(format string, a ...any) error {
	return &DeniedError{Msg: fmt.Sprintf(format, a...)}
}

// DeniedError 表示工具调用被执行设备路由约束拒绝。
type DeniedError struct{ Msg string }

func (e *DeniedError) Error() string { return e.Msg }

// RegisterRoutes 挂载执行设备相关接口(建议挂在 protected 组):
//
//	GET  /enhanced/exec/devices       列执行设备(VPS + 各节点, 含在线/备注名/标签)
//	PUT  /enhanced/exec/devices/:id   改某设备备注名/标签 body: DeviceMeta
//	GET  /enhanced/exec/select        查看当前选中执行设备
//	PUT  /enhanced/exec/select        设置当前选中执行设备 body: {"device":"vps|auto|<节点名>"}
func (r *Router) RegisterRoutes(rg gin.IRouter) {
	rg.GET("/enhanced/exec/devices", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"active":  r.Active(),
			"devices": r.Devices(c.Request.Context()),
		})
	})
	rg.PUT("/enhanced/exec/devices/:id", func(c *gin.Context) {
		id := c.Param("id")
		var meta DeviceMeta
		if err := c.ShouldBindJSON(&meta); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请求体需为 DeviceMeta JSON"})
			return
		}
		if err := r.store.Set(id, meta); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
	rg.GET("/enhanced/exec/select", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"active": r.Active()})
	})
	rg.PUT("/enhanced/exec/select", func(c *gin.Context) {
		var body struct {
			Device string `json:"device"`
		}
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请求体需为 {\"device\":\"...\"}"})
			return
		}
		r.SetActive(body.Device)
		c.JSON(http.StatusOK, gin.H{"active": r.Active()})
	})
}
