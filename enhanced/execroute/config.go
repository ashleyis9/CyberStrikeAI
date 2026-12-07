package execroute

import (
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// Config 是 enhanced/config/exec_router.yaml 的内容(全部可选)。
type Config struct {
	// RelayAdminURL relay 的 loopback admin 地址(读在线节点)。默认 http://127.0.0.1:7900。
	RelayAdminURL string `yaml:"relay_admin_url,omitempty"`
	// StoreFile 备注名/标签持久化文件。默认 enhanced/config/exec_devices.json。
	StoreFile string `yaml:"store_file,omitempty"`
	// DefaultActive 启动时默认选中的执行设备(auto/vps/<节点名>)。默认 auto(不约束)。
	DefaultActive string `yaml:"default_active,omitempty"`
	// TrustAuditFile VPS 侧 trust 审计日志(JSONL)。默认 enhanced/config/exec_trust_audit.log。
	TrustAuditFile string `yaml:"trust_audit_file,omitempty"`
}

// Load 从 baseDir/enhanced/config/exec_router.yaml 读配置; 不存在返回 found=false + 默认值。
func Load(baseDir string) (Config, bool, error) {
	cfg := Config{
		RelayAdminURL: "http://127.0.0.1:7900",
		DefaultActive: "auto",
	}
	path := filepath.Join(baseDir, "enhanced", "config", "exec_router.yaml")
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			// 退回当前工作目录下的相对路径。
			b, err = os.ReadFile(filepath.Join("enhanced", "config", "exec_router.yaml"))
			if err != nil {
				return cfg, false, nil
			}
		} else {
			return cfg, false, fmt.Errorf("读取 exec_router.yaml 失败: %w", err)
		}
	}
	if err := yaml.Unmarshal(b, &cfg); err != nil {
		return cfg, false, fmt.Errorf("解析 exec_router.yaml 失败: %w", err)
	}
	if cfg.RelayAdminURL == "" {
		cfg.RelayAdminURL = "http://127.0.0.1:7900"
	}
	if cfg.DefaultActive == "" {
		cfg.DefaultActive = "auto"
	}
	return cfg, true, nil
}

// NewFromConfig 按配置构造一个 Router(含 store)。
func NewFromConfig(baseDir string, cfg Config) (*Router, error) {
	storePath := cfg.StoreFile
	if storePath == "" {
		storePath = filepath.Join(baseDir, "enhanced", "config", "exec_devices.json")
	}
	store, err := NewStore(storePath)
	if err != nil {
		return nil, err
	}
	r := NewRouter(cfg.RelayAdminURL, store)
	r.SetActive(cfg.DefaultActive)
	auditPath := cfg.TrustAuditFile
	if auditPath == "" {
		auditPath = filepath.Join(baseDir, "enhanced", "config", "exec_trust_audit.log")
	}
	r.SetTrustAuditor(auditPath)
	return r, nil
}
