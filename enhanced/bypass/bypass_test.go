package bypass

import (
	"strings"
	"testing"
)

func TestBuildMessagesIncludesSystemContextHistoryAndQuestion(t *testing.T) {
	req := &AskRequest{
		BlockKind:    "reasoning",
		BlockLabel:   "推理过程",
		BlockContent: "写侧只在非 all 时检查。",
		Question:     "为什么 admin scope=all 直接跳过?",
		History: []Message{
			{Role: "user", Content: "这个块在讲什么?"},
			{Role: "assistant", Content: "在讲 RBAC 的 scope 判定。"},
			{Role: "system", Content: "应被忽略"},
			{Role: "user", Content: ""},
		},
	}
	msgs := buildMessages(req)
	if len(msgs) != 4 { // system + 2 条有效历史 + 本轮提问
		t.Fatalf("期望 4 条消息, 实际 %d: %+v", len(msgs), msgs)
	}
	if msgs[0]["role"] != "system" {
		t.Fatalf("第一条应为 system, 实际 %v", msgs[0]["role"])
	}
	sys, _ := msgs[0]["content"].(string)
	if !strings.Contains(sys, "推理过程") || !strings.Contains(sys, "写侧只在非 all 时检查") {
		t.Fatalf("system 消息未包含过程块标签/内容: %s", sys)
	}
	if !strings.Contains(sys, "不影响") {
		t.Fatalf("system 消息未声明不影响主流程: %s", sys)
	}
	last := msgs[len(msgs)-1]
	if last["role"] != "user" || last["content"] != req.Question {
		t.Fatalf("最后一条应为用户本轮提问, 实际 %+v", last)
	}
}

func TestBuildMessagesEmptyBlockContent(t *testing.T) {
	msgs := buildMessages(&AskRequest{Question: "在吗?"})
	sys, _ := msgs[0]["content"].(string)
	if !strings.Contains(sys, "该块无文本内容") {
		t.Fatalf("空内容应有占位说明: %s", sys)
	}
	if !strings.Contains(sys, "中间过程块") {
		t.Fatalf("无标签时应回落默认标签: %s", sys)
	}
}

func TestBuildMessagesHistoryCappedToWindow(t *testing.T) {
	req := &AskRequest{Question: "q"}
	for i := 0; i < maxHistoryMessages+10; i++ {
		req.History = append(req.History, Message{Role: "user", Content: "x"})
	}
	msgs := buildMessages(req)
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
