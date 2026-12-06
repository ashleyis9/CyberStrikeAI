// Package risk 给上游工具打风险标签 (recon / state_change / destructive)。
//
// 上游 ToolConfig 没有 category/risk 字段 (config.go:1523), 工具的"危险性"只
// 散落在描述正文里, 无法驱动档位。本包用一张独立的 YAML 映射表 (enhanced/config/
// tool_risk.yaml) 维护标签, 不改上游任何工具定义, 守住"主干只读"。
//
// 标签供三处消费:
//   - 档位开关: 取 recon 类工具名生成"标准档免审批白名单"、取 destructive 类
//     工具名生成"激进档 toolguard 硬拦规则"。
//   - scope 开关: 取每个工具的 targets 参数名, 决定从哪抽取目标做 CIDR/域名判定。
package risk

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Class 是工具的风险类别。
type Class string

const (
	// Recon 侦察/扫描/信息收集/只读分析。标准档自动放行。
	Recon Class = "recon"
	// StateChange 主动利用/提权/横向/持久化/凭据攻击/写盘。标准档走人审。
	StateChange Class = "state_change"
	// Destructive 删改/销毁/对目标 RCE/C2 下发。激进档(无人审)硬拦。
	Destructive Class = "destructive"
)

// Valid 判断是否为已知类别。
func (c Class) Valid() bool {
	switch c {
	case Recon, StateChange, Destructive:
		return true
	default:
		return false
	}
}

// entry 是表中单个工具的条目。
type entry struct {
	Class     Class    `yaml:"class"`
	Targets   []string `yaml:"targets"`
	Debatable string   `yaml:"debatable"`
}

// file 对应 tool_risk.yaml 的整体结构。
type file struct {
	Version          int              `yaml:"version"`
	DefaultClass     Class            `yaml:"default_class"`
	ExternalPrefixes map[string]Class `yaml:"external_prefixes"`
	Tools            map[string]entry `yaml:"tools"`

	// GUIPrefixes 是"图形/桌面操作"类外部 MCP 的服务名前缀 (如 cua-driver、
	// agent-workspace-linux)。这类工具的动作目标是窗口/应用/像素坐标, 而非 IP/域名,
	// 所以 scope 取目标要走专门分支 (见 policy/scope.go extractGUITargets), 不能套用
	// 命令行那套"扫参数里的 IP/域名"的兜底 —— 否则窗口标题里偶然出现的 "example.com"
	// 会被误当成网络目标拦掉。留空则退化为普通外部 MCP (走通用兜底)。
	GUIPrefixes []string `yaml:"gui_prefixes"`

	// GUIURLParams 是 GUI 工具里"真的承载网络目标"的参数名 (浏览器导航的 url/href 等)。
	// scope 对 GUI 工具只从这些参数抽 host 做域名判定; 其余窗口/坐标动作抽不到语义目标,
	// 交给环境隔离(专用 VM) + 档位 HITL 兜底 (定稿方案 §9 的分层覆盖)。留空用内置默认。
	GUIURLParams []string `yaml:"gui_url_params"`
}

// Table 是编译好的、可并发只读查询的风险表快照。
type Table struct {
	defaultClass     Class
	externalPrefixes map[string]Class
	tools            map[string]entry // key 一律小写
	guiPrefixes      map[string]struct{}
	guiURLParams     []string
}

// defaultGUIURLParams 是 GUI 工具承载网络目标的常见参数名 (未在表里配置时使用)。
// 覆盖 Cua Driver / agent-workspace-linux 的浏览器导航动作参数。
var defaultGUIURLParams = []string{"url", "href", "address", "link", "location", "uri"}

// ExternalSeparator 是外部 MCP 工具名的"服务名::工具名"分隔符 (external_manager.go)。
const ExternalSeparator = "::"

// Load 从 path 读取并校验风险表。
func Load(path string) (*Table, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取风险表 %s 失败: %w", path, err)
	}
	return Parse(data)
}

// Parse 从 YAML 字节解析风险表 (便于测试)。
func Parse(data []byte) (*Table, error) {
	var f file
	if err := yaml.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("解析风险表失败: %w", err)
	}
	if f.DefaultClass == "" {
		f.DefaultClass = StateChange
	}
	if !f.DefaultClass.Valid() {
		return nil, fmt.Errorf("default_class 非法: %q", f.DefaultClass)
	}
	t := &Table{
		defaultClass:     f.DefaultClass,
		externalPrefixes: make(map[string]Class, len(f.ExternalPrefixes)),
		tools:            make(map[string]entry, len(f.Tools)),
		guiPrefixes:      make(map[string]struct{}, len(f.GUIPrefixes)),
	}
	for prefix, cls := range f.ExternalPrefixes {
		if !cls.Valid() {
			return nil, fmt.Errorf("external_prefixes[%s] 类别非法: %q", prefix, cls)
		}
		t.externalPrefixes[strings.ToLower(strings.TrimSpace(prefix))] = cls
	}
	for _, p := range f.GUIPrefixes {
		if p = strings.ToLower(strings.TrimSpace(p)); p != "" {
			t.guiPrefixes[p] = struct{}{}
		}
	}
	// GUI URL 参数名: 配置为准, 缺省用内置默认; 统一小写去空白。
	src := f.GUIURLParams
	if len(src) == 0 {
		src = defaultGUIURLParams
	}
	seen := map[string]struct{}{}
	for _, p := range src {
		if p = strings.ToLower(strings.TrimSpace(p)); p != "" {
			if _, ok := seen[p]; !ok {
				seen[p] = struct{}{}
				t.guiURLParams = append(t.guiURLParams, p)
			}
		}
	}
	for name, e := range f.Tools {
		if !e.Class.Valid() {
			return nil, fmt.Errorf("工具 %q 的 class 非法: %q", name, e.Class)
		}
		t.tools[strings.ToLower(strings.TrimSpace(name))] = e
	}
	return t, nil
}

// normalize 把工具名规整为小写并去空白。
func normalize(toolName string) string {
	return strings.ToLower(strings.TrimSpace(toolName))
}

// serviceOf 若是外部 MCP 工具 (含 "::"), 返回其服务名, 否则返回空。
func serviceOf(toolName string) string {
	if i := strings.Index(toolName, ExternalSeparator); i >= 0 {
		return toolName[:i]
	}
	return ""
}

// ClassOf 返回工具的风险类别。查找顺序:
//  1. 表内按工具名精确命中;
//  2. 外部 MCP 工具按服务名前缀命中 external_prefixes;
//  3. 都没有 → default_class。
func (t *Table) ClassOf(toolName string) Class {
	name := normalize(toolName)
	if e, ok := t.tools[name]; ok {
		return e.Class
	}
	if svc := serviceOf(name); svc != "" {
		if cls, ok := t.externalPrefixes[svc]; ok {
			return cls
		}
	}
	return t.defaultClass
}

// Known 判断工具是否在表中显式列出 (用于区分"已归类"与"走默认")。
func (t *Table) Known(toolName string) bool {
	_, ok := t.tools[normalize(toolName)]
	return ok
}

// TargetParams 返回该工具 scope 取目标应查看的参数名。
//   - ok=true, 列表非空 : 只看这些参数
//   - ok=true, 列表为空 : 该工具无网络目标, scope 不应拦
//   - ok=false          : 工具未列出, 调用方走通用兜底(扫描全部字符串参数)
func (t *Table) TargetParams(toolName string) (params []string, ok bool) {
	e, found := t.tools[normalize(toolName)]
	if !found {
		return nil, false
	}
	return e.Targets, true
}

// ToolsByClass 返回归为某类别的所有工具名, 已排序。供档位开关生成白名单/规则。
func (t *Table) ToolsByClass(cls Class) []string {
	out := make([]string, 0)
	for name, e := range t.tools {
		if e.Class == cls {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// ExternalPrefixesByClass 返回归为某类别的外部 MCP 服务名前缀, 已排序。
// 供档位开关按前缀整族生成拦截规则 (如激进档拦 cua-driver::*)。
func (t *Table) ExternalPrefixesByClass(cls Class) []string {
	out := make([]string, 0)
	for prefix, c := range t.externalPrefixes {
		if c == cls {
			out = append(out, prefix)
		}
	}
	sort.Strings(out)
	return out
}

// Debatable 返回该工具的争议说明 (无则空)。供人工复核。
func (t *Table) Debatable(toolName string) string {
	return t.tools[normalize(toolName)].Debatable
}

// Debatables 返回所有带争议说明的工具 (工具名→说明), 供报告列出待确认项。
func (t *Table) Debatables() map[string]string {
	out := make(map[string]string)
	for name, e := range t.tools {
		if strings.TrimSpace(e.Debatable) != "" {
			out[name] = e.Debatable
		}
	}
	return out
}

// Len 返回已显式归类的工具数量。
func (t *Table) Len() int { return len(t.tools) }

// DefaultClass 返回未列名工具的兜底类别。
func (t *Table) DefaultClass() Class { return t.defaultClass }

// IsGUITool 判断一个工具是否属于图形/桌面操作类外部 MCP (按 gui_prefixes 服务名前缀)。
// scope 取目标时据此走 GUI 专门分支, 而非命令行那套 IP/域名兜底。
func (t *Table) IsGUITool(toolName string) bool {
	if len(t.guiPrefixes) == 0 {
		return false
	}
	svc := serviceOf(normalize(toolName))
	if svc == "" {
		return false
	}
	_, ok := t.guiPrefixes[svc]
	return ok
}

// GUIURLParams 返回 GUI 工具里承载网络目标 (URL/host) 的参数名, 已小写去重。
func (t *Table) GUIURLParams() []string {
	out := make([]string, len(t.guiURLParams))
	copy(out, t.guiURLParams)
	return out
}

// GUIPrefixes 返回所有图形操作类服务名前缀, 已排序。供报告/诊断列出。
func (t *Table) GUIPrefixes() []string {
	out := make([]string, 0, len(t.guiPrefixes))
	for p := range t.guiPrefixes {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}
