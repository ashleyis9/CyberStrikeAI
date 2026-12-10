package ai

import (
	"sync"
	"time"

	"cyberstrike-ai/internal/config"
)

// usage.go 是阶段六 item5 的"真实用量计费"部分: 一个线程安全的用量账本, 累计每个渠道的实测
// token 消耗, 据此算出"实测每次调用成本", 在择优时动态覆盖手填的 cost_weight。
//
// 数据来源: 调用方(编排侧 / app 装配的钩子 / HTTP /enhanced/ai/usage)在每次 LLM 响应后上报
// 该渠道本次的 prompt/completion token 数。账本不发任何网络请求, 不读账单 API —— "计费"指的是
// 用【真实用量】× 【配置单价】算出的本地成本, 比手填的相对权重更贴近实际花销。

// channelUsage 是单个渠道的累计用量。
type channelUsage struct {
	Calls            int64   `json:"calls"`
	PromptTokens     int64   `json:"promptTokens"`
	CompletionTokens int64   `json:"completionTokens"`
	Cost             float64 `json:"cost"` // 累计成本(按上报时各渠道单价即时折算)
}

// UsageLedger 线程安全地累计各渠道用量并计算动态成本权重。
type UsageLedger struct {
	mu sync.RWMutex
	by map[string]*channelUsage
}

// NewUsageLedger 创建空账本。
func NewUsageLedger() *UsageLedger {
	return &UsageLedger{by: make(map[string]*channelUsage)}
}

// Record 上报一次调用的真实用量。channelID 会按 config.NormalizeAIChannelID 规整。
// in/out 为负时按 0 处理。inPrice/outPrice 是本次折算用的每 1K token 单价(由调用方按渠道画像传入;
// 为 0 则该部分不计入成本, 但 token 仍累计)。
func (l *UsageLedger) Record(channelID string, in, out int, inPrice, outPrice float64) {
	if l == nil {
		return
	}
	id := config.NormalizeAIChannelID(channelID)
	if id == "" {
		return
	}
	if in < 0 {
		in = 0
	}
	if out < 0 {
		out = 0
	}
	cost := float64(in)/1000.0*inPrice + float64(out)/1000.0*outPrice
	l.mu.Lock()
	defer l.mu.Unlock()
	u := l.by[id]
	if u == nil {
		u = &channelUsage{}
		l.by[id] = u
	}
	u.Calls++
	u.PromptTokens += int64(in)
	u.CompletionTokens += int64(out)
	u.Cost += cost
}

// AvgCostPerCall 返回某渠道"实测平均每次调用成本"。ok=false 表示该渠道暂无用量或累计成本为 0
// (此时择优回落手填 cost_weight)。
func (l *UsageLedger) AvgCostPerCall(channelID string) (float64, bool) {
	if l == nil {
		return 0, false
	}
	id := config.NormalizeAIChannelID(channelID)
	l.mu.RLock()
	defer l.mu.RUnlock()
	u := l.by[id]
	if u == nil || u.Calls == 0 || u.Cost <= 0 {
		return 0, false
	}
	return u.Cost / float64(u.Calls), true
}

// Snapshot 返回各渠道累计用量的只读快照(供状态接口)。
func (l *UsageLedger) Snapshot() map[string]channelUsage {
	out := map[string]channelUsage{}
	if l == nil {
		return out
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	for id, u := range l.by {
		out[id] = *u
	}
	return out
}

// Reset 清空账本(全部或指定渠道)。channelID 为空=全清。
func (l *UsageLedger) Reset(channelID string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if id := config.NormalizeAIChannelID(channelID); id != "" {
		delete(l.by, id)
		return
	}
	l.by = make(map[string]*channelUsage)
}

// UsageEvent 是单次 AI 调用的用量事件, 供持久化钩子(UsageSink)落库。
type UsageEvent struct {
	Time             time.Time
	ChannelID        string
	Model            string
	ConversationID   string
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int
	Cost             float64
}

// UsageSink 在每次 Record 后被调用以持久化用量; 由 app 装配, enhanced/ai 不依赖数据库层。
type UsageSink func(UsageEvent)

// UsageLister 读取已落库的用量记录(channelID 为空=全部), 由 app 装配。返回值需可 JSON 序列化。
type UsageLister func(channelID string, limit int) (interface{}, error)
