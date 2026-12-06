package risk

import "testing"

const sample = `
version: 1
default_class: state_change
external_prefixes:
  cua-driver: destructive
tools:
  nmap: { class: recon, targets: [target] }
  sqlmap: { class: state_change, targets: [url], debatable: "可写文件" }
  webshell_exec: { class: destructive, targets: [] }
  gdb: { class: recon, targets: [] }
`

func mustParse(t *testing.T) *Table {
	t.Helper()
	tab, err := Parse([]byte(sample))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return tab
}

func TestClassOf(t *testing.T) {
	tab := mustParse(t)
	cases := map[string]Class{
		"nmap":                 Recon,
		"NMAP":                 Recon, // 大小写不敏感
		"sqlmap":               StateChange,
		"webshell_exec":        Destructive,
		"cua-driver::click":    Destructive, // 外部前缀命中
		"cua-driver::type":     Destructive,
		"totally_unknown_tool": StateChange, // 走 default_class
		"othermcp::whatever":   StateChange, // 未知外部服务走 default
	}
	for tool, want := range cases {
		if got := tab.ClassOf(tool); got != want {
			t.Errorf("ClassOf(%q)=%q want %q", tool, got, want)
		}
	}
}

func TestTargetParams(t *testing.T) {
	tab := mustParse(t)
	if p, ok := tab.TargetParams("nmap"); !ok || len(p) != 1 || p[0] != "target" {
		t.Errorf("nmap targets = %v ok=%v", p, ok)
	}
	if p, ok := tab.TargetParams("gdb"); !ok || len(p) != 0 {
		t.Errorf("gdb should be known with empty targets, got %v ok=%v", p, ok)
	}
	if _, ok := tab.TargetParams("unknown"); ok {
		t.Errorf("unknown tool should report ok=false")
	}
}

func TestToolsByClass(t *testing.T) {
	tab := mustParse(t)
	recon := tab.ToolsByClass(Recon)
	if len(recon) != 2 { // nmap, gdb
		t.Errorf("recon tools = %v", recon)
	}
	if got := tab.ToolsByClass(Destructive); len(got) != 1 || got[0] != "webshell_exec" {
		t.Errorf("destructive = %v", got)
	}
	if got := tab.ExternalPrefixesByClass(Destructive); len(got) != 1 || got[0] != "cua-driver" {
		t.Errorf("destructive external prefixes = %v", got)
	}
}

func TestDebatables(t *testing.T) {
	tab := mustParse(t)
	d := tab.Debatables()
	if d["sqlmap"] == "" {
		t.Errorf("sqlmap should carry a debatable note, got %v", d)
	}
}

func TestInvalidClassRejected(t *testing.T) {
	_, err := Parse([]byte("tools:\n  x: { class: bogus }\n"))
	if err == nil {
		t.Fatal("expected error for invalid class")
	}
}
