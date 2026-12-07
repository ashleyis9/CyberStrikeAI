// Package enhanced 是 CyberStrike 二开的独立扩展层入口 (定稿方案"主干只读、增量外挂")。
// 本文件把"两开关"控制面装配起来, 给上游 app 一个一行接入点。
package enhanced

import (
	"fmt"
	"os"
	"path/filepath"

	"cyberstrike-ai/enhanced/policy"
	"cyberstrike-ai/enhanced/risk"
	"cyberstrike-ai/internal/config"
	"cyberstrike-ai/internal/toolguard"

	"gopkg.in/yaml.v3"
)

// switchesFile 对应 enhanced/config/switches.yaml 的初始开关状态。
type switchesFile struct {
	Gear  string `yaml:"gear"`
	Scope struct {
		Enabled bool     `yaml:"enabled"`
		Entries []string `yaml:"entries"`
	} `yaml:"scope"`
	// CUAWindowGuard 是"按窗口/应用名"的 CUA 持久护栏(阶段六 item6)。随档位存活, 切档不冲掉。
	CUAWindowGuard []policy.CUAWindowGuardRule `yaml:"cua_window_guard"`
}

// configCandidates 按优先级返回某个 enhanced 配置文件可能的位置:
// 先找 configPath 所在目录旁的 enhanced/config/, 再退回当前工作目录。
func configCandidates(baseDir, name string) []string {
	rel := filepath.Join("enhanced", "config", name)
	var out []string
	if baseDir != "" && baseDir != "." {
		out = append(out, filepath.Join(baseDir, rel))
	}
	out = append(out, rel)
	return out
}

func firstExisting(paths []string) (string, bool) {
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			return p, true
		}
	}
	return "", false
}

// NewControlPlane 加载风险表 + 初始开关状态, 创建两开关控制器。
// baseDir 通常传 config.yaml 所在目录 (filepath.Dir(configPath)); 传空则只看工作目录。
// 返回控制器、配置解析告警(非致命)、错误。
func NewControlPlane(cfg *config.Config, guard *toolguard.Manager, baseDir string) (*policy.Controller, []string, error) {
	// 1) 风险表 (必需)
	riskPath, ok := firstExisting(configCandidates(baseDir, "tool_risk.yaml"))
	if !ok {
		return nil, nil, fmt.Errorf("找不到工具风险分类表 enhanced/config/tool_risk.yaml (baseDir=%q)", baseDir)
	}
	table, err := risk.Load(riskPath)
	if err != nil {
		return nil, nil, err
	}

	// 2) 初始开关 (可选; 缺省=标准档 + scope 关)
	initGear := policy.Standard
	scopeEnabled := false
	var scopeEntries []string
	var cuaWindowRules []policy.CUAWindowGuardRule
	var warnings []string
	if swPath, ok := firstExisting(configCandidates(baseDir, "switches.yaml")); ok {
		data, err := os.ReadFile(swPath)
		if err != nil {
			return nil, nil, fmt.Errorf("读取 %s: %w", swPath, err)
		}
		var sw switchesFile
		if err := yaml.Unmarshal(data, &sw); err != nil {
			return nil, nil, fmt.Errorf("解析 %s: %w", swPath, err)
		}
		if g, ok := policy.ParseGear(sw.Gear); ok {
			initGear = g
		} else if sw.Gear != "" {
			warnings = append(warnings, fmt.Sprintf("switches.yaml 的 gear=%q 无法识别, 回落标准档", sw.Gear))
		}
		scopeEnabled = sw.Scope.Enabled
		scopeEntries = sw.Scope.Entries
		cuaWindowRules = sw.CUAWindowGuard
	}

	ctl, scopeWarnings, err := policy.NewController(table, cfg, guard, initGear, scopeEnabled, scopeEntries)
	warnings = append(warnings, scopeWarnings...)
	if err != nil {
		return ctl, warnings, err
	}

	// 阶段六 item6: 应用初始 CUA 窗口护栏。非法配置不致命——告警并跳过, 保持可启动。
	if len(cuaWindowRules) > 0 {
		if err := ctl.SetCUAWindowRules(cuaWindowRules); err != nil {
			warnings = append(warnings, fmt.Sprintf("CUA 窗口护栏配置无效, 已跳过: %v", err))
		}
	}
	return ctl, warnings, nil
}
