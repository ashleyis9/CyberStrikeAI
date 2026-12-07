package tunnel

import (
	"bufio"
	"bytes"
	"strings"
	"testing"
)

func TestIsNodeToClientAllowed(t *testing.T) {
	cases := []struct {
		name string
		line string
		ok   bool
	}{
		{"response", `{"jsonrpc":"2.0","id":1,"result":{}}`, true},
		{"notification", `{"jsonrpc":"2.0","method":"notifications/progress","params":{}}`, true},
		{"request blocked", `{"jsonrpc":"2.0","id":2,"method":"sampling/createMessage","params":{}}`, false},
		{"elicit blocked", `{"jsonrpc":"2.0","id":"x","method":"elicitation/create"}`, false},
		{"roots blocked", `{"jsonrpc":"2.0","id":3,"method":"roots/list"}`, false},
		{"malformed blocked", `{not json`, false},
		{"id null is notification", `{"jsonrpc":"2.0","id":null,"method":"notifications/x"}`, true},
	}
	for _, c := range cases {
		got := isNodeToClientAllowed([]byte(c.line + "\n"))
		if got != c.ok {
			t.Errorf("%s: got=%v want=%v", c.name, got, c.ok)
		}
	}
}

// TestGuardNodeToClient 验证整条过滤管: 请求帧被丢, 响应/通知放行。
func TestGuardNodeToClient(t *testing.T) {
	src := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"result":{"ok":true}}`,       // 放行
		`{"jsonrpc":"2.0","id":2,"method":"sampling/create"}`, // 丢弃(节点反向请求)
		`{"jsonrpc":"2.0","method":"notifications/message"}`,  // 放行
	}, "\n") + "\n"
	var dst bytes.Buffer
	guardNodeToClient(&dst, strings.NewReader(src), 1<<20)
	out := dst.String()
	if !strings.Contains(out, `"result"`) {
		t.Error("响应应被放行")
	}
	if strings.Contains(out, "sampling/create") {
		t.Error("节点反向请求应被丢弃")
	}
	if !strings.Contains(out, "notifications/message") {
		t.Error("通知应被放行")
	}
}

// TestFrameMax 超长帧被判恶意。
func TestReadFrameLineTooLong(t *testing.T) {
	big := strings.Repeat("a", 100) + "\n"
	br := bufio.NewReader(strings.NewReader(big))
	if _, err := readFrameLine(br, 10); err == nil {
		t.Error("超长帧应报错")
	}
}
