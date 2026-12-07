package toolspec

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// BuildArgs 把调用参数(来自 MCP CallTool 的 arguments)按工具规格组装成 argv。
// 返回的 argv **不含** Cmd 本身(只是参数部分), 由调用方拼在 Cmd 后。
// 全程不经 shell: 每个值作为独立 argv 元素, 天然防注入。
func (t Tool) BuildArgs(args map[string]any) ([]string, error) {
	out := append([]string(nil), t.FixedArgs...)
	for i := range t.Params {
		p := &t.Params[i]
		raw, present := args[p.Name]
		if !present {
			if p.Required {
				return nil, fmt.Errorf("缺少必填参数 %q", p.Name)
			}
			if p.Default == "" {
				continue
			}
			raw = p.Default
		}
		val, err := coerce(p, raw)
		if err != nil {
			return nil, err
		}
		// bool 型: true 时只追加 flag(开关语义), false 时不追加。
		if p.Type == "bool" {
			b, _ := strconv.ParseBool(val)
			if b && p.Flag != "" {
				out = append(out, p.Flag)
			} else if b && p.Flag == "" {
				return nil, fmt.Errorf("参数 %q 是无 flag 的 bool, 无法作为位置参数", p.Name)
			}
			continue
		}
		if p.Flag != "" {
			out = append(out, p.Flag, val)
		} else {
			out = append(out, val) // 位置参数
		}
	}
	return out, nil
}

// coerce 校验并把参数值规整为字符串形式。
func coerce(p *Param, raw any) (string, error) {
	switch p.Type {
	case "string", "enum":
		s, ok := toStr(raw)
		if !ok {
			return "", fmt.Errorf("参数 %q 需要字符串", p.Name)
		}
		if p.Type == "enum" && !contains(p.Enum, s) {
			return "", fmt.Errorf("参数 %q 取值 %q 不在允许集合 %v 内", p.Name, s, p.Enum)
		}
		return s, nil
	case "int":
		switch v := raw.(type) {
		case float64:
			return strconv.FormatInt(int64(v), 10), nil
		case json.Number:
			return v.String(), nil
		case int:
			return strconv.Itoa(v), nil
		case string:
			if _, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err != nil {
				return "", fmt.Errorf("参数 %q 需要整数, 得到 %q", p.Name, v)
			}
			return strings.TrimSpace(v), nil
		default:
			return "", fmt.Errorf("参数 %q 需要整数", p.Name)
		}
	case "bool":
		switch v := raw.(type) {
		case bool:
			return strconv.FormatBool(v), nil
		case string:
			b, err := strconv.ParseBool(strings.TrimSpace(v))
			if err != nil {
				return "", fmt.Errorf("参数 %q 需要布尔, 得到 %q", p.Name, v)
			}
			return strconv.FormatBool(b), nil
		default:
			return "", fmt.Errorf("参数 %q 需要布尔", p.Name)
		}
	}
	return "", fmt.Errorf("参数 %q 未知类型 %q", p.Name, p.Type)
}

func toStr(raw any) (string, bool) {
	switch v := raw.(type) {
	case string:
		return v, true
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64), true
	case json.Number:
		return v.String(), true
	case bool:
		return strconv.FormatBool(v), true
	default:
		return "", false
	}
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

// InputSchema 生成 MCP 工具的 JSON Schema(2020-12 子集), 供工具列表披露。
func (t Tool) InputSchema() json.RawMessage {
	props := map[string]any{}
	var required []string
	for i := range t.Params {
		p := &t.Params[i]
		prop := map[string]any{}
		switch p.Type {
		case "int":
			prop["type"] = "integer"
		case "bool":
			prop["type"] = "boolean"
		default:
			prop["type"] = "string"
		}
		if p.Description != "" {
			prop["description"] = p.Description
		}
		if p.Type == "enum" && len(p.Enum) > 0 {
			prop["enum"] = p.Enum
		}
		props[p.Name] = prop
		if p.Required {
			required = append(required, p.Name)
		}
	}
	schema := map[string]any{
		"type":       "object",
		"properties": props,
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	b, _ := json.Marshal(schema)
	return b
}
