package logsan

import (
	"strings"
	"testing"
)

func mustRedact(t *testing.T, in, mustNotContain string) string {
	t.Helper()
	out := Sanitize(in)
	if mustNotContain != "" && strings.Contains(out, mustNotContain) {
		t.Fatalf("脱敏失败, 仍含 %q: %q", mustNotContain, out)
	}
	return out
}

func TestBuiltinPatterns(t *testing.T) {
	cases := []struct{ in, leak string }{
		{"Authorization: Bearer abcdef1234567890xyz", "abcdef1234567890xyz"},
		{"api_key=sk-abcdefghijklmnop1234", "sk-abcdefghijklmnop1234"},
		{"password: hunter2secret", "hunter2secret"},
		{"my key sk-ant-api03-ABCDEFGHIJKLMNOP", "sk-ant-api03-ABCDEFGHIJKLMNOP"},
		{"aws AKIAIOSFODNN7EXAMPLE here", "AKIAIOSFODNN7EXAMPLE"},
		{"ghp_abcdefghijklmnopqrstuvwxyz0123", "ghp_abcdefghijklmnopqrstuvwxyz0123"},
		{"conn postgres://admin:s3cr3t@db:5432/x", "s3cr3t"},
	}
	for _, c := range cases {
		out := mustRedact(t, c.in, c.leak)
		if !strings.Contains(out, Redacted) {
			t.Fatalf("输入 %q 未产生 %s: %q", c.in, Redacted, out)
		}
	}
}

func TestPrivateKeyBlock(t *testing.T) {
	in := "before\n-----BEGIN RSA PRIVATE KEY-----\nMIIEabc\nxyz==\n-----END RSA PRIVATE KEY-----\nafter"
	out := Sanitize(in)
	if strings.Contains(out, "MIIEabc") {
		t.Fatalf("私钥块未脱敏: %q", out)
	}
	if !strings.Contains(out, "before") || !strings.Contains(out, "after") {
		t.Fatalf("私钥块脱敏误伤周边文本: %q", out)
	}
}

func TestKeepsKeyName(t *testing.T) {
	out := Sanitize("api_key=verysecretvalue123")
	if !strings.Contains(strings.ToLower(out), "api_key") {
		t.Fatalf("应保留键名 api_key: %q", out)
	}
	if strings.Contains(out, "verysecretvalue123") {
		t.Fatalf("值未脱敏: %q", out)
	}
}

func TestLiteralRedaction(t *testing.T) {
	s := New()
	s.AddLiteral("MY-RELAY-KEY-0xDEADBEEF")
	s.AddLiteral("abc") // 过短, 应忽略
	out := s.Sanitize("base_url=https://relay.local key=MY-RELAY-KEY-0xDEADBEEF tail abc")
	if strings.Contains(out, "MY-RELAY-KEY-0xDEADBEEF") {
		t.Fatalf("登记字面量未脱敏: %q", out)
	}
	if !strings.Contains(out, "abc") {
		t.Fatalf("过短字面量不应被登记 (误伤 abc): %q", out)
	}
}

func TestCustomPattern(t *testing.T) {
	s := New()
	if err := s.AddPattern(`TOP_SECRET_[0-9]+`); err != nil {
		t.Fatal(err)
	}
	if out := s.Sanitize("x TOP_SECRET_42 y"); strings.Contains(out, "TOP_SECRET_42") {
		t.Fatalf("自定义正则未生效: %q", out)
	}
	if err := s.AddPattern(`[`); err == nil {
		t.Fatal("非法正则应返回错误")
	}
}

func TestNoFalsePositiveOnPlainText(t *testing.T) {
	in := "Scanned 10.0.0.1, found open port 443 running nginx 1.24."
	if out := Sanitize(in); out != in {
		t.Fatalf("正常文本被误脱敏: %q -> %q", in, out)
	}
}

func TestSanitizeMap(t *testing.T) {
	s := New()
	out := s.SanitizeMap(map[string]string{"log": "token=abcdef123456", "note": "ok"})
	if strings.Contains(out["log"], "abcdef123456") {
		t.Fatalf("map 值未脱敏: %v", out)
	}
	if out["note"] != "ok" {
		t.Fatalf("普通值被改: %v", out)
	}
}
