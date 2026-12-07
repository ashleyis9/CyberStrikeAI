// Package egress 是执行节点(runner)的"出口"模块(阶段九切片3):
// 把工具出站流量导到 直连 / 固定代理 / 轮询代理 / Tor, 并在被封时自动换 IP 重试。
//
// 落点说明(如实讲清硬限制):
//   - 代理以**环境变量**(HTTP_PROXY/HTTPS_PROXY/ALL_PROXY)注入工具子进程, 覆盖**应用层/connect 类**
//     流量(HTTP、TCP connect 扫描等)。
//   - **nmap -sS 等原始 SYN/底层包扫描穿不过 SOCKS/HTTP 代理**, 只能靠节点整机挂 VPN 改出口 IP。
//   - Tor 慢、很多目标封 Tor 出口、只走 TCP、共享出口 opsec 差, 只当兜底。
package egress

import (
	"context"
	"fmt"
	"strings"
	"sync"
)

// Mode 出口模式。
type Mode string

const (
	ModeDirect   Mode = "direct"   // 直连 (节点本地 IP)
	ModeFixed    Mode = "fixed"    // 固定代理
	ModeRotating Mode = "rotating" // 轮询代理 (提取URL换IP 或 轮询网关)
	ModeTor      Mode = "tor"      // 本地 Tor (SOCKS5 + NEWNYM 换电路)
	// 以下两档是"网络层出口": 让工具沙箱跑进一个 netns, 连原始包(nmap -sS)也从该出口走。
	ModeVPN       Mode = "vpn"       // VPN 整机出口(全保真, 原始包也隐藏 IP)
	ModeTun2socks Mode = "tun2socks" // tun2socks 全局(把已有 SOCKS/轮询代理变成全局 tun)
)

// Config 出口配置。
type Config struct {
	Mode Mode `yaml:"mode" json:"mode"`

	// Fixed: 固定代理 URL (http(s)://host:port 或 socks5://host:port)。
	Fixed string `yaml:"fixed,omitempty" json:"fixed,omitempty"`

	// Rotating: 轮询代理。
	Rotating RotatingConfig `yaml:"rotating,omitempty" json:"rotating,omitempty"`

	// Tor: 本地 Tor。
	Tor TorConfig `yaml:"tor,omitempty" json:"tor,omitempty"`

	// VPN: VPN 整机出口 (netns)。
	VPN NetnsConfig `yaml:"vpn,omitempty" json:"vpn,omitempty"`
	// Tun2socks: tun2socks 全局出口 (netns)。
	Tun2socks NetnsConfig `yaml:"tun2socks,omitempty" json:"tun2socks,omitempty"`

	// MaxRetries 被封时自动换 IP 重试次数 (默认 2; 仅 rotating/tor 生效)。
	MaxRetries int `yaml:"max_retries,omitempty" json:"max_retries,omitempty"`

	// Preflight 出口自检 (执行前验证出口真的生效、没从真实 IP 泄露)。
	Preflight PreflightConfig `yaml:"preflight,omitempty" json:"preflight,omitempty"`
}

// RotatingConfig 轮询代理配置。
type RotatingConfig struct {
	// Gateway 轮询网关代理 URL (服务端自动轮换出口 IP, 每次连接可能换 IP)。
	// 设了 Gateway 就直接用它; 否则走 RefreshURL 提取型。
	Gateway string `yaml:"gateway,omitempty" json:"gateway,omitempty"`

	// RefreshURL "提取URL型": GET 这个 URL 返回一条新代理 (换 IP 时访问它)。
	RefreshURL string `yaml:"refresh_url,omitempty" json:"refresh_url,omitempty"`
	// RefreshFormat 返回格式: "line"(ip:port 或整行代理URL, 默认) | "json"。
	RefreshFormat string `yaml:"refresh_format,omitempty" json:"refresh_format,omitempty"`
	// JSONField RefreshFormat=json 时取哪个字段 (支持 a.b 点路径)。
	JSONField string `yaml:"json_field,omitempty" json:"json_field,omitempty"`
	// Scheme 当提取结果是裸 ip:port 时, 用它包成 URL (默认 http)。
	Scheme string `yaml:"scheme,omitempty" json:"scheme,omitempty"`
}

// TorConfig 本地 Tor 配置。
type TorConfig struct {
	SOCKS           string `yaml:"socks,omitempty" json:"socks,omitempty"`                       // 默认 127.0.0.1:9050
	ControlAddr     string `yaml:"control_addr,omitempty" json:"control_addr,omitempty"`         // 默认 127.0.0.1:9051
	ControlPassword string `yaml:"control_password,omitempty" json:"control_password,omitempty"` // torrc HashedControlPassword 对应的明文; 空=无密码认证
}

// NetnsConfig 是"网络层出口"(vpn / tun2socks)的配置。
// 做法: 用户在节点上先跑一个 sidecar 容器(WireGuard/gluetun 做 VPN, 或 tun2socks 容器),
// 工具容器用 docker --network container:<sidecar> 共享它的 netns, 于是所有出站(含原始包)
// 都从 sidecar 的 tun 出去。本模块只负责把 docker 网络模式算出来交给沙箱, 不自动拉起/管理
// sidecar(VPN 凭据/生命周期由用户掌控, 也避免自动装器碰凭据)。
type NetnsConfig struct {
	// SidecarContainer 提供出口的 sidecar 容器名(docker --network container:<name> 的目标)。
	SidecarContainer string `yaml:"sidecar_container,omitempty" json:"sidecar_container,omitempty"`
}

// Manager 管理当前出口状态 (当前代理 URL), 并发安全。
type Manager struct {
	cfg Config
	mu  sync.RWMutex
	// current 当前代理 URL (direct 为空)。rotating 提取型会在 Rotate 时更新。
	current string
}

// New 按配置创建出口管理器, 并解析出初始代理 URL。
func New(cfg Config) (*Manager, error) {
	if cfg.Mode == "" {
		cfg.Mode = ModeDirect
	}
	if cfg.MaxRetries <= 0 {
		cfg.MaxRetries = 2
	}
	m := &Manager{cfg: cfg}
	switch cfg.Mode {
	case ModeDirect:
		m.current = ""
	case ModeFixed:
		if strings.TrimSpace(cfg.Fixed) == "" {
			return nil, fmt.Errorf("fixed 模式需要配置 fixed 代理 URL")
		}
		m.current = cfg.Fixed
	case ModeRotating:
		if cfg.Rotating.Gateway == "" && cfg.Rotating.RefreshURL == "" {
			return nil, fmt.Errorf("rotating 模式需要配置 gateway 或 refresh_url")
		}
		m.current = cfg.Rotating.Gateway // 提取型初始为空, 首次 Rotate 填
	case ModeTor:
		socks := cfg.Tor.SOCKS
		if socks == "" {
			socks = "127.0.0.1:9050"
		}
		m.current = "socks5://" + socks
	case ModeVPN:
		if strings.TrimSpace(cfg.VPN.SidecarContainer) == "" {
			return nil, fmt.Errorf("vpn 模式需要配置 vpn.sidecar_container(提供 VPN 出口的 sidecar 容器名)")
		}
		m.current = "" // netns 层接管, 不注入代理 env
	case ModeTun2socks:
		if strings.TrimSpace(cfg.Tun2socks.SidecarContainer) == "" {
			return nil, fmt.Errorf("tun2socks 模式需要配置 tun2socks.sidecar_container")
		}
		m.current = ""
	default:
		return nil, fmt.Errorf("不支持的出口模式: %q", cfg.Mode)
	}
	return m, nil
}

// Mode 返回当前模式。
func (m *Manager) Mode() Mode { return m.cfg.Mode }

// MaxRetries 返回被封换 IP 的重试上限。
func (m *Manager) MaxRetries() int {
	if m.cfg.Mode == ModeRotating || m.cfg.Mode == ModeTor {
		return m.cfg.MaxRetries
	}
	return 0
}

// NetworkMode 返回要传给沙箱的 docker 网络模式:
//   - vpn / tun2socks: "container:<sidecar>" (工具容器共享 sidecar 的 netns)。
//   - 其它模式: 空 (沙箱按默认 bridge/none 处理)。
//
// 注意: 网络层出口只在 Docker 后端有效(需要能 docker --network container:...);
// 进程后端无法共享容器 netns, 节点应确保用 Docker 后端。
func (m *Manager) NetworkMode() string {
	switch m.cfg.Mode {
	case ModeVPN:
		return "container:" + m.cfg.VPN.SidecarContainer
	case ModeTun2socks:
		return "container:" + m.cfg.Tun2socks.SidecarContainer
	}
	return ""
}

// current 代理 URL 的读取。
func (m *Manager) currentProxy() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.current
}

// EnvFor 返回要注入工具子进程的代理环境变量 (direct 返回空)。
func (m *Manager) EnvFor() []string {
	p := m.currentProxy()
	if p == "" {
		return nil
	}
	// 大小写都给, 覆盖不同工具的读取习惯。
	return []string{
		"HTTP_PROXY=" + p, "http_proxy=" + p,
		"HTTPS_PROXY=" + p, "https_proxy=" + p,
		"ALL_PROXY=" + p, "all_proxy=" + p,
	}
}

// Summary 返回出口摘要 (给 Hello.Egress 回传展示)。
func (m *Manager) Summary() string {
	switch m.cfg.Mode {
	case ModeDirect:
		return "direct"
	case ModeFixed:
		return "fixed:" + redact(m.cfg.Fixed)
	case ModeRotating:
		if m.cfg.Rotating.RefreshURL != "" {
			return "rotating:refresh-url"
		}
		return "rotating:gateway"
	case ModeTor:
		return "tor"
	case ModeVPN:
		return "vpn:" + m.cfg.VPN.SidecarContainer
	case ModeTun2socks:
		return "tun2socks:" + m.cfg.Tun2socks.SidecarContainer
	}
	return string(m.cfg.Mode)
}

// redact 抹掉 URL 里的用户名密码。
func redact(raw string) string {
	if i := strings.Index(raw, "@"); i >= 0 {
		if j := strings.Index(raw, "://"); j >= 0 && j < i {
			return raw[:j+3] + "***@" + raw[i+1:]
		}
	}
	return raw
}

// Rotate 换一个新出口 IP:
//   - rotating 提取型: GET refresh_url 拿新代理并切换。
//   - rotating 网关型: 网关本身每连接轮换, 无需动作 (返回 nil)。
//   - tor: 向控制端口发 SIGNAL NEWNYM 换电路。
//   - 其它模式: 无操作。
func (m *Manager) Rotate(ctx context.Context) error {
	switch m.cfg.Mode {
	case ModeRotating:
		if m.cfg.Rotating.RefreshURL == "" {
			return nil // 网关型: 下次连接自动换
		}
		proxy, err := fetchRotatingProxy(ctx, m.cfg.Rotating)
		if err != nil {
			return err
		}
		m.mu.Lock()
		m.current = proxy
		m.mu.Unlock()
		return nil
	case ModeTor:
		return torNewnym(ctx, m.cfg.Tor)
	default:
		return nil
	}
}
