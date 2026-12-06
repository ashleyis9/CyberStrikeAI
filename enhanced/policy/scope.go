package policy

import (
	"fmt"
	"net"
	"net/url"
	"sort"
	"strings"

	"cyberstrike-ai/enhanced/risk"
)

// Scope 是一次任务的授权目标清单 (网段/IP/域名)。只读、可并发使用。
// 语义是白名单: 目标必须落在清单内才放行 —— 这正是 toolguard(正则 Deny)做不到
// 的"取反"语义 (Go RE2 无负向断言), 所以必须在授权器里自己判。
type Scope struct {
	nets    []*net.IPNet // CIDR / 单 IP(/32、/128)
	domains []string     // 小写、无前导点; 命中自身或其子域
	raw     []string     // 原始条目, 仅用于拼可读提示
}

// ParseScope 解析清单条目。每条可以是 CIDR、单个 IP、域名, 或带 scheme 的 URL。
// 返回解析成功的 Scope 与无法识别条目的告警 (不致命, 便于配置排错)。
func ParseScope(entries []string) (*Scope, []string) {
	s := &Scope{}
	var warnings []string
	for _, raw := range entries {
		item := strings.TrimSpace(raw)
		if item == "" {
			continue
		}
		s.raw = append(s.raw, item)
		// URL → 取 host
		if strings.Contains(item, "://") {
			if u, err := url.Parse(item); err == nil && u.Hostname() != "" {
				item = u.Hostname()
			}
		}
		// CIDR
		if _, ipnet, err := net.ParseCIDR(item); err == nil {
			s.nets = append(s.nets, ipnet)
			continue
		}
		// 单 IP → /32 或 /128
		if ip := net.ParseIP(item); ip != nil {
			bits := 32
			if ip.To4() == nil {
				bits = 128
			}
			s.nets = append(s.nets, &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)})
			continue
		}
		// 域名 (去掉可能的 :port、前导通配与前导点; *.lab.local 等价于 lab.local 及其子域)
		host := strings.ToLower(hostOnly(item))
		host = strings.TrimPrefix(host, "*.")
		host = strings.TrimPrefix(host, ".")
		if looksLikeDomain(host) {
			s.domains = append(s.domains, host)
			continue
		}
		warnings = append(warnings, fmt.Sprintf("无法识别的 scope 条目(既非 CIDR/IP 也非域名): %q", raw))
	}
	sort.Strings(s.domains)
	return s, warnings
}

// Empty 判断 scope 是否没有任何有效条目。
func (s *Scope) Empty() bool {
	return s == nil || (len(s.nets) == 0 && len(s.domains) == 0)
}

// Describe 返回清单的简短可读描述, 用于被拦提示。
func (s *Scope) Describe() string {
	if s == nil || len(s.raw) == 0 {
		return "(空)"
	}
	return strings.Join(s.raw, ", ")
}

// Contains 判断单个目标 (IP / 域名 / 带端口的主机) 是否落在授权清单内。
func (s *Scope) Contains(target string) bool {
	if s == nil {
		return false
	}
	host := hostOnly(strings.TrimSpace(target))
	if host == "" {
		return false
	}
	// 目标本身是一个网段 (如 masscan 10.0.0.0/24): 要求它是某个授权网段的子集
	// (同族且不比授权网段更宽) 才算在界内。
	if ip, tnet, err := net.ParseCIDR(host); err == nil {
		tOnes, _ := tnet.Mask.Size()
		for _, n := range s.nets {
			nOnes, _ := n.Mask.Size()
			if n.Contains(ip) && nOnes <= tOnes {
				return true
			}
		}
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		for _, n := range s.nets {
			if n.Contains(ip) {
				return true
			}
		}
		return false
	}
	host = strings.TrimPrefix(strings.ToLower(host), ".")
	for _, d := range s.domains {
		if host == d || strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return false
}

// extractTargets 从工具调用参数里抽出需要做 scope 判定的目标主机列表。
//   - 工具在风险表里列了 targets 参数 → 只看这些参数
//   - 列了但为空 → 该工具无网络目标, 返回空 (scope 不拦)
//   - GUI/CUA 工具(gui_prefixes 命中) → 只从 url 类参数抽 host (见下方分支)
//   - 其余未列出的工具(含普通外部 MCP) → 通用兜底: 扫描全部字符串参数里的 IP/域名/URL
//
// 返回去重后的目标主机串。CUA 分支 (定稿方案 §9) 已实现: cua-driver::* 这类图形操作
// 只对浏览器导航的 url 参数做域名/IP 判定, 窗口/坐标动作无语义目标, 靠隔离+HITL 兜底。
func extractTargets(table *risk.Table, toolName string, args map[string]interface{}) []string {
	seen := map[string]struct{}{}
	var out []string
	add := func(host string) {
		h := hostOnly(strings.TrimSpace(host))
		if h == "" {
			return
		}
		if _, ok := seen[h]; ok {
			return
		}
		seen[h] = struct{}{}
		out = append(out, h)
	}

	params, known := table.TargetParams(toolName)
	if known {
		if len(params) == 0 {
			return nil // 显式声明无网络目标
		}
		for _, p := range params {
			for _, tok := range hostTokens(args[p]) {
				add(tok)
			}
		}
		return out
	}

	// CUA / 图形操作类外部 MCP (cua-driver::* 等, 见 tool_risk.yaml gui_prefixes):
	// 动作目标是窗口/应用/像素坐标, 不是 IP/域名。只有浏览器导航类动作的 url 参数
	// 承载真正的网络目标 —— 只从这些参数抽 host 做域名/IP 判定, 其余 GUI 动作
	// (点击/输入/坐标) 抽不到语义目标, 交给环境隔离(专用 VM)+档位 HITL 兜底
	// (定稿方案 §9 分层覆盖)。绝不套用下面的"扫全部字符串参数"兜底, 否则窗口标题
	// 里偶然的 "example.com" 会被误当成网络目标。
	if table.IsGUITool(toolName) {
		for _, p := range table.GUIURLParams() {
			for _, tok := range hostTokens(args[p]) {
				add(tok)
			}
		}
		return out
	}

	// 未知工具: 遍历所有字符串参数, 尽量找出目标 token。
	var walk func(v interface{})
	walk = func(v interface{}) {
		switch val := v.(type) {
		case string:
			for _, tok := range hostTokensFromString(val) {
				add(tok)
			}
		case map[string]interface{}:
			for _, vv := range val {
				walk(vv)
			}
		case []interface{}:
			for _, vv := range val {
				walk(vv)
			}
		}
	}
	walk(map[string]interface{}(args))
	return out
}

// hostTokens 从单个参数值 (可能是 string、[]interface{} 等) 里取主机 token。
func hostTokens(v interface{}) []string {
	switch val := v.(type) {
	case string:
		return hostTokensFromString(val)
	case []interface{}:
		var out []string
		for _, item := range val {
			out = append(out, hostTokens(item)...)
		}
		return out
	default:
		return nil
	}
}

// hostTokensFromString 把一个字符串拆成可能的主机/IP/CIDR token。
// 处理 URL、逗号/空格分隔的多目标、以及裸 IP/域名。只保留"像目标"的 token,
// 过滤掉明显是本地文件路径、选项等的噪声。
func hostTokensFromString(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	fields := strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == ';'
	})
	var out []string
	for _, f := range fields {
		f = strings.TrimSpace(f)
		if f == "" || strings.HasPrefix(f, "-") {
			continue // 跳过命令行选项
		}
		if strings.Contains(f, "://") {
			if u, err := url.Parse(f); err == nil && u.Hostname() != "" {
				out = append(out, u.Hostname())
				continue
			}
		}
		h := hostOnly(f)
		if net.ParseIP(h) != nil || isCIDR(f) || looksLikeDomain(strings.ToLower(h)) {
			out = append(out, h)
		}
	}
	return out
}

// hostOnly 去掉 URL scheme、路径、端口, 只留主机部分。
func hostOnly(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil && u.Hostname() != "" {
			return u.Hostname()
		}
	}
	// CIDR 原样返回 (供 Contains 前再判定; 但 Contains 只吃单主机, CIDR 这里不拆)
	if isCIDR(s) {
		return s
	}
	// 去路径
	if i := strings.IndexAny(s, "/\\"); i >= 0 {
		s = s[:i]
	}
	// 去端口 (host:port), 注意 IPv6 带 [] 的情况
	if strings.HasPrefix(s, "[") {
		if j := strings.Index(s, "]"); j >= 0 {
			return s[1:j]
		}
	}
	if strings.Count(s, ":") == 1 {
		host, _, err := net.SplitHostPort(s)
		if err == nil && host != "" {
			return host
		}
	}
	return s
}

func isCIDR(s string) bool {
	_, _, err := net.ParseCIDR(strings.TrimSpace(s))
	return err == nil
}

// looksLikeDomain 粗判一个 token 是否像域名 (含点、无空格、非纯数字路径)。
// 目的是在通用兜底时过滤掉文件名、普通单词等噪声, 降低误拦。
func looksLikeDomain(s string) bool {
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "" || strings.Contains(s, " ") {
		return false
	}
	if !strings.Contains(s, ".") {
		return false
	}
	// 末段需是字母结尾的 TLD-ish (排除 1.2.3.x 这类已被 IP 判定接走的情况)
	parts := strings.Split(s, ".")
	last := parts[len(parts)-1]
	if last == "" {
		return false
	}
	for _, r := range last {
		if !(r >= 'a' && r <= 'z') {
			return false
		}
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '-' || r == '_' || r == '*') {
			return false
		}
	}
	return true
}
