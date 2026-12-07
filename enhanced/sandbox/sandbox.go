// Package sandbox 是 CyberStrike 二开 enhanced 层的"强隔离执行环境"
// (定稿方案 v2 明确标注的少数"真需自建"项之一, 阶段四第 2 块)。
//
// 用途: 在红队自动化里跑"不可信脚本/工具"(verify 脚本、PoC、第三方工具)时,
// 把执行关进一个受限环境, 限制网络、资源、文件系统与权限, 并对输出做上限截断,
// 避免一个失控脚本拖垮主进程或打穿宿主。
//
// 两种后端, 自动择优:
//   - DockerExecutor (容器, 首选强隔离): docker run + --network none + 资源上限 +
//     只读根 + cap-drop ALL + no-new-privileges + 非 root 用户 + --rm。
//   - ProcessExecutor (受限进程, 回退): 独立临时工作目录 + 进程组整组击杀 +
//     超时 + 环境变量白名单 + 输出上限 + (Linux 上) prlimit 资源限制 + 可选降权。
//     隔离强度弱于容器, 仅作无 Docker 环境下的纵深防御, 已在文档与返回里标注。
//
// 档位 (Policy) 与两开关对齐: 谨慎档强制断网+更紧资源; 激进档可放开网络。
// 本包不 import 主循环, 是独立库 + 一个可选 HTTP 接口。
package sandbox

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Backend 标识实际使用的执行后端。
type Backend string

const (
	BackendDocker  Backend = "docker"
	BackendProcess Backend = "process"
)

// Spec 描述一次沙箱执行请求。
type Spec struct {
	// Cmd 可执行文件或解释器 (如 "python3", "/bin/sh", "nmap"); 必填。
	Cmd string `json:"cmd"`
	// Args 命令行参数 (不经过 shell 解析, 直接 argv 传递, 天然防注入)。
	Args []string `json:"args"`
	// Stdin 标准输入内容 (如把脚本正文通过 "python3 -" + Stdin 传入)。
	Stdin string `json:"stdin"`
	// Env 额外环境变量 (key=value)。仅这些 + 一个最小基线 (PATH 等) 会进入子进程/容器,
	// 宿主的其它环境变量不会泄漏进去。
	Env []string `json:"env"`
	// Files 写入工作目录的文件 (相对路径 -> 内容)。用于把脚本/数据投喂进隔离环境。
	// 相对路径会被清洗, 不允许逃出工作目录 (.. 会被拒绝)。
	Files map[string]string `json:"files"`
	// WorkdirName 工作目录内的子目录名 (可空); 命令的 cwd 为工作目录根。
	WorkdirName string `json:"workdir_name"`
	// Timeout 墙钟超时; <=0 时用 Policy.DefaultTimeout。到点整组击杀。
	Timeout time.Duration `json:"timeout_ns"`
	// Network 是否允许网络 (仅在 Policy.AllowNetwork 也为真时才真正放开)。
	Network bool `json:"network"`
	// MaxOutputBytes stdout/stderr 各自的字节上限; <=0 用 Policy 默认。超出截断并标记。
	MaxOutputBytes int `json:"max_output_bytes"`
	// Image Docker 后端使用的镜像; 空时用 Policy.DefaultImage。Process 后端忽略。
	Image string `json:"image"`
	// NetworkMode 指定 Docker 后端的网络模式 (docker --network 的值), 如 "container:cs2k-vpn"
	// 让工具容器共享某 sidecar 的网络命名空间 (VPN/tun2socks 整机出口, 连原始包也走该出口)。
	// 为空时按 Network/Policy 决定 bridge/none。**仅 Docker 后端支持**; 进程后端遇到非空会拒绝执行
	// (防止本该走 VPN 的流量从真实 IP 泄露)。
	NetworkMode string `json:"network_mode,omitempty"`
}

// Result 是一次沙箱执行的结果。
type Result struct {
	Backend   Backend       `json:"backend"`
	ExitCode  int           `json:"exit_code"`
	Stdout    string        `json:"stdout"`
	Stderr    string        `json:"stderr"`
	TimedOut  bool          `json:"timed_out"`
	Truncated bool          `json:"truncated"` // stdout/stderr 是否被上限截断
	Duration  time.Duration `json:"duration_ns"`
	StartedAt time.Time     `json:"started_at"`
	// Warnings 非致命告警 (如"回退到进程后端, 隔离强度较弱")。
	Warnings []string `json:"warnings,omitempty"`
}

// Executor 是沙箱后端的统一接口。
type Executor interface {
	// Run 在隔离环境里执行 Spec。返回的 error 仅代表"沙箱本身出错"
	// (启动失败、配置非法); 被执行命令的非零退出用 Result.ExitCode 表达, 不作为 error。
	Run(ctx context.Context, spec Spec) (Result, error)
	// Name 返回后端标识。
	Name() Backend
	// Available 后端当前是否可用 (如 Docker 是否就绪)。
	Available() bool
	// runWithPolicy 用给定策略执行 (包内部接口, 由 Sandbox 门面调用以统一施加 Policy)。
	runWithPolicy(ctx context.Context, spec Spec, policy Policy) (Result, error)
}

// Policy 是沙箱的运行时策略 (可随档位热切)。
type Policy struct {
	// AllowNetwork 是否允许任何执行开网络 (档位级总闸; Spec.Network 还要再申请)。
	AllowNetwork bool `json:"allow_network" yaml:"allow_network"`
	// DefaultTimeout Spec 未指定超时时的默认值。
	DefaultTimeout time.Duration `json:"default_timeout_ns" yaml:"default_timeout"`
	// MaxTimeout 允许的最大超时 (Spec 超过则夹到此值)。<=0 不限。
	MaxTimeout time.Duration `json:"max_timeout_ns" yaml:"max_timeout"`
	// DefaultMaxOutputBytes stdout/stderr 默认字节上限。
	DefaultMaxOutputBytes int `json:"default_max_output_bytes" yaml:"default_max_output_bytes"`
	// MemoryBytes 内存上限 (Docker --memory / Linux RLIMIT_AS)。<=0 不限。
	MemoryBytes int64 `json:"memory_bytes" yaml:"memory_bytes"`
	// CPUs CPU 配额 (Docker --cpus)。<=0 不限。Process 后端不强制。
	CPUs float64 `json:"cpus" yaml:"cpus"`
	// PidsLimit 进程数上限 (Docker --pids-limit / Linux RLIMIT_NPROC)。<=0 不限。
	PidsLimit int `json:"pids_limit" yaml:"pids_limit"`
	// DefaultImage Docker 后端默认镜像。
	DefaultImage string `json:"default_image" yaml:"default_image"`
	// PreferProcess 为真时即使 Docker 可用也用进程后端 (调试/受限环境)。
	PreferProcess bool `json:"prefer_process" yaml:"prefer_process"`
	// RunUser Process 后端在以 root 运行时尝试降权到的 uid:gid (如 "65534:65534"); 空=不降权。
	// Docker 后端用 --user 传同一值, 空时默认 "65534:65534" (nobody)。
	RunUser string `json:"run_user" yaml:"run_user"`
	// AllowProcessFallback 为真时, Docker 不可用可回退进程后端; 为假则直接报错
	// (谨慎档可设假, 要求"无容器不执行")。
	AllowProcessFallback bool `json:"allow_process_fallback" yaml:"allow_process_fallback"`
}

// DefaultPolicy 返回标准档策略。
func DefaultPolicy() Policy {
	return Policy{
		AllowNetwork:          false,
		DefaultTimeout:        60 * time.Second,
		MaxTimeout:            10 * time.Minute,
		DefaultMaxOutputBytes: 256 * 1024,
		MemoryBytes:           512 * 1024 * 1024,
		CPUs:                  1.0,
		PidsLimit:             128,
		DefaultImage:          "alpine:3.20",
		PreferProcess:         false,
		RunUser:               "65534:65534",
		AllowProcessFallback:  true,
	}
}

// PolicyForGear 按档位返回沙箱策略, 与 reflector/policy 的档位对齐。
func PolicyForGear(gear string) Policy {
	p := DefaultPolicy()
	switch strings.ToLower(strings.TrimSpace(gear)) {
	case "aggressive", "激进":
		p.AllowNetwork = true
		p.DefaultTimeout = 2 * time.Minute
		p.MaxTimeout = 30 * time.Minute
		p.MemoryBytes = 2 * 1024 * 1024 * 1024
		p.CPUs = 2.0
		p.PidsLimit = 512
		p.AllowProcessFallback = true
	case "cautious", "谨慎":
		p.AllowNetwork = false
		p.DefaultTimeout = 30 * time.Second
		p.MaxTimeout = 3 * time.Minute
		p.MemoryBytes = 256 * 1024 * 1024
		p.CPUs = 0.5
		p.PidsLimit = 64
		p.AllowProcessFallback = false // 谨慎档: 无容器不执行
	}
	return p
}

// resolveTimeout 结合 Spec 与 Policy 得出最终超时。
func (p Policy) resolveTimeout(spec Spec) time.Duration {
	t := spec.Timeout
	if t <= 0 {
		t = p.DefaultTimeout
	}
	if t <= 0 {
		t = 60 * time.Second
	}
	if p.MaxTimeout > 0 && t > p.MaxTimeout {
		t = p.MaxTimeout
	}
	return t
}

func (p Policy) resolveMaxOutput(spec Spec) int {
	n := spec.MaxOutputBytes
	if n <= 0 {
		n = p.DefaultMaxOutputBytes
	}
	if n <= 0 {
		n = 256 * 1024
	}
	return n
}

// networkEnabled 结合档位总闸与单次申请决定是否真正放开网络。
func (p Policy) networkEnabled(spec Spec) bool {
	return p.AllowNetwork && spec.Network
}

// Sandbox 是对外门面: 持有策略与可用后端, 自动择优并发安全地执行。
type Sandbox struct {
	policy  Policy
	docker  *DockerExecutor
	process *ProcessExecutor
}

// ErrNoBackend 表示没有可用后端 (如谨慎档禁止回退且 Docker 不可用)。
var ErrNoBackend = errors.New("sandbox: 无可用执行后端")

// New 用给定策略创建门面。会探测 Docker 是否可用。
func New(policy Policy) *Sandbox {
	return &Sandbox{
		policy:  policy,
		docker:  NewDockerExecutor(),
		process: NewProcessExecutor(),
	}
}

// SetPolicy 热切策略 (档位切换)。
func (s *Sandbox) SetPolicy(p Policy) { s.policy = p }

// Policy 返回当前策略。
func (s *Sandbox) Policy() Policy { return s.policy }

// pick 选择后端: 除非 PreferProcess 或 Docker 不可用, 否则优先 Docker。
// 回退进程后端需 Policy.AllowProcessFallback 为真。
func (s *Sandbox) pick() (Executor, []string, error) {
	var warnings []string
	if !s.policy.PreferProcess && s.docker.Available() {
		return s.docker, nil, nil
	}
	if s.policy.PreferProcess && s.docker.Available() {
		warnings = append(warnings, "策略 PreferProcess=true, 跳过可用的 Docker 改用进程后端")
	}
	if !s.policy.AllowProcessFallback {
		return nil, warnings, fmt.Errorf("%w: Docker 不可用且当前档位禁止回退到进程后端", ErrNoBackend)
	}
	if !s.docker.Available() {
		warnings = append(warnings, "Docker 不可用, 回退到进程后端 (隔离强度弱于容器)")
	}
	return s.process, warnings, nil
}

// Run 自动择优后端并执行。
func (s *Sandbox) Run(ctx context.Context, spec Spec) (Result, error) {
	exec, warnings, err := s.pick()
	if err != nil {
		return Result{Warnings: warnings}, err
	}
	res, err := exec.runWithPolicy(ctx, spec, s.policy)
	res.Warnings = append(warnings, res.Warnings...)
	return res, err
}

// Status 返回后端可用性与当前策略 (供状态接口)。
func (s *Sandbox) Status() map[string]any {
	return map[string]any{
		"policy":           s.policy,
		"docker_available": s.docker.Available(),
		"process_backend":  true,
		"active_backend":   s.activeBackendName(),
	}
}

func (s *Sandbox) activeBackendName() Backend {
	if !s.policy.PreferProcess && s.docker.Available() {
		return BackendDocker
	}
	if s.policy.AllowProcessFallback || s.policy.PreferProcess {
		return BackendProcess
	}
	return "none"
}
