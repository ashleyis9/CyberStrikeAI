package ai

import (
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// routerFile 对应 enhanced/config/ai_router.yaml 的文件结构。
type routerFile struct {
	Enabled      bool              `yaml:"enabled"`
	Profiles     []ChannelProfile  `yaml:"profiles"`
	TaskDefaults map[string]string `yaml:"task_defaults"`
}

// configCandidates 按优先级返回 enhanced 配置文件可能的位置(与 enhanced/control.go 的
// 同名约定一致):先找 baseDir(config.yaml 所在目录)旁的 enhanced/config/,再退回工作目录。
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

// LoadRouterConfig 读取 enhanced/config/ai_router.yaml。文件不存在不是错误——返回
// 禁用态的空配置(found=false),保持"不部署即不介入"的默认行为。
func LoadRouterConfig(baseDir string) (cfg RouterConfig, found bool, err error) {
	path, ok := firstExisting(configCandidates(baseDir, "ai_router.yaml"))
	if !ok {
		return RouterConfig{}, false, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return RouterConfig{}, false, fmt.Errorf("读取 %s: %w", path, err)
	}
	var f routerFile
	if err := yaml.Unmarshal(data, &f); err != nil {
		return RouterConfig{}, false, fmt.Errorf("解析 %s: %w", path, err)
	}
	return RouterConfig{Enabled: f.Enabled, Profiles: f.Profiles, TaskDefaults: f.TaskDefaults}, true, nil
}
