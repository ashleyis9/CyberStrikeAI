// Package logsan 是 CyberStrike 二开 enhanced 层的"日志净化"组件
// (定稿方案 v2 与沙箱并列的自建项, 阶段四顺手实现)。
//
// 用途: 在把工具/脚本输出、审计日志、交付报告落盘或回传给人之前, 对其中的
// 敏感信息 (API key、Bearer token、私钥块、口令、AWS 凭证等) 做脱敏替换,
// 避免红队运行里中转站 key、目标凭证等被动泄漏进日志与报告。
//
// 纯库: 无状态模式集 + 一个可登记"已知字面量密钥"的 Sanitizer。正则基于 Go RE2,
// 保守匹配 (宁可少脱敏也尽量不破坏正常内容的可读性; 真正的强脱敏靠登记字面量)。
package logsan

import (
	"regexp"
	"sort"
	"strings"
	"sync"
)

// Redacted 是脱敏后的占位符。
const Redacted = "[REDACTED]"

// builtinPatterns 是内置的敏感信息正则。每条命中段整体替换为 Redacted。
var builtinPatterns = []*regexp.Regexp{
	// Authorization: Bearer xxx / token xxx
	regexp.MustCompile(`(?i)(authorization\s*[:=]\s*)(bearer\s+|token\s+)?[A-Za-z0-9._\-]{12,}`),
	// 常见 key=value 形态的密钥 (api_key / apikey / secret / password / passwd / token / access_key)
	regexp.MustCompile(`(?i)\b(api[_-]?key|apikey|secret|secret[_-]?key|access[_-]?key|password|passwd|pwd|token|auth[_-]?token)\b\s*[:=]\s*["']?[^\s"'&]{6,}`),
	// OpenAI/Anthropic 风格 key: sk-xxx / sk-ant-xxx
	regexp.MustCompile(`\bsk-(ant-)?[A-Za-z0-9._\-]{16,}`),
	// AWS Access Key ID
	regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	// GitHub token
	regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}`),
	// JWT (三段 base64url)
	regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]{10,}`),
	// URL 里的 user:pass@
	regexp.MustCompile(`(?i)([a-z][a-z0-9+.\-]*://)[^\s:/@]+:[^\s:/@]+@`),
}

// privateKeyBlock 匹配 PEM 私钥块 (多行)。
var privateKeyBlock = regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?-----END [A-Z ]*PRIVATE KEY-----`)

// Sanitize 用内置模式对单个字符串脱敏。无状态, 开箱即用。
func Sanitize(s string) string {
	return defaultSanitizer.Sanitize(s)
}

var defaultSanitizer = New()

// Sanitizer 在内置模式之外, 支持登记"已知字面量密钥"进行精确整串替换
// (如从 config.yaml 读到的中转站 api_key、目标口令), 以及追加自定义正则。
type Sanitizer struct {
	mu       sync.RWMutex
	literals []string // 已按长度降序, 优先替换更长的, 避免子串残留
	extra    []*regexp.Regexp
}

// New 创建一个 Sanitizer。
func New() *Sanitizer { return &Sanitizer{} }

// AddLiteral 登记一个必须精确脱敏的字面量密钥 (过短或空白的忽略, 防止误伤)。
func (s *Sanitizer) AddLiteral(secret string) {
	secret = strings.TrimSpace(secret)
	if len(secret) < 4 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.literals {
		if e == secret {
			return
		}
	}
	s.literals = append(s.literals, secret)
	sort.Slice(s.literals, func(i, j int) bool { return len(s.literals[i]) > len(s.literals[j]) })
}

// AddLiterals 批量登记。
func (s *Sanitizer) AddLiterals(secrets ...string) {
	for _, v := range secrets {
		s.AddLiteral(v)
	}
}

// AddPattern 追加一条自定义正则 (命中段整体替换为 Redacted)。非法正则忽略并返回错误。
func (s *Sanitizer) AddPattern(expr string) error {
	re, err := regexp.Compile(expr)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.extra = append(s.extra, re)
	s.mu.Unlock()
	return nil
}

// Sanitize 先替换已登记字面量, 再跑私钥块与内置/自定义正则。
func (s *Sanitizer) Sanitize(in string) string {
	if in == "" {
		return in
	}
	out := in

	s.mu.RLock()
	lits := s.literals
	extra := s.extra
	s.mu.RUnlock()

	for _, lit := range lits {
		out = strings.ReplaceAll(out, lit, Redacted)
	}
	out = privateKeyBlock.ReplaceAllString(out, Redacted)
	for _, re := range builtinPatterns {
		out = sanitizeKeepingKey(re, out)
	}
	for _, re := range extra {
		out = re.ReplaceAllString(out, Redacted)
	}
	return out
}

// sanitizeKeepingKey 对形如 "key: value" 的命中, 保留键名与分隔, 只替换值部分,
// 让日志仍可读 (知道"这里有个 api_key 被脱敏"而非整行消失)。
// 对无分组键名的模式, 整体替换。
func sanitizeKeepingKey(re *regexp.Regexp, in string) string {
	return re.ReplaceAllStringFunc(in, func(m string) string {
		// 若命中段里有第一个 : 或 =, 保留其左侧键名。
		for _, sep := range []string{":", "="} {
			if i := strings.Index(m, sep); i > 0 && i < 40 {
				return m[:i+1] + " " + Redacted
			}
		}
		return Redacted
	})
}

// SanitizeMap 对 map 的所有值脱敏 (键名保留), 返回新 map。
func (s *Sanitizer) SanitizeMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = s.Sanitize(v)
	}
	return out
}
