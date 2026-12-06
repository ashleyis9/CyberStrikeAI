package reflector

import (
	"context"
	"encoding/json"
	"hash/fnv"
	"strconv"
)

// ToolObserverFunc 的类型与 internal/agent.ToolObserver 完全一致(此处不 import agent, 保持
// reflector 作为纯库; app.go 负责把本函数赋给 agent.ToolObserver)。
type ToolObserverFunc = func(ctx context.Context, conversationID, toolName string, args map[string]interface{}, isError, blocked bool, result string)

// ToolObserver 返回一个可注入 agent.ToolObserver 的观察闭包(阶段六 item1)。
//
// 行为:
//   - 若 autoObserve 关(默认), 立即返回, 不做任何事 —— 保证默认行为不变。
//   - 否则把这次工具调用折成 reflector.Action, 按 conversationID 隔离地 Observe:
//     Success = 工具未出错且未被风控拦截; ProgressKey = 结果文本指纹(不同输出=有新进展,
//     避免把"每次都产出不同结果的正常推进"误判成无进展)。
//   - 裁决为 ChangeStrategy/Halt 时触发 onVerdict 回调(由 app.go 记一条告警日志)。
//
// 本闭包只观察、只打点、只记日志, 不返回任何东西给主循环, 不改变其控制流。
func (m *Manager) ToolObserver() ToolObserverFunc {
	return func(ctx context.Context, conversationID, toolName string, args map[string]interface{}, isError, blocked bool, result string) {
		if !m.autoObserve.Load() {
			return
		}
		id := conversationID
		if id == "" {
			id = "default"
		}
		act := Action{
			Tool:        toolName,
			Args:        stableArgs(args),
			Success:     !isError && !blocked,
			ProgressKey: progressKey(result),
		}
		d := m.Observe(id, act)
		if d.Verdict != Continue {
			if cb := m.verdictCallback(); cb != nil {
				cb(id, d)
			}
		}
	}
}

// stableArgs 把参数折成稳定字符串用于指纹(best-effort; 失败回落空串, 让 reflector 只按工具名判重)。
func stableArgs(args map[string]interface{}) string {
	if len(args) == 0 {
		return ""
	}
	b, err := json.Marshal(args)
	if err != nil {
		return ""
	}
	return string(b)
}

// progressKey 用结果文本的 fnv 指纹当作"进展标记": 结果变化即视为有新进展。
// 空结果返回空串(reflector 把空 ProgressKey 记为无新进展)。
func progressKey(result string) string {
	if result == "" {
		return ""
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(result))
	return strconv.FormatUint(h.Sum64(), 16)
}
