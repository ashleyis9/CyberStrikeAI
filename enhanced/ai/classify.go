package ai

import "strings"

// classify.go 是阶段六 item5 的"自动打任务标签"部分: 从一次请求的自然语言内容里, 用本地关键词
// 启发式判断任务类型(recon/exploit/report/deep_think/...), 取代过去必须由调用方手填 auto:<type>。
//
// 设计原则(延续薄层风格): 纯本地、零网络、零依赖、大小写不敏感、中英双语关键词。命中多类时按
// 预设优先级(exploit > deep_think > report > recon)取其一; 全不命中回落 TaskDefault, 让择优走
// 成本/画像的通用逻辑。它只是"给个更合理的默认任务类型", 永远不会让请求失败。

// taskKeywords 把任务类型映射到一组触发关键词(全部小写)。
var taskKeywords = map[string][]string{
	TaskExploit: {
		"exploit", "payload", "rce", "reverse shell", "getshell", "privilege escalation", "privesc",
		"lateral movement", "persistence", "sqli", "sql injection", "xss", "ssrf", "deserialization",
		"bypass", "cve-", "metasploit", "cobalt strike", "c2", "webshell", "提权", "横向", "利用",
		"打点", "拿下", "getshell", "反弹", "持久化", "免杀", "注入", "漏洞利用", "武器化",
	},
	TaskReport: {
		"report", "write up", "writeup", "summary", "summarize", "document", "documentation",
		"markdown", "draft", "executive summary", "报告", "汇报", "总结", "文档", "输出报告", "撰写",
		"编写报告", "复盘", "交付文档",
	},
	TaskDeepThink: {
		"plan", "strategy", "analyze", "analysis", "reasoning", "root cause", "architecture",
		"design", "trade-off", "multi-step", "step by step", "规划", "方案", "分析", "推理", "复杂",
		"根因", "架构", "权衡", "多步", "思路", "拆解", "设计",
	},
	TaskRecon: {
		"recon", "reconnaissance", "scan", "enumerate", "enumeration", "discover", "fingerprint",
		"subdomain", "port scan", "nmap", "osint", "information gathering", "侦察", "扫描", "枚举",
		"信息收集", "指纹", "子域名", "探测", "踩点", "资产测绘",
	},
}

// classifyPriority 决定多类命中时的取舍顺序(越靠前越优先)。
var classifyPriority = []string{TaskExploit, TaskDeepThink, TaskReport, TaskRecon}

// ClassifyTask 从请求内容判断任务类型标签。空内容或全不命中返回 TaskDefault。
// 返回值可直接作为 SelectBestChannel 的 taskType 使用。
func ClassifyTask(content string) string {
	s := strings.ToLower(strings.TrimSpace(content))
	if s == "" {
		return TaskDefault
	}
	for _, task := range classifyPriority {
		for _, kw := range taskKeywords[task] {
			if strings.Contains(s, kw) {
				return task
			}
		}
	}
	return TaskDefault
}
