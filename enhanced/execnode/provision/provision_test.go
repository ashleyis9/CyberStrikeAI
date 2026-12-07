package provision

import (
	"context"
	"strings"
	"testing"

	"cyberstrike-ai/enhanced/execnode/toolspec"
)

func TestParseSource(t *testing.T) {
	cases := []struct {
		raw    string
		scheme string
		ok     bool
	}{
		{"apt:nmap", "apt", true},
		{"go:github.com/x/y@v1.2.3", "go", true},
		{"docker", "docker", true},
		{"url:https://h/x", "url", true},
		{"pip:foo", "", false},
		{"", "", false},
		{"nmap", "", false},
	}
	for _, c := range cases {
		s, err := parseSource(c.raw)
		if (err == nil) != c.ok {
			t.Errorf("%q ok=%v err=%v", c.raw, c.ok, err)
			continue
		}
		if c.ok && s.scheme != c.scheme {
			t.Errorf("%q scheme=%q want %q", c.raw, s.scheme, c.scheme)
		}
	}
}

func TestParseSHA256(t *testing.T) {
	good := "sha256:" + strings.Repeat("a", 64)
	if _, err := parseSHA256(good); err != nil {
		t.Errorf("合法 sha256 应通过: %v", err)
	}
	for _, bad := range []string{"", "md5:abc", "sha256:xyz", "sha256:" + strings.Repeat("a", 63), "sha256:" + strings.Repeat("z", 64)} {
		if _, err := parseSHA256(bad); err == nil {
			t.Errorf("%q 应拒绝", bad)
		}
	}
}

func TestHostAllowed(t *testing.T) {
	allow := []string{"github.com", "dl.example.com"}
	if !hostAllowed("github.com", allow) {
		t.Error("github.com 应允许")
	}
	if hostAllowed("evil.com", allow) {
		t.Error("evil.com 不应允许")
	}
	if hostAllowed("github.com", nil) {
		t.Error("空白名单应全拒(fail-closed)")
	}
}

// missingCmd 一个几乎肯定不存在的命令, 让 Ensure 走到安装分支的守卫。
const missingCmd = "cs2k-nonexistent-tool-xyz-987"

func TestEnsureGuards(t *testing.T) {
	ctx := context.Background()

	// 关闭时: 缺工具只报错, 不安装。
	pOff := New(Config{Enabled: false}, nil)
	if _, err := pOff.Ensure(ctx, toolspec.Tool{Name: "x", Cmd: missingCmd, Source: "apt:x"}); err == nil || !strings.Contains(err.Error(), "enabled=false") {
		t.Errorf("关闭时应报 enabled=false: %v", err)
	}

	pOn := New(Config{Enabled: true, TrustedURLHosts: []string{"dl.example.com"}}, nil)

	// docker 源: 主机不装。
	if _, err := pOn.Ensure(ctx, toolspec.Tool{Name: "x", Cmd: missingCmd, Source: "docker"}); err == nil || !strings.Contains(err.Error(), "容器镜像") {
		t.Errorf("docker 源应提示容器镜像: %v", err)
	}
	// go 源未锁版本: 拒绝(不触网)。
	if _, err := pOn.Ensure(ctx, toolspec.Tool{Name: "x", Cmd: missingCmd, Source: "go:github.com/a/b"}); err == nil || !strings.Contains(err.Error(), "锁版本") {
		t.Errorf("go 未锁版本应拒绝: %v", err)
	}
	if _, err := pOn.Ensure(ctx, toolspec.Tool{Name: "x", Cmd: missingCmd, Source: "go:github.com/a/b@latest"}); err == nil {
		t.Error("go @latest 应拒绝")
	}
	// url 源无 checksum: 拒绝(不触网)。
	if _, err := pOn.Ensure(ctx, toolspec.Tool{Name: "x", Cmd: missingCmd, Source: "url:https://dl.example.com/x"}); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Errorf("url 无 checksum 应拒绝: %v", err)
	}
	// url 源主机不可信: 拒绝(不触网)。
	badHost := toolspec.Tool{Name: "x", Cmd: missingCmd, Source: "url:https://evil.com/x", Checksum: "sha256:" + strings.Repeat("a", 64)}
	if _, err := pOn.Ensure(ctx, badHost); err == nil || !strings.Contains(err.Error(), "可信主机") {
		t.Errorf("url 不可信主机应拒绝: %v", err)
	}
	// url 源非 https: 拒绝。
	httpTool := toolspec.Tool{Name: "x", Cmd: missingCmd, Source: "url:http://dl.example.com/x", Checksum: "sha256:" + strings.Repeat("a", 64)}
	if _, err := pOn.Ensure(ctx, httpTool); err == nil || !strings.Contains(err.Error(), "https") {
		t.Errorf("url 非 https 应拒绝: %v", err)
	}
}

func TestPreflightDisabled(t *testing.T) {
	p := New(Config{Enabled: false}, nil)
	m := &toolspec.Manifest{Tools: []toolspec.Tool{{Name: "x", Cmd: missingCmd, Source: "apt:x"}}}
	rep := p.Preflight(context.Background(), m)
	if len(rep) != 1 || !strings.Contains(rep[0], "未启用自动安装") {
		t.Errorf("preflight report=%v", rep)
	}
}
