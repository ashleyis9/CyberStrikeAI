// Package subscription 是「Claude 订阅号」渠道的平台侧外壳(内嵌登录模块形态)。
//
// 严格边界(务必守住):登录 / OAuth / 凭据存储 / setup-token / 请求指纹 / 防封 这些逻辑,
// 全部由用户自己编写的「登录模块」负责,本仓库一行都不写、不实现、不背书。
// 平台只提供:一个「登录入口」hook 供用户模块注册 + 一个端点在按钮点击时调用它 +
// 把登录返回的连接信息回填成一条普通 openai_compatible 渠道 + 后续渠道管理(走现有能力)。
//
// 用户的登录模块在 init 时调用 Register(或 RegisterPoller)把实现挂上;未注册时平台
// 自动回退为「只支持手动填」(手动填那条完全不依赖本 hook)。
package subscription

import (
	"context"
	"strings"
	"sync"
)

// LoginResult 是登录模块登录成功后返回的连接信息,平台据此回填成一条 openai_compatible 渠道。
// 字段与对接规范一致;Pending/Handle 仅异步(b)方案用到。
type LoginResult struct {
	BaseURL       string   `json:"base_url"`
	Key           string   `json:"key"`
	Models        []string `json:"models"`
	Model         string   `json:"model"`
	ContextWindow int      `json:"context_window"`
	MaxOutput     int      `json:"max_output"`
	Name          string   `json:"name"`

	// Pending=true 表示登录尚未完成(异步方案 b,如等邮件授权),平台应带 Handle 轮询。
	Pending bool   `json:"pending"`
	Handle  string `json:"handle"`
}

// LoginProvider 是「登录入口」hook 的类型:给定账号标识,执行用户自己的 Claude 订阅登录,
// 完成后返回 LoginResult;失败返回明确 error(平台原样展示)。
//
// 异步登录二选一(在你的模块里决定,并在文档里告知平台用哪种):
//   - 阻塞式(a):阻塞到登录完成或超时,直接返回最终结果/错误;
//   - 轮询式(b):立即返回 {Pending:true, Handle:"<id>"},再由平台带 Handle 调 LoginPoller 轮询。
type LoginProvider func(ctx context.Context, account string) (LoginResult, error)

// LoginPoller 是异步方案(b)的轮询入口:平台拿着 Handle 反复问登录是否完成。
// 未完成返回 {Pending:true, Handle:...};完成返回最终结果;失败返回 error。可选,不注册即视为只支持阻塞式。
type LoginPoller func(ctx context.Context, handle string) (LoginResult, error)

var (
	mu       sync.RWMutex
	provider LoginProvider
	poller   LoginPoller
)

// Register 挂上登录入口实现。用户的登录模块在 init 时调用:
//
//	func init() { subscription.Register(func(ctx context.Context, account string) (subscription.LoginResult, error) { ... }) }
//
// 传 nil 可注销(主要给测试用)。
func Register(p LoginProvider) {
	mu.Lock()
	defer mu.Unlock()
	provider = p
}

// RegisterPoller 挂上异步方案(b)的轮询入口(可选)。
func RegisterPoller(p LoginPoller) {
	mu.Lock()
	defer mu.Unlock()
	poller = p
}

// Registered 报告是否已有登录入口注册(前端据此决定是否展示「一键登录导入」按钮)。
func Registered() bool {
	mu.RLock()
	defer mu.RUnlock()
	return provider != nil
}

func currentProvider() LoginProvider {
	mu.RLock()
	defer mu.RUnlock()
	return provider
}

func currentPoller() LoginPoller {
	mu.RLock()
	defer mu.RUnlock()
	return poller
}

// draftFromResult 把登录模块返回的结果归一成回填前端的渠道草稿(provider 恒为 openai_compatible)。
func draftFromResult(r LoginResult) ChannelDraft {
	model := strings.TrimSpace(r.Model)
	if model == "" {
		for _, m := range r.Models {
			if s := strings.TrimSpace(m); s != "" {
				model = s
				break
			}
		}
	}
	window := r.ContextWindow
	if window < 0 {
		window = 0
	}
	maxOut := r.MaxOutput
	if maxOut < 0 {
		maxOut = 0
	}
	return ChannelDraft{
		Provider:            "openai_compatible",
		Name:                strings.TrimSpace(r.Name),
		BaseURL:             strings.TrimSpace(r.BaseURL),
		APIKey:              strings.TrimSpace(r.Key),
		Model:               model,
		Models:              r.Models,
		ContextWindow:       window,
		MaxCompletionTokens: maxOut,
	}
}
