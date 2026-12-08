// Package bridge 是「Claude 订阅号(经桥)」渠道的平台侧外壳。
//
// 严格边界(务必守住):登入/授权/凭据抓取/请求指纹等全部由用户自己维护的外部
// 程序「claude-bridge」负责,不在本仓库实现。本包只做"连接配置的触发与导入":
// 向用户桥暴露的一个 HTTP 端点发起请求,消费它返回的连接信息,归一成一条普通的
// openai_compatible 渠道草稿回填给前端。平台不实现任何登录逻辑,只发起调用、接收返回。
//
// 桥接口契约(平台作为调用方):
//
//	请求:   GET  {base_url}{path}        (默认 path=/instance-info,用 BRIDGE_KEY 作 Bearer 鉴权)
//	        或 POST {base_url}{path}      (login=true 时,约定 path=/login,由桥执行登录后返回同样结构)
//	期望返回 JSON(至少):
//	        {
//	          "base_url":       "http://127.0.0.1:8787/v1",  // 回填给渠道的 OpenAI 兼容端点
//	          "key":            "sk-bridge-...",             // 回填给渠道的 api_key(BRIDGE_KEY)
//	          "models":         ["claude-opus-4-1", ...],    // 可选:可用模型列表
//	          "model":          "claude-opus-4-1",           // 可选:默认模型(缺省取 models[0])
//	          "context_window": 200000,                      // 可选
//	          "max_output":     32000,                       // 可选:= max_completion_tokens
//	          "name":           "Claude 订阅-主力"           // 可选:展示名
//	        }
//
// 实现要容错:桥不可达、超时、非 200、字段缺失、JSON 非法都给清晰报错,绝不卡死。
package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// DefaultInfoPath 是一键导入默认请求的信息端点(GET)。
const DefaultInfoPath = "/instance-info"

// DefaultLoginPath 是「点按钮触发登录」时默认请求的端点(POST),由桥执行登录后返回同样结构。
const DefaultLoginPath = "/login"

// maxBodyBytes 限制读取桥返回体的大小,避免异常返回拖垮内存。
const maxBodyBytes = 1 << 20 // 1 MiB

// ImportRequest 是平台向用户桥发起一次导入/登录调用的入参。
type ImportRequest struct {
	// BaseURL 是桥的根地址(例如 http://127.0.0.1:8787)。为了容错,若填成了交付信息里
	// 以 /v1 结尾的 OpenAI 端点,也会被自动剥掉 /v1 再拼接 Path。
	BaseURL string `json:"base_url"`
	// Key 是 BRIDGE_KEY,作为 Authorization: Bearer 发给桥。
	Key string `json:"key"`
	// Path 是信息/登录端点路径;留空时按 Login 取 DefaultInfoPath / DefaultLoginPath。
	Path string `json:"path"`
	// Login=true 用 POST 调用登录端点(让桥先执行登录再返回);否则 GET 拉信息。
	Login bool `json:"login"`
}

// ChannelDraft 是归一后的渠道草稿,直接回填进前端「添加渠道」表单,
// 保存后就是一条普通的 openai_compatible 渠道,连接测试/拉模型/选模型与其它渠道无异。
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

// bridgeResponse 对应桥返回体;字段尽量宽松(多个别名)以容忍不同桥实现。
type bridgeResponse struct {
	BaseURL             string   `json:"base_url"`
	APIBase             string   `json:"api_base"` // 别名
	Key                 string   `json:"key"`
	APIKey              string   `json:"api_key"`      // 别名
	BridgeKey           string   `json:"bridge_key"`   // 别名
	Model               string   `json:"model"`
	Models              []string `json:"models"`
	ContextWindow       int      `json:"context_window"`
	MaxOutput           int      `json:"max_output"`
	MaxCompletionTokens int      `json:"max_completion_tokens"` // 别名
	Name                string   `json:"name"`
	Error               string   `json:"error"` // 桥自报错误(即便 HTTP 200)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func firstPositive(values ...int) int {
	for _, v := range values {
		if v > 0 {
			return v
		}
	}
	return 0
}

// infoURL 根据桥根地址 + path 拼出要请求的完整 URL。容错:剥掉 BaseURL 结尾的 /v1。
func infoURL(baseURL, path string) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		return "", fmt.Errorf("请填写桥地址(base_url)")
	}
	if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
		return "", fmt.Errorf("桥地址需以 http:// 或 https:// 开头")
	}
	// 用户常把交付信息里以 /v1 结尾的 OpenAI 端点误填进来,这里容错剥掉。
	base = strings.TrimSuffix(base, "/v1")
	base = strings.TrimRight(base, "/")
	p := strings.TrimSpace(path)
	if p == "" {
		return "", fmt.Errorf("内部错误:未指定桥端点路径")
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return base + p, nil
}

// Import 向用户桥发起一次调用并把返回归一成渠道草稿。httpClient 由调用方提供(带超时)。
func Import(ctx context.Context, httpClient *http.Client, req ImportRequest) (ChannelDraft, error) {
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	path := strings.TrimSpace(req.Path)
	method := http.MethodGet
	if req.Login {
		method = http.MethodPost
		if path == "" {
			path = DefaultLoginPath
		}
	} else if path == "" {
		path = DefaultInfoPath
	}

	url, err := infoURL(req.BaseURL, path)
	if err != nil {
		return ChannelDraft{}, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, method, url, nil)
	if err != nil {
		return ChannelDraft{}, fmt.Errorf("构造请求失败: %w", err)
	}
	if key := strings.TrimSpace(req.Key); key != "" {
		httpReq.Header.Set("Authorization", "Bearer "+key)
	}
	httpReq.Header.Set("Accept", "application/json")

	resp, err := httpClient.Do(httpReq)
	if err != nil {
		return ChannelDraft{}, fmt.Errorf("连接桥失败(请确认桥已启动且地址正确): %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return ChannelDraft{}, fmt.Errorf("读取桥返回失败: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		snippet := strings.TrimSpace(string(body))
		if len(snippet) > 300 {
			snippet = snippet[:300] + "…"
		}
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return ChannelDraft{}, fmt.Errorf("桥拒绝鉴权(HTTP %d),请检查 BRIDGE_KEY 是否正确", resp.StatusCode)
		}
		if snippet == "" {
			return ChannelDraft{}, fmt.Errorf("桥返回非 200(HTTP %d)", resp.StatusCode)
		}
		return ChannelDraft{}, fmt.Errorf("桥返回非 200(HTTP %d): %s", resp.StatusCode, snippet)
	}

	var parsed bridgeResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return ChannelDraft{}, fmt.Errorf("桥返回的不是合法 JSON: %w", err)
	}
	if msg := strings.TrimSpace(parsed.Error); msg != "" {
		return ChannelDraft{}, fmt.Errorf("桥报告错误: %s", msg)
	}

	draft := ChannelDraft{
		Provider:            "openai_compatible",
		Name:                strings.TrimSpace(parsed.Name),
		BaseURL:             firstNonEmpty(parsed.BaseURL, parsed.APIBase, req.BaseURL),
		APIKey:              firstNonEmpty(parsed.Key, parsed.APIKey, parsed.BridgeKey, req.Key),
		Models:              parsed.Models,
		ContextWindow:       firstPositive(parsed.ContextWindow),
		MaxCompletionTokens: firstPositive(parsed.MaxOutput, parsed.MaxCompletionTokens),
	}
	draft.Model = strings.TrimSpace(parsed.Model)
	if draft.Model == "" && len(parsed.Models) > 0 {
		draft.Model = strings.TrimSpace(parsed.Models[0])
	}

	if draft.BaseURL == "" {
		return ChannelDraft{}, fmt.Errorf("桥返回里没有 base_url,也未填写桥地址,无法生成渠道")
	}
	if draft.APIKey == "" {
		return ChannelDraft{}, fmt.Errorf("桥返回里没有 key,也未填写 BRIDGE_KEY,无法生成渠道")
	}
	return draft, nil
}
