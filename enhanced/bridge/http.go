package bridge

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

// Service 持有调用用户桥时使用的 HTTP 客户端(带超时),并暴露 /enhanced/bridge/* 接口。
// 它是纯 enhanced 层:不触碰主循环,只负责"触发对桥的调用并消费返回"。
type Service struct {
	client *http.Client
}

// New 构造一个带默认超时的 bridge 服务。桥通常在同机 127.0.0.1,给 15s 足够宽裕,
// 又不至于在桥卡住时无限等待。
func New() *Service {
	return &Service{client: &http.Client{Timeout: 15 * time.Second}}
}

// RegisterRoutes 挂载一键导入接口(建议挂在需鉴权的 protected 组):
//
//	POST /enhanced/bridge/import  触发对用户桥的调用,返回归一后的渠道草稿
//
// 平台只发起调用并回填;登入/授权/凭据全在用户自己的桥里。
func (s *Service) RegisterRoutes(rg gin.IRouter) {
	rg.POST("/enhanced/bridge/import", s.handleImport)
}

func (s *Service) handleImport(ctx *gin.Context) {
	var req ImportRequest
	if err := ctx.ShouldBindJSON(&req); err != nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": `请求体需为 {"base_url":"...","key":"...","login":bool,"path":"..."}`})
		return
	}
	draft, err := Import(ctx.Request.Context(), s.client, req)
	if err != nil {
		// 502:平台侧外壳本身没问题,是上游(用户桥)不可达/返回异常。给清晰错误,不卡死。
		ctx.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	ctx.JSON(http.StatusOK, draft)
}
