package egress

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// PreflightConfig 出口自检配置: 执行工具前先经配置好的出口打一次 IP-echo,
// 确认出口 IP ≠ 节点真实 IP(没从真实 IP 泄露)。
//
// 这是对"云端联调不了真 VPN"的补强: 用户在自己机器上一跑, 节点启动时就会
// 实地验证出口真的生效, 验证不过默认拒绝启动(fail-closed), 绝不从真实 IP 出站。
type PreflightConfig struct {
	// EchoURL 返回"调用方公网 IP"的端点(如自建 echo 服务或 https://api.ipify.org)。
	// 空 = 不自检(节点启动时只告警"未验证出口", 不阻断)。联系哪个端点由用户自己选,
	// 本模块不内置默认外部服务, 避免未经用户选择就对外发请求。
	EchoURL string `yaml:"echo_url,omitempty" json:"echo_url,omitempty"`

	// Require 自检不通过时是否 fail-closed(拒绝节点启动/执行)。
	// 指针: nil = 默认 true(配了 echo_url 就从严); 显式 false = 只告警不阻断。
	Require *bool `yaml:"require,omitempty" json:"require,omitempty"`

	// ProbeCmd netns 模式(vpn/tun2socks)下在沙箱里取出口 IP 的命令模板,
	// 用 {{url}} 占位 echo_url。空 = 默认 "curl -fsS --max-time <t> {{url}}"。
	// (netns 出口在容器 netns 里, 进程内探测看不到, 必须在沙箱里探。)
	ProbeCmd string `yaml:"probe_cmd,omitempty" json:"probe_cmd,omitempty"`

	// TimeoutSeconds 单次探测超时(默认 15)。
	TimeoutSeconds int `yaml:"timeout_seconds,omitempty" json:"timeout_seconds,omitempty"`
}

// Enabled 是否配置了自检(有 echo_url)。
func (p PreflightConfig) Enabled() bool { return strings.TrimSpace(p.EchoURL) != "" }

// FailClosed 返回自检不通过时是否应阻断(默认 true)。
func (p PreflightConfig) FailClosed() bool { return p.Require == nil || *p.Require }

// Timeout 返回单次探测超时。
func (p PreflightConfig) Timeout() time.Duration {
	if p.TimeoutSeconds > 0 {
		return time.Duration(p.TimeoutSeconds) * time.Second
	}
	return 15 * time.Second
}

// Preflight 返回出口自检配置。
func (m *Manager) Preflight() PreflightConfig { return m.cfg.Preflight }

var ipPattern = regexp.MustCompile(`(?:[0-9]{1,3}\.){3}[0-9]{1,3}|(?:[0-9a-fA-F]{0,4}:){2,7}[0-9a-fA-F]{0,4}`)

// ParseIP 从 echo 响应里抽出第一个像 IP 的 token(兼容纯文本或 JSON 包裹)。
func ParseIP(body string) string {
	return strings.TrimSpace(ipPattern.FindString(body))
}

// ProbeDirectIP 以节点真实网络(不走任何代理/netns)请求 echo_url, 得到节点真实出口 IP。
// 这是对照基线: 工具若从这个 IP 出站就是泄露。
func (m *Manager) ProbeDirectIP(ctx context.Context, echoURL string, timeout time.Duration) (string, error) {
	return probeIP(ctx, &http.Transport{Proxy: nil}, echoURL, timeout)
}

// ProbeProxyIP 经当前代理(fixed/rotating/tor)请求 echo_url, 得到出口 IP。
// 仅应用层代理模式可用; netns 模式(vpn/tun2socks)进程内看不到出口, 返回错误, 由调用方走沙箱探测。
func (m *Manager) ProbeProxyIP(ctx context.Context, echoURL string, timeout time.Duration) (string, error) {
	if m.NetworkMode() != "" {
		return "", fmt.Errorf("netns 出口需在沙箱内探测, 不能进程内探测")
	}
	proxy := m.currentProxy()
	if proxy == "" {
		return "", fmt.Errorf("当前出口为直连, 无代理可探测")
	}
	pu, err := url.Parse(proxy)
	if err != nil {
		return "", fmt.Errorf("代理 URL 不合法: %w", err)
	}
	// http.Transport 原生支持 http(s) 与 socks5 代理 URL(socks5 走内置实现, 无需额外依赖)。
	return probeIP(ctx, &http.Transport{Proxy: http.ProxyURL(pu)}, echoURL, timeout)
}

func probeIP(ctx context.Context, transport http.RoundTripper, echoURL string, timeout time.Duration) (string, error) {
	if strings.TrimSpace(echoURL) == "" {
		return "", fmt.Errorf("未配置 echo_url")
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, echoURL, nil)
	if err != nil {
		return "", err
	}
	// 通用 UA, 不带任何身份信息。
	req.Header.Set("User-Agent", "cs2k-runner-egress-preflight")
	client := &http.Client{Transport: transport, Timeout: timeout}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("echo 端点返回 HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return "", err
	}
	ip := ParseIP(string(body))
	if ip == "" {
		return "", fmt.Errorf("echo 响应里没解析到 IP")
	}
	return ip, nil
}

// ProbeArgv 返回 netns 模式下在沙箱里取出口 IP 的命令(cmd, args)。
func (p PreflightConfig) ProbeArgv(echoURL string) (string, []string) {
	tmpl := strings.TrimSpace(p.ProbeCmd)
	if tmpl == "" {
		secs := int(p.Timeout().Seconds())
		return "curl", []string{"-fsS", "--max-time", fmt.Sprintf("%d", secs), echoURL}
	}
	fields := strings.Fields(strings.ReplaceAll(tmpl, "{{url}}", echoURL))
	if len(fields) == 0 {
		return "curl", []string{echoURL}
	}
	return fields[0], fields[1:]
}
