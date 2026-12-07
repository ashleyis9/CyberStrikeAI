package egress

import "strings"

// BanSignal 描述一次工具执行是否呈现"被封/被限"特征, 供上层决定是否换 IP 重试。
type BanSignal struct {
	Banned bool
	Reason string
}

// 常见封禁/限流特征 (输出里出现即疑似被封)。
var banSubstrings = []string{
	"403 forbidden", "403 (forbidden)", "status 403", "http/1.1 403", "http/2 403",
	"429 too many", "too many requests", "rate limit", "rate-limit", "rate limited",
	"access denied", "forbidden", "blocked", "banned", "ip has been blocked",
	"connection reset", "connection reset by peer", "reset by peer",
	"captcha", "cloudflare", "ddos protection", "请求过于频繁", "访问被拒绝", "已被封",
}

// DetectBan 基于退出码/超时/输出文本启发式判断是否疑似被封。
//   - timedOut: 墙钟超时 (超时骤增常见于被静默丢包)。
//   - exitCode: 非零退出。
//   - stdout/stderr: 工具输出。
//
// 保守起见: 只有"超时"或"输出含封禁特征"才判被封; 单纯非零退出不判 (很多工具没发现也非零)。
func DetectBan(timedOut bool, exitCode int, stdout, stderr string) BanSignal {
	if timedOut {
		return BanSignal{Banned: true, Reason: "超时 (可能被静默丢包/限流)"}
	}
	hay := strings.ToLower(stdout + "\n" + stderr)
	for _, sig := range banSubstrings {
		if strings.Contains(hay, sig) {
			return BanSignal{Banned: true, Reason: "输出含封禁特征: " + sig}
		}
	}
	return BanSignal{Banned: false}
}
