package main

import (
	"fmt"
	"os"
	"time"

	"cyberstrike-ai/enhanced/execnode/egress"
	"cyberstrike-ai/enhanced/execnode/provision"
	"cyberstrike-ai/enhanced/execnode/trust"

	"gopkg.in/yaml.v3"
)

// RunnerConfig 是 `cs2k-runner node` 的配置(YAML)。
type RunnerConfig struct {
	// Name 节点展示名(真实身份以 mTLS 证书 CN 为准)。
	Name string `yaml:"name"`
	// RelayAddr relay 的公网地址 host:port。
	RelayAddr string `yaml:"relay_addr"`
	// ServerName 校验 relay 证书用的名字(空则用 relay_addr 的 host)。
	ServerName string `yaml:"server_name,omitempty"`
	// TLS 节点证书材料路径。
	TLS struct {
		CA   string `yaml:"ca"`
		Cert string `yaml:"cert"`
		Key  string `yaml:"key"`
	} `yaml:"tls"`
	// ToolsFile 白名单工具清单路径。
	ToolsFile string `yaml:"tools_file"`
	// Sandbox 执行后端策略(可选; 省略用安全默认)。
	Sandbox struct {
		// PreferProcess 为真则即使 Docker 可用也用进程后端(调试)。
		PreferProcess bool `yaml:"prefer_process,omitempty"`
		// AllowProcessFallback Docker 不可用时是否回退进程后端(默认 true)。
		AllowProcessFallback *bool `yaml:"allow_process_fallback,omitempty"`
		// DefaultImage Docker 默认镜像(空用沙箱默认)。
		DefaultImage string `yaml:"default_image,omitempty"`
		// DefaultTimeoutSeconds 工具默认超时秒(默认 300)。
		DefaultTimeoutSeconds int `yaml:"default_timeout_seconds,omitempty"`
	} `yaml:"sandbox"`

	// Egress 出口配置 (切片3): direct/fixed/rotating/tor。省略=直连。
	Egress egress.Config `yaml:"egress,omitempty"`

	// Provision 缺工具自动安装 (切片4): 默认关闭。
	Provision provision.Config `yaml:"provision,omitempty"`

	// Trust 逐主机权限开关 (阶段十): 默认锁死, 可被用户经对话指令 trust_on 开启全权限。
	// 省略整段 = 默认 eligible(可被远程 trust) + 暴露受门控的 shell 工具 + 无自动回落。
	Trust trust.Config `yaml:"trust,omitempty"`
	// TrustAuditFile trust 审计日志文件 (JSONL)。空 = cs2k-trust-audit.log。
	TrustAuditFile string `yaml:"trust_audit_file,omitempty"`
}

func loadRunnerConfig(path string) (*RunnerConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取 runner 配置失败: %w", err)
	}
	var c RunnerConfig
	if err := yaml.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("解析 runner 配置失败: %w", err)
	}
	if c.RelayAddr == "" {
		return nil, fmt.Errorf("配置缺少 relay_addr")
	}
	if c.ToolsFile == "" {
		return nil, fmt.Errorf("配置缺少 tools_file")
	}
	if c.TLS.CA == "" || c.TLS.Cert == "" || c.TLS.Key == "" {
		return nil, fmt.Errorf("配置缺少 tls.ca / tls.cert / tls.key")
	}
	if c.Name == "" {
		c.Name = "node"
	}
	return &c, nil
}

func (c *RunnerConfig) defaultTimeout() time.Duration {
	if c.Sandbox.DefaultTimeoutSeconds > 0 {
		return time.Duration(c.Sandbox.DefaultTimeoutSeconds) * time.Second
	}
	return 5 * time.Minute
}
