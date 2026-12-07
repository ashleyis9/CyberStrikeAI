package toolspec

import (
	"encoding/json"
	"testing"
)

func TestValidateRejectsShellAndDup(t *testing.T) {
	cases := []struct {
		name string
		m    Manifest
		ok   bool
	}{
		{"ok", Manifest{Tools: []Tool{{Name: "nmap", Cmd: "nmap"}}}, true},
		{"shell cmd", Manifest{Tools: []Tool{{Name: "x", Cmd: "bash"}}}, false},
		{"shell path", Manifest{Tools: []Tool{{Name: "x", Cmd: "/bin/sh"}}}, false},
		{"metachar", Manifest{Tools: []Tool{{Name: "x", Cmd: "nmap; rm -rf /"}}}, false},
		{"empty cmd", Manifest{Tools: []Tool{{Name: "x", Cmd: ""}}}, false},
		{"bad name", Manifest{Tools: []Tool{{Name: "a::b", Cmd: "nmap"}}}, false},
		{"dup name", Manifest{Tools: []Tool{{Name: "n", Cmd: "nmap"}, {Name: "n", Cmd: "nuclei"}}}, false},
		{"enum no values", Manifest{Tools: []Tool{{Name: "n", Cmd: "nmap", Params: []Param{{Name: "p", Type: "enum"}}}}}, false},
		{"bad param type", Manifest{Tools: []Tool{{Name: "n", Cmd: "nmap", Params: []Param{{Name: "p", Type: "float"}}}}}, false},
	}
	for _, c := range cases {
		err := c.m.Validate()
		if (err == nil) != c.ok {
			t.Errorf("%s: ok=%v err=%v", c.name, c.ok, err)
		}
	}
}

func TestBuildArgs(t *testing.T) {
	onoff := false
	tool := Tool{
		Name:      "scan",
		Cmd:       "nmap",
		FixedArgs: []string{"-Pn"},
		Network:   &onoff,
		Params: []Param{
			{Name: "ports", Type: "string", Flag: "-p"},
			{Name: "fast", Type: "bool", Flag: "-F"},
			{Name: "level", Type: "enum", Flag: "-T", Enum: []string{"3", "4"}},
			{Name: "target", Type: "string", Required: true}, // 位置参数
		},
	}
	argv, err := tool.BuildArgs(map[string]any{
		"ports":  "80,443",
		"fast":   true,
		"level":  "4",
		"target": "example.com",
	})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	want := []string{"-Pn", "-p", "80,443", "-F", "-T", "4", "example.com"}
	if len(argv) != len(want) {
		t.Fatalf("argv=%v want=%v", argv, want)
	}
	for i := range want {
		if argv[i] != want[i] {
			t.Fatalf("argv=%v want=%v", argv, want)
		}
	}
	if tool.NetworkEnabled() {
		t.Error("network 应为 false")
	}

	// 缺必填
	if _, err := tool.BuildArgs(map[string]any{"ports": "80"}); err == nil {
		t.Error("缺 target 应报错")
	}
	// enum 越界
	if _, err := tool.BuildArgs(map[string]any{"target": "x", "level": "9"}); err == nil {
		t.Error("enum 越界应报错")
	}
	// false 的 bool 不追加 flag
	argv2, _ := tool.BuildArgs(map[string]any{"target": "x", "fast": false})
	for _, a := range argv2 {
		if a == "-F" {
			t.Error("fast=false 不应出现 -F")
		}
	}
}

func TestInputSchema(t *testing.T) {
	tool := Tool{Name: "t", Cmd: "nmap", Params: []Param{
		{Name: "target", Type: "string", Required: true},
		{Name: "n", Type: "int"},
		{Name: "mode", Type: "enum", Enum: []string{"a", "b"}},
	}}
	var schema map[string]any
	if err := json.Unmarshal(tool.InputSchema(), &schema); err != nil {
		t.Fatalf("schema json: %v", err)
	}
	if schema["type"] != "object" {
		t.Errorf("type=%v", schema["type"])
	}
	req, _ := schema["required"].([]any)
	if len(req) != 1 || req[0] != "target" {
		t.Errorf("required=%v", schema["required"])
	}
}
