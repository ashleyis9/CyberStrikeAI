// Package toolspec 定义执行节点(runner)的"白名单工具清单"格式与校验。
//
// 设计要点(阶段九需求1/4/5):
//   - 节点**只暴露清单里声明的结构化工具**, 绝无裸 shell / exec / 任意命令。
//   - 每个工具是一条结构化规格: 固定可执行文件 Cmd + 参数 schema, 调用时按 schema 组装 argv,
//     argv 直传不经 shell 解析(天然防注入), 与上游 internal/config.ToolConfig 同构。
//   - Provision(缺工具自动装, 切片4)所需的供应链字段(版本锁/checksum/可信源)预留在此,
//     切片1 先不消费, 只校验格式。
package toolspec

import (
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// toolNamePattern 限制工具名为 MCP/命名空间友好的字符集 (字母数字 . _ -),
// 避免 "::" 前缀冲突与注入。
var toolNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// Manifest 是一个节点的完整工具清单。
type Manifest struct {
	// Tools 本节点暴露的白名单工具。空清单 = 节点不提供任何工具(合法, 但无意义)。
	Tools []Tool `yaml:"tools" json:"tools"`
}

// Tool 是一条结构化工具规格。
type Tool struct {
	// Name 工具名 (在本节点内唯一)。VPS 侧看到的是 "<节点名>::<Name>"。
	Name string `yaml:"name" json:"name"`
	// Description 工具描述, 透传给 MCP 工具列表。
	Description string `yaml:"description" json:"description"`
	// Cmd 固定可执行文件 (如 "nmap", "/usr/bin/nuclei")。**必须是具体命令, 不接受 shell**。
	Cmd string `yaml:"cmd" json:"cmd"`
	// Params 参数定义。调用时按此组装 argv。
	Params []Param `yaml:"params,omitempty" json:"params,omitempty"`
	// FixedArgs 固定前置参数 (在 Params 组装出的参数之前)。
	FixedArgs []string `yaml:"fixed_args,omitempty" json:"fixed_args,omitempty"`
	// Network 本工具是否需要网络 (默认 true: 渗透工具基本都要出站)。
	Network *bool `yaml:"network,omitempty" json:"network,omitempty"`
	// TimeoutSeconds 单次执行墙钟超时; <=0 用节点默认。
	TimeoutSeconds int `yaml:"timeout_seconds,omitempty" json:"timeout_seconds,omitempty"`
	// Image Docker 后端镜像 (空用节点默认)。
	Image string `yaml:"image,omitempty" json:"image,omitempty"`

	// ---- 供应链/Provision 字段 (切片4 消费; 切片1 仅校验存在性/格式) ----
	// Version 期望版本 (锁版本)。
	Version string `yaml:"version,omitempty" json:"version,omitempty"`
	// Source 可信安装来源标识 (如 "apt:nmap", "docker", "go:github.com/...@v1.2.3")。
	Source string `yaml:"source,omitempty" json:"source,omitempty"`
	// Checksum 期望校验和 (如 "sha256:abc..."); provision 下载后必须比对一致才安装。
	Checksum string `yaml:"checksum,omitempty" json:"checksum,omitempty"`
}

// Param 是一个工具参数定义。
type Param struct {
	Name     string `yaml:"name" json:"name"`
	Type     string `yaml:"type" json:"type"` // string | int | bool | enum
	Required bool   `yaml:"required,omitempty" json:"required,omitempty"`
	// Flag 命令行标志 (如 "-p", "--url"); 空表示位置参数。
	Flag string `yaml:"flag,omitempty" json:"flag,omitempty"`
	// Description 参数说明。
	Description string `yaml:"description,omitempty" json:"description,omitempty"`
	// Enum 当 Type=enum 时的合法取值集; 调用值不在集合内直接拒绝。
	Enum []string `yaml:"enum,omitempty" json:"enum,omitempty"`
	// Default 默认值 (字符串形式); 仅在未传且非必填时使用。
	Default string `yaml:"default,omitempty" json:"default,omitempty"`
}

// NetworkEnabled 返回工具是否需要网络 (默认 true)。
func (t Tool) NetworkEnabled() bool {
	if t.Network == nil {
		return true
	}
	return *t.Network
}

// Load 从 YAML 文件读入并校验清单。
func Load(path string) (*Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取工具清单失败: %w", err)
	}
	var m Manifest
	if err := yaml.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("解析工具清单失败: %w", err)
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return &m, nil
}

// Validate 校验清单合法性: 工具名唯一/合规、Cmd 非空非 shell、参数类型合法。
func (m *Manifest) Validate() error {
	seen := map[string]bool{}
	for i := range m.Tools {
		t := &m.Tools[i]
		if !toolNamePattern.MatchString(t.Name) {
			return fmt.Errorf("工具名不合规 %q (只允许字母数字 . _ -, 首字符为字母数字)", t.Name)
		}
		if seen[t.Name] {
			return fmt.Errorf("工具名重复: %q", t.Name)
		}
		seen[t.Name] = true
		if err := validateCmd(t.Cmd); err != nil {
			return fmt.Errorf("工具 %q: %w", t.Name, err)
		}
		pnames := map[string]bool{}
		for j := range t.Params {
			p := &t.Params[j]
			if strings.TrimSpace(p.Name) == "" {
				return fmt.Errorf("工具 %q: 参数 #%d 缺少 name", t.Name, j)
			}
			if pnames[p.Name] {
				return fmt.Errorf("工具 %q: 参数名重复 %q", t.Name, p.Name)
			}
			pnames[p.Name] = true
			switch p.Type {
			case "string", "int", "bool", "enum":
			default:
				return fmt.Errorf("工具 %q 参数 %q: 不支持的类型 %q (支持 string/int/bool/enum)", t.Name, p.Name, p.Type)
			}
			if p.Type == "enum" && len(p.Enum) == 0 {
				return fmt.Errorf("工具 %q 参数 %q: enum 类型必须给出 enum 取值集", t.Name, p.Name)
			}
		}
	}
	return nil
}

// validateCmd 确保 Cmd 是一个具体命令而非 shell 调用。
// 拒绝空值、拒绝含 shell 元字符(节点绝不暴露裸 shell / 命令拼接)。
func validateCmd(cmd string) error {
	c := strings.TrimSpace(cmd)
	if c == "" {
		return fmt.Errorf("cmd 不能为空")
	}
	// 典型 shell 解释器直接拒绝, 防止"把一条工具伪装成 shell 入口"。
	base := c
	if idx := strings.LastIndexAny(base, `/\`); idx >= 0 {
		base = base[idx+1:]
	}
	switch strings.ToLower(base) {
	case "sh", "bash", "zsh", "dash", "ash", "cmd", "cmd.exe", "powershell", "powershell.exe", "pwsh":
		return fmt.Errorf("cmd 不允许是 shell 解释器 (%q): 节点只暴露结构化工具, 不暴露裸 shell", cmd)
	}
	// shell 元字符出现在 cmd 里几乎一定是拼命令, 拒绝。
	if strings.ContainsAny(c, "|&;<>`$(){}*?!\n\r") {
		return fmt.Errorf("cmd 含非法字符 (shell 元字符): %q", cmd)
	}
	return nil
}

// Find 按名查工具。
func (m *Manifest) Find(name string) (*Tool, bool) {
	for i := range m.Tools {
		if m.Tools[i].Name == name {
			return &m.Tools[i], true
		}
	}
	return nil, false
}

// ToolNames 返回排序后的工具名, 便于日志/注册稳定。
func (m *Manifest) ToolNames() []string {
	out := make([]string, 0, len(m.Tools))
	for i := range m.Tools {
		out = append(out, m.Tools[i].Name)
	}
	sort.Strings(out)
	return out
}
