// Package provision 是执行节点的"缺工具自动安装"(阶段九切片4)。
//
// 供应链安全第一(用户明确优先级, 否则自动装器自己成后门, 和保 VPS 的目标打架):
//   - 只认白名单来源 scheme: apt / go / docker / url。
//   - url 源**必须**带 sha256 校验和, 且主机在可信主机白名单内; 下载后校验一致才安装, 否则 fail-closed。
//   - go 源**必须**锁版本(module@vX.Y.Z), 走 Go module proxy + sum.golang.org 自带校验。
//   - apt 源在给了 version 时锁版本安装。
//   - docker 源表示"该工具由容器镜像提供", 主机不安装(推荐生产路径=预装工具集镜像, 清单只补长尾)。
//   - 默认整体**关闭**(enabled=false); 不主动乱装。
package provision

import (
	"context"
	"fmt"
	"os/exec"
	"strings"

	"cyberstrike-ai/enhanced/execnode/toolspec"

	"go.uber.org/zap"
)

// Config 自动安装配置。
type Config struct {
	// Enabled 总开关; false(默认) = 缺工具只报错不安装。
	Enabled bool `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	// OnDemand true 时在工具调用前按需安装; false(默认) = 仅启动时 preflight 安装。
	OnDemand bool `yaml:"on_demand,omitempty" json:"on_demand,omitempty"`
	// TrustedURLHosts url 源允许的下载主机白名单 (精确主机名)。空 = 不允许任何 url 源。
	TrustedURLHosts []string `yaml:"trusted_url_hosts,omitempty" json:"trusted_url_hosts,omitempty"`
	// InstallDir url 源下载的二进制落地目录 (需在工具执行的 PATH 内)。默认 /usr/local/bin。
	InstallDir string `yaml:"install_dir,omitempty" json:"install_dir,omitempty"`
}

// Provisioner 负责确保工具就绪。
type Provisioner struct {
	cfg    Config
	logger *zap.Logger
}

// New 创建 Provisioner。
func New(cfg Config, logger *zap.Logger) *Provisioner {
	if logger == nil {
		logger = zap.NewNop()
	}
	if cfg.InstallDir == "" {
		cfg.InstallDir = "/usr/local/bin"
	}
	return &Provisioner{cfg: cfg, logger: logger}
}

// Enabled 返回总开关。
func (p *Provisioner) Enabled() bool { return p.cfg.Enabled }

// OnDemand 返回是否按需安装。
func (p *Provisioner) OnDemand() bool { return p.cfg.Enabled && p.cfg.OnDemand }

// Available 工具是否已在 PATH。
func (p *Provisioner) Available(cmd string) bool {
	if strings.ContainsAny(cmd, `/\`) {
		// 绝对/相对路径: 直接看文件可执行性由 exec 决定, 这里只做存在性近似。
		_, err := exec.LookPath(cmd)
		return err == nil
	}
	_, err := exec.LookPath(cmd)
	return err == nil
}

// Ensure 确保某工具就绪: 已有则直接返回; 缺失且启用则按来源安装(带供应链校验)。
// 返回 installed(本次是否执行了安装) 与 error。
func (p *Provisioner) Ensure(ctx context.Context, t toolspec.Tool) (bool, error) {
	if p.Available(t.Cmd) {
		return false, nil
	}
	if !p.cfg.Enabled {
		return false, fmt.Errorf("工具 %q(cmd=%s) 缺失且未启用自动安装(provision.enabled=false)", t.Name, t.Cmd)
	}
	src, err := parseSource(t.Source)
	if err != nil {
		return false, fmt.Errorf("工具 %q: %w", t.Name, err)
	}
	p.logger.Info("自动安装缺失工具", zap.String("tool", t.Name), zap.String("cmd", t.Cmd), zap.String("source", t.Source))
	switch src.scheme {
	case "docker":
		return false, fmt.Errorf("工具 %q 的来源是 docker: 应由容器镜像提供, 主机不安装(请用预装工具集镜像)", t.Name)
	case "apt":
		if err := p.installApt(ctx, src.rest, t.Version); err != nil {
			return false, err
		}
	case "go":
		if err := p.installGo(ctx, src.rest); err != nil {
			return false, err
		}
	case "url":
		if err := p.installURL(ctx, src.rest, t); err != nil {
			return false, err
		}
	default:
		return false, fmt.Errorf("工具 %q: 不支持的来源 scheme %q", t.Name, src.scheme)
	}
	if !p.Available(t.Cmd) {
		return true, fmt.Errorf("工具 %q 安装后仍不可用(可能未落到 PATH, 或 cmd 名与安装包不一致)", t.Name)
	}
	return true, nil
}

// Preflight 启动时过一遍清单: 检查每个工具, 缺的(若启用)安装。返回每个工具的状态报告。
func (p *Provisioner) Preflight(ctx context.Context, m *toolspec.Manifest) []string {
	var report []string
	for i := range m.Tools {
		t := m.Tools[i]
		if p.Available(t.Cmd) {
			report = append(report, fmt.Sprintf("%s: 就绪", t.Name))
			continue
		}
		if !p.cfg.Enabled {
			report = append(report, fmt.Sprintf("%s: 缺失(未启用自动安装)", t.Name))
			continue
		}
		installed, err := p.Ensure(ctx, t)
		switch {
		case err != nil:
			report = append(report, fmt.Sprintf("%s: 安装失败 - %v", t.Name, err))
		case installed:
			report = append(report, fmt.Sprintf("%s: 已自动安装", t.Name))
		default:
			report = append(report, fmt.Sprintf("%s: 就绪", t.Name))
		}
	}
	return report
}
