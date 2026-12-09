package subscription

// login_local.go 是「Claude 订阅号」登录入口的**平台侧调用外壳(部署适配器)**。
//
// 严格边界:本文件不含任何登录 / OAuth / 凭据 / setup-token / 防封指纹逻辑——那些全在用户
// 本机自写的 login-module(node)里。本文件只做纯 HTTP 转发:
//   - 调用户本机 `POST 127.0.0.1:18900/login` 触发登录、拿回连接信息;
//   - 后台轮询用户本机 `GET 127.0.0.1:18900/flow/status`,把阶段转报给平台做弹窗展示;
//   - flow_id 由平台前端自动生成并经 ctx 传入,这里用 FlowID(ctx) 取出,用户完全不用管。
//
// 要对接的地址/字段只在本文件一处:
//   - 默认 login-module 地址 http://127.0.0.1:18900(改 loginModuleBaseURL)
//   - /login 返回字段按 {base_url,key,model,context_window,max_output_tokens}(改 loginResp)
//   - /flow/status 返回字段按 {stage,detail}(改 flowStatusResp)
// 对不上就改这里,其它文件不用动。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// loginModuleBaseURL 是用户本机 login-module 的根地址。对不上改这一处。
const loginModuleBaseURL = "http://127.0.0.1:18900"

func init() {
	// 选的阻塞式(a):阻塞到 login-module 返回连接信息或超时(平台侧超时默认 8 分钟)。
	Register(loginViaLocalModule)
}

// loginResp 对应用户 login-module 的 POST /login 返回体。字段名对不上改这里。
type loginResp struct {
	BaseURL         string `json:"base_url"`
	Key             string `json:"key"`
	Model           string `json:"model"`
	ContextWindow   int    `json:"context_window"`
	MaxOutputTokens int    `json:"max_output_tokens"`
}

// flowStatusResp 对应用户 login-module 的 GET /flow/status 返回体。字段名对不上改这里。
type flowStatusResp struct {
	Stage  string `json:"stage"`
	Detail string `json:"detail"`
}

func loginViaLocalModule(ctx context.Context, account string) (LoginResult, error) {
	flowID := FlowID(ctx) // 平台前端自动生成并传进来的,用户不用管

	// 后台轮询用户现有的 /flow/status,把阶段转报给平台(仅用于弹窗显示);login-module 无需改动。
	stop := make(chan struct{})
	defer close(stop)
	if flowID != "" {
		go reportFlowStages(ctx, flowID, account, stop)
	}

	// 阻塞式登录:调用户本机 login-module,等它完成返回连接信息。
	body, _ := json.Marshal(map[string]string{"account": account, "flow_id": flowID})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, loginModuleBaseURL+"/login", bytes.NewReader(body))
	if err != nil {
		return LoginResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return LoginResult{}, fmt.Errorf("登录模块不可达(确认 login-module 已在 %s 启动): %w", loginModuleBaseURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return LoginResult{}, fmt.Errorf("登录模块返回 HTTP %d", resp.StatusCode)
	}
	var r loginResp
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return LoginResult{}, fmt.Errorf("登录模块返回非法 JSON: %w", err)
	}
	return LoginResult{
		BaseURL:       strings.TrimSpace(r.BaseURL),
		Key:           strings.TrimSpace(r.Key),
		Model:         strings.TrimSpace(r.Model),
		ContextWindow: r.ContextWindow,
		MaxOutput:     r.MaxOutputTokens,
	}, nil
}

// reportFlowStages 每秒轮询一次 /flow/status,把阶段转报给平台;登录返回或 ctx 结束即停。
func reportFlowStages(ctx context.Context, flowID, account string, stop <-chan struct{}) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ctx.Done():
			return
		case <-tick.C:
			if s, d := fetchFlowStatus(ctx, account); s != "" {
				ReportProgress(flowID, s, d)
			}
		}
	}
}

// fetchFlowStatus 读 login-module 的 /flow/status。它需要 ?account=<名字> 定位对应登录流,
// 没有 account 时 login-module 返回 {stage:"idle"},所以这里必须带上 account。
func fetchFlowStatus(ctx context.Context, account string) (string, string) {
	statusURL := loginModuleBaseURL + "/flow/status?account=" + url.QueryEscape(account)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, statusURL, nil)
	if err != nil {
		return "", ""
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", ""
	}
	defer resp.Body.Close()
	var s flowStatusResp
	_ = json.NewDecoder(resp.Body).Decode(&s)
	return strings.TrimSpace(s.Stage), strings.TrimSpace(s.Detail)
}
