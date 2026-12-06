package policy

import (
	"testing"

	"cyberstrike-ai/enhanced/risk"
)

const riskYAML = `
version: 1
default_class: state_change
tools:
  nmap: { class: recon, targets: [target] }
  sqlmap: { class: state_change, targets: [url] }
  gdb: { class: recon, targets: [] }
  shodan_search: { class: recon, targets: [] }
`

func table(t *testing.T) *risk.Table {
	t.Helper()
	tab, err := risk.Parse([]byte(riskYAML))
	if err != nil {
		t.Fatalf("parse risk: %v", err)
	}
	return tab
}

func TestScopeContains(t *testing.T) {
	s, warn := ParseScope([]string{"10.0.1.0/24", "192.168.56.10", "*.lab.local", "example.com", "https://site.test/path"})
	if len(warn) != 0 {
		t.Fatalf("unexpected warnings: %v", warn)
	}
	in := []string{
		"10.0.1.5", "10.0.1.0/26", "192.168.56.10",
		"host.lab.local", "lab.local", "example.com", "a.example.com",
		"site.test", "http://site.test/x",
	}
	for _, target := range in {
		if !s.Contains(target) {
			t.Errorf("Contains(%q) = false, want true", target)
		}
	}
	out := []string{"10.0.2.5", "192.168.56.11", "evil.com", "lab.local.evil.com", "10.0.0.0/8"}
	for _, target := range out {
		if s.Contains(target) {
			t.Errorf("Contains(%q) = true, want false", target)
		}
	}
}

func TestScopeWarnsOnJunk(t *testing.T) {
	_, warn := ParseScope([]string{"not a target!!", "10.0.0.0/24"})
	if len(warn) != 1 {
		t.Errorf("expected 1 warning, got %v", warn)
	}
}

func TestExtractTargetsNamedParam(t *testing.T) {
	tab := table(t)
	got := extractTargets(tab, "nmap", map[string]interface{}{"target": "scanme.nmap.org", "ports": "80"})
	if len(got) != 1 || got[0] != "scanme.nmap.org" {
		t.Errorf("nmap targets = %v", got)
	}
	// url 参数取 host
	got = extractTargets(tab, "sqlmap", map[string]interface{}{"url": "https://victim.test/p?x=1"})
	if len(got) != 1 || got[0] != "victim.test" {
		t.Errorf("sqlmap targets = %v", got)
	}
}

func TestExtractTargetsLocalToolEmpty(t *testing.T) {
	tab := table(t)
	// gdb 声明无网络目标, 即使参数里有个 host 模样串也不抽取
	got := extractTargets(tab, "gdb", map[string]interface{}{"binary": "/tmp/a.out", "commands": "connect 1.2.3.4"})
	if len(got) != 0 {
		t.Errorf("gdb should yield no targets, got %v", got)
	}
}

func TestExtractTargetsUnknownGeneric(t *testing.T) {
	tab := table(t)
	// 未知工具走通用兜底: 扫描所有字符串参数
	got := extractTargets(tab, "mystery_tool", map[string]interface{}{
		"a": "10.0.0.9", "b": "evil.example.com", "c": "--flag", "d": "just words here",
	})
	set := map[string]bool{}
	for _, g := range got {
		set[g] = true
	}
	if !set["10.0.0.9"] || !set["evil.example.com"] {
		t.Errorf("generic extraction missed targets: %v", got)
	}
	if set["--flag"] || set["just"] {
		t.Errorf("generic extraction picked up noise: %v", got)
	}
}

func TestMultiTargetCommaSeparated(t *testing.T) {
	tab := table(t)
	got := extractTargets(tab, "nmap", map[string]interface{}{"target": "10.0.1.1, 10.0.1.2 10.0.1.3"})
	if len(got) != 3 {
		t.Errorf("expected 3 targets, got %v", got)
	}
}
