package bypass

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildMessagesIncludesSystemContextHistoryAndQuestion(t *testing.T) {
	req := &AskRequest{
		BlockKind:    "reasoning",
		BlockLabel:   "推理过程",
		BlockContent: "写侧只在非 all 时检查。",
		Question:     "为什么 admin scope=all 直接跳过?",
	}
	prior := []Turn{
		{Role: "user", Content: "这个块在讲什么?"},
		{Role: "assistant", Content: "在讲 RBAC 的 scope 判定。"},
		{Role: "system", Content: "应被忽略"},
		{Role: "user", Content: ""},
	}
	msgs := buildMessages(req, prior)
	if len(msgs) != 4 { // system + 2 条有效历史 + 本轮提问
		t.Fatalf("期望 4 条消息, 实际 %d: %+v", len(msgs), msgs)
	}
	if msgs[0]["role"] != "system" {
		t.Fatalf("第一条应为 system, 实际 %v", msgs[0]["role"])
	}
	sys, _ := msgs[0]["content"].(string)
	if !strings.Contains(sys, "推理过程") || !strings.Contains(sys, "写侧只在非 all 时检查") {
		t.Fatalf("system 消息未包含标签/内容: %s", sys)
	}
	if !strings.Contains(sys, "不影响") {
		t.Fatalf("system 消息未声明不影响主流程: %s", sys)
	}
	last := msgs[len(msgs)-1]
	if last["role"] != "user" || last["content"] != req.Question {
		t.Fatalf("最后一条应为用户本轮提问, 实际 %+v", last)
	}
}

func TestBuildMessagesEmptyContent(t *testing.T) {
	msgs := buildMessages(&AskRequest{Question: "在吗?"}, nil)
	sys, _ := msgs[0]["content"].(string)
	if !strings.Contains(sys, "无文本内容") {
		t.Fatalf("空内容应有占位说明: %s", sys)
	}
	if !strings.Contains(sys, "中间过程块") {
		t.Fatalf("无标签时应回落默认标签: %s", sys)
	}
}

func TestBuildMessagesHistoryCappedToWindow(t *testing.T) {
	var prior []Turn
	for i := 0; i < maxHistoryMessages+10; i++ {
		prior = append(prior, Turn{Role: "user", Content: "x"})
	}
	msgs := buildMessages(&AskRequest{Question: "q"}, prior)
	// system(1) + 裁剪后的历史(maxHistoryMessages) + 本轮提问(1)
	if len(msgs) != maxHistoryMessages+2 {
		t.Fatalf("历史未按窗口裁剪, 实际 %d 条", len(msgs))
	}
}

func TestClipTruncatesByRune(t *testing.T) {
	s := strings.Repeat("中", 100)
	out := clip(s, 10)
	if !strings.HasPrefix(out, strings.Repeat("中", 10)) {
		t.Fatalf("截断前缀不对: %q", out)
	}
	if !strings.Contains(out, "已截断") {
		t.Fatalf("超长截断应带省略标注: %q", out)
	}
	if clip("短", 10) != "短" {
		t.Fatalf("未超长不应改动")
	}
}

func TestStorePersistAcrossReopenAndClear(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bypass_sessions.json")
	s, err := NewStore(path)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	turns := []Turn{{Role: "user", Content: "q1"}, {Role: "assistant", Content: "a1"}}
	if err := s.Save("conv1", "scopeA", "推理过程", turns); err != nil {
		t.Fatalf("Save: %v", err)
	}
	// 另一 scope / 另一会话互不影响。
	_ = s.Save("conv1", "conversation", "任务总控", []Turn{{Role: "user", Content: "qX"}})
	_ = s.Save("conv2", "scopeA", "推理过程", []Turn{{Role: "user", Content: "qY"}})

	// 重开(新 Store 读同一文件)应拿回 scopeA 的两轮。
	s2, err := NewStore(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	got := s2.Get("conv1", "scopeA")
	if len(got) != 2 || got[0].Content != "q1" || got[1].Content != "a1" {
		t.Fatalf("重开后未取回持久化轮次: %+v", got)
	}
	if len(s2.ListScopes("conv1")) != 2 {
		t.Fatalf("conv1 应有 2 个 scope")
	}

	// 清单个 scope。
	n, err := s2.Clear("conv1", "scopeA")
	if err != nil || n != 1 {
		t.Fatalf("Clear 单 scope 期望 1, 实际 n=%d err=%v", n, err)
	}
	if s2.Get("conv1", "scopeA") != nil {
		t.Fatalf("清后 scopeA 应为空")
	}
	if s2.Get("conv1", "conversation") == nil {
		t.Fatalf("清 scopeA 不应影响同会话其它 scope")
	}
	// 清整个会话。
	n, _ = s2.Clear("conv2", "")
	if n != 1 {
		t.Fatalf("清整会话期望 1, 实际 %d", n)
	}
	if len(s2.ListScopes("conv2")) != 0 {
		t.Fatalf("conv2 应已清空")
	}
}

func TestStoreCapsTurnsPerScope(t *testing.T) {
	s, _ := NewStore("")
	var turns []Turn
	for i := 0; i < maxStoredTurnsPerScope+20; i++ {
		turns = append(turns, Turn{Role: "user", Content: "x"})
	}
	_ = s.Save("c", "s", "l", turns)
	if got := s.Get("c", "s"); len(got) != maxStoredTurnsPerScope {
		t.Fatalf("每 scope 轮数应裁到上限 %d, 实际 %d", maxStoredTurnsPerScope, len(got))
	}
}

func TestStoreEmptyConversationNotPersisted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.json")
	s, _ := NewStore(path)
	if err := s.Save("", "scope", "l", []Turn{{Role: "user", Content: "q"}}); err != nil {
		t.Fatalf("Save 空会话应静默跳过: %v", err)
	}
	if s.Get("", "scope") != nil {
		t.Fatalf("空会话不应落库")
	}
}
