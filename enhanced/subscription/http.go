package subscription

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// ChannelDraft 是归一后的渠道草稿,直接回填进前端「添加渠道」表单。保存后就是一条普通的
// openai_compatible 渠道,连接测试/拉模型/选模型与其它渠道无异。
type ChannelDraft struct {
	Name                string   `json:"name"`
	Provider            string   `json:"provider"` // 恒为 openai_compatible
	BaseURL             string   `json:"base_url"`
	APIKey              string   `json:"api_key"`
	Model               string   `json:"model"`
	Models              []string `json:"models,omitempty"`
	ContextWindow       int      `json:"context_window,omitempty"`
	MaxCompletionTokens int      `json:"max_completion_tokens,omitempty"`
}

// loginResponse 是 /login 与 /poll 的统一返回:要么已完成(draft),要么进行中(pending+handle)。
type loginResponse struct {
	Pending bool          `json:"pending"`
	Handle  string        `json:"handle,omitempty"`
	Draft   *ChannelDraft `json:"draft,omitempty"`
}

// Service 暴露 /enhanced/subscription/* 接口。它是纯 enhanced 层外壳:调用用户已注册的登录
// 入口并消费返回,不实现任何登录逻辑。
type Service struct {
	// Timeout 是单次调用登录入口/轮询的上限,防止用户模块卡住把请求挂死。
	Timeout time.Duration
}

// New 构造一个带默认超时的订阅服务。阻塞式(a)登录含邮件授权+浏览器自动授权可能很慢
// (实测登录模块阻塞上限约 5 分 30 秒),平台侧超时必须 ≥ 它否则会提前把请求掐断,
// 故默认给 8 分钟留足裕量;轮询式(b)单次 poll 很快返回 pending,同一超时也够用。
// 需要改时直接构造 &Service{Timeout: ...}。
func New() *Service {
	return &Service{Timeout: 8 * time.Minute}
}

// RegisterRoutes 挂载订阅登录接口(建议挂在需鉴权的 protected 组):
//
//	GET  /enhanced/subscription/status           前端据此判断是否展示「一键登录导入」按钮
//	POST /enhanced/subscription/login            按钮点击 → 调已注册的登录入口 → 回填/进行中
//	POST /enhanced/subscription/poll             异步方案(b)轮询登录是否完成
//	POST /enhanced/subscription/login/progress   登录模块/适配器上报本次登录(flow_id)的最新阶段
//	GET  /enhanced/subscription/login/progress   前端按 flow_id 轮询当前阶段用于展示
func (s *Service) RegisterRoutes(rg gin.IRouter) {
	rg.GET("/enhanced/subscription/status", s.handleStatus)
	rg.POST("/enhanced/subscription/login", s.handleLogin)
	rg.POST("/enhanced/subscription/poll", s.handlePoll)
	rg.POST("/enhanced/subscription/login/progress", s.handleReportProgress)
	rg.GET("/enhanced/subscription/login/progress", s.handleGetProgress)
}

func (s *Service) timeout() time.Duration {
	if s.Timeout <= 0 {
		return 120 * time.Second
	}
	return s.Timeout
}

func (s *Service) handleStatus(ctx *gin.Context) {
	ctx.JSON(http.StatusOK, gin.H{"registered": Registered()})
}

func (s *Service) handleLogin(ctx *gin.Context) {
	var req struct {
		Account string `json:"account"`
		FlowID  string `json:"flow_id"`
	}
	_ = ctx.ShouldBindJSON(&req)

	p := currentProvider()
	if p == nil {
		// 未注册 = 平台回退「只支持手动填」。给清晰提示,不是 500。
		ctx.JSON(http.StatusNotImplemented, gin.H{
			"error":      "尚未安装/注册 Claude 订阅登录模块,请改用手动填写(base_url / BRIDGE_KEY / 模型名)",
			"registered": false,
		})
		return
	}

	cctx, cancel := context.WithTimeout(ctx.Request.Context(), s.timeout())
	defer cancel()
	// 把前端生成的 flow_id 放进 ctx,登录入口用 FlowID(ctx) 取出,阶段上报据此关联。
	cctx = WithFlowID(cctx, req.FlowID)
	result, err := callProvider(cctx, p, strings.TrimSpace(req.Account))
	s.respond(ctx, result, err)
}

// handleReportProgress 接收登录模块/适配器推来的阶段。阶段取值不校验,未知阶段原样存。
func (s *Service) handleReportProgress(ctx *gin.Context) {
	var req struct {
		FlowID string `json:"flow_id"`
		Stage  string `json:"stage"`
		Detail string `json:"detail"`
	}
	if err := ctx.ShouldBindJSON(&req); err != nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": `请求体需为 {"flow_id":"...","stage":"...","detail":"..."}`})
		return
	}
	if strings.TrimSpace(req.FlowID) == "" {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": "缺少 flow_id"})
		return
	}
	ReportProgress(req.FlowID, req.Stage, req.Detail)
	ctx.JSON(http.StatusOK, gin.H{"ok": true})
}

// handleGetProgress 供前端按 flow_id 轮询当前阶段;没有上报过返回 found:false(前端回落转圈)。
func (s *Service) handleGetProgress(ctx *gin.Context) {
	flowID := strings.TrimSpace(ctx.Query("flow_id"))
	if flowID == "" {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": "缺少 flow_id"})
		return
	}
	if stage, ok := Progress(flowID); ok {
		ctx.JSON(http.StatusOK, gin.H{"found": true, "stage": stage.Stage, "detail": stage.Detail, "at": stage.At})
		return
	}
	ctx.JSON(http.StatusOK, gin.H{"found": false})
}

func (s *Service) handlePoll(ctx *gin.Context) {
	var req struct {
		Handle string `json:"handle"`
	}
	_ = ctx.ShouldBindJSON(&req)
	handle := strings.TrimSpace(req.Handle)
	if handle == "" {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": "缺少 handle(轮询句柄)"})
		return
	}
	poll := currentPoller()
	if poll == nil {
		ctx.JSON(http.StatusNotImplemented, gin.H{"error": "登录模块未提供异步轮询入口(仅支持阻塞式登录)"})
		return
	}
	cctx, cancel := context.WithTimeout(ctx.Request.Context(), s.timeout())
	defer cancel()
	result, err := callPoller(cctx, poll, handle)
	s.respond(ctx, result, err)
}

// respond 把登录入口/轮询的返回归一成 HTTP 响应:进行中→pending+handle;完成→校验后回草稿;错误→502。
func (s *Service) respond(ctx *gin.Context, result LoginResult, err error) {
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			ctx.JSON(http.StatusGatewayTimeout, gin.H{"error": "登录模块超时未返回,请稍后重试或改用手动填写"})
			return
		}
		// 502:外壳本身没问题,是用户登录模块报的错。原样展示,不卡死。
		ctx.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	if result.Pending {
		if strings.TrimSpace(result.Handle) == "" {
			ctx.JSON(http.StatusBadGateway, gin.H{"error": "登录模块返回了进行中状态但没有给轮询句柄(handle)"})
			return
		}
		ctx.JSON(http.StatusOK, loginResponse{Pending: true, Handle: result.Handle})
		return
	}
	draft := draftFromResult(result)
	if draft.BaseURL == "" {
		ctx.JSON(http.StatusBadGateway, gin.H{"error": "登录模块没有返回 base_url,无法生成渠道"})
		return
	}
	if draft.APIKey == "" {
		ctx.JSON(http.StatusBadGateway, gin.H{"error": "登录模块没有返回 key,无法生成渠道"})
		return
	}
	ctx.JSON(http.StatusOK, loginResponse{Draft: &draft})
}

// callProvider / callPoller 把用户模块可能的 panic 兜住,绝不让一个坏模块把整台平台带崩。
func callProvider(ctx context.Context, p LoginProvider, account string) (result LoginResult, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = errPanic(r)
		}
	}()
	return p(ctx, account)
}

func callPoller(ctx context.Context, p LoginPoller, handle string) (result LoginResult, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = errPanic(r)
		}
	}()
	return p(ctx, handle)
}

func errPanic(r any) error {
	return errors.New("登录模块内部异常(panic),请检查你的登录模块实现")
}
