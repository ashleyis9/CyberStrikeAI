package subscription

import (
	"context"
	"strings"
	"sync"
	"time"
)

// 登录阶段展示(可选增强):平台只负责「接收并暂存阶段 + 供前端轮询」,登录/读邮件/浏览器
// 自动化那段逻辑一律由用户自己的 login-module 实现,平台不碰、不校验阶段取值(未知阶段原样透传)。
//
// flow_id 的约定:由前端在发起登录时生成并一并发给 /login;平台把它放进 ctx(WithFlowID),
// 登录入口(适配器)用 FlowID(ctx) 取出,再把阶段关联到这个 flow_id 上报——既可由 Go 适配器
// 直接调 ReportProgress,也可由 node login-module 走 HTTP POST /enhanced/subscription/login/progress。
// 前端并发轮询 GET .../login/progress?flow_id=... 拿最新阶段显示。推送与轮询靠同一个 flow_id 对齐。

type flowIDKey struct{}

// WithFlowID 把本次登录的 flow_id 放进 ctx,供登录入口读取。
func WithFlowID(ctx context.Context, flowID string) context.Context {
	return context.WithValue(ctx, flowIDKey{}, strings.TrimSpace(flowID))
}

// FlowID 从 ctx 取出本次登录的 flow_id(没有则空串)。
func FlowID(ctx context.Context) string {
	id, _ := ctx.Value(flowIDKey{}).(string)
	return id
}

// Stage 是一次登录的最新阶段。Stage 取值不做白名单校验;Detail 是可选的自定义文案。
type Stage struct {
	Stage  string    `json:"stage"`
	Detail string    `json:"detail,omitempty"`
	At     time.Time `json:"at"`
}

const (
	progressTTL = 30 * time.Minute // 过期阶段自动清理,避免无限增长
	progressMax = 256              // flow 数上限,超了丢最旧的
)

var (
	progressMu    sync.Mutex
	progressStore = map[string]Stage{}
)

// ReportProgress 暂存某次登录(flow_id)的最新阶段。空 flow_id 忽略。
func ReportProgress(flowID, stage, detail string) {
	flowID = strings.TrimSpace(flowID)
	if flowID == "" {
		return
	}
	progressMu.Lock()
	defer progressMu.Unlock()
	pruneLocked()
	progressStore[flowID] = Stage{Stage: strings.TrimSpace(stage), Detail: strings.TrimSpace(detail), At: time.Now()}
}

// Progress 取某次登录的最新阶段。
func Progress(flowID string) (Stage, bool) {
	flowID = strings.TrimSpace(flowID)
	if flowID == "" {
		return Stage{}, false
	}
	progressMu.Lock()
	defer progressMu.Unlock()
	s, ok := progressStore[flowID]
	return s, ok
}

// pruneLocked 清过期项,再按上限丢最旧的。调用方须持锁。
func pruneLocked() {
	now := time.Now()
	for k, v := range progressStore {
		if now.Sub(v.At) > progressTTL {
			delete(progressStore, k)
		}
	}
	for len(progressStore) > progressMax {
		var oldestK string
		var oldestT time.Time
		first := true
		for k, v := range progressStore {
			if first || v.At.Before(oldestT) {
				oldestK, oldestT, first = k, v.At, false
			}
		}
		delete(progressStore, oldestK)
	}
}
