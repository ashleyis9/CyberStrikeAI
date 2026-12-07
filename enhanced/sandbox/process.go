package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// ProcessExecutor 是回退后端: 在宿主上以受限方式跑子进程。
// 隔离手段 (纵深防御, 弱于容器, 已在 Result.Warnings/文档标注):
//   - 独立临时工作目录作为 cwd, 结束即删。
//   - 不经 shell, argv 直传, 防 shell 注入。
//   - 环境变量白名单 (最小基线 + spec.Env), 不继承宿主环境。
//   - 墙钟超时 + ctx 取消, 到点对整个进程组击杀 (Linux: setpgid; 见 procattr_*.go)。
//   - stdout/stderr 字节上限截断。
//   - Linux 上若有 prlimit 则用其施加内存/CPU/进程数 RLIMIT; 以 root 运行时可按 Policy.RunUser 降权。
//
// 不提供: 网络命名空间隔离、根文件系统隔离、完整 capability 收缩。这些需 Docker 后端。
type ProcessExecutor struct{}

// NewProcessExecutor 创建进程后端。
func NewProcessExecutor() *ProcessExecutor { return &ProcessExecutor{} }

// Name 实现 Executor。
func (e *ProcessExecutor) Name() Backend { return BackendProcess }

// Available 进程后端总是可用。
func (e *ProcessExecutor) Available() bool { return true }

// Run 用默认策略执行 (实现 Executor; 一般经 Sandbox.Run 调用 runWithPolicy)。
func (e *ProcessExecutor) Run(ctx context.Context, spec Spec) (Result, error) {
	return e.runWithPolicy(ctx, spec, DefaultPolicy())
}

func (e *ProcessExecutor) runWithPolicy(ctx context.Context, spec Spec, policy Policy) (Result, error) {
	if strings.TrimSpace(spec.NetworkMode) != "" {
		// 网络层出口(vpn/tun2socks)需要共享容器 netns, 进程后端做不到。
		// fail-closed: 拒绝执行, 否则流量会从真实 IP 出去 = IP 泄露。
		return Result{}, fmt.Errorf("网络层出口(network_mode=%q)需要 Docker 后端, 进程后端无法共享容器 netns, 拒绝执行以防真实 IP 泄露", spec.NetworkMode)
	}
	if strings.TrimSpace(spec.Cmd) == "" {
		return Result{Backend: BackendProcess}, errors.New("sandbox: Spec.Cmd 为空")
	}
	timeout := policy.resolveTimeout(spec)
	maxOut := policy.resolveMaxOutput(spec)

	dir, cleanup, err := prepareWorkdir(spec)
	if err != nil {
		return Result{Backend: BackendProcess}, err
	}
	defer cleanup()

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// 组装命令: Linux 上有 prlimit 则用其施加 RLIMIT。
	name, args, warns := wrapWithLimits(spec.Cmd, spec.Args, policy)

	cmd := exec.CommandContext(runCtx, name, args...)
	cmd.Dir = dir
	cmd.Env = baseEnv(spec.Env)
	if spec.Stdin != "" {
		cmd.Stdin = strings.NewReader(spec.Stdin)
	}
	// capWriter 保证即使子进程疯狂输出, 内存占用也有上界, 并记录是否发生截断。
	outW := &capWriter{max: maxOut}
	errW := &capWriter{max: maxOut}
	cmd.Stdout = outW
	cmd.Stderr = errW

	// 进程组隔离 + 可选降权 (平台相关, 见 procattr_*.go)。
	applyProcAttr(cmd, policy)

	// 超时/取消时主动击杀整个进程组: 否则子孙进程 (如 sh 下的 sleep) 继承 stdout 管道,
	// 会让 cmd.Wait() 一直阻塞到子孙退出。WaitDelay 再兜一层底, 保证 Wait 能及时返回。
	cmd.Cancel = func() error {
		killProcessGroup(cmd)
		if cmd.Process != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
	cmd.WaitDelay = 2 * time.Second

	start := time.Now()
	runErr := cmd.Start()
	var res Result
	res.Backend = BackendProcess
	res.StartedAt = start
	res.Warnings = warns
	if runErr != nil {
		res.Duration = time.Since(start)
		res.Stderr = runErr.Error()
		return res, nil // 启动失败也作为结果(退出码保持 0 之外?)
	}

	waitErr := cmd.Wait()
	res.Duration = time.Since(start)

	// 到点/取消: 整组击杀 (CommandContext 只杀主进程, 子孙可能残留)。
	if runCtx.Err() == context.DeadlineExceeded {
		res.TimedOut = true
		killProcessGroup(cmd)
	} else if runCtx.Err() == context.Canceled {
		killProcessGroup(cmd)
	}

	res.Stdout = outW.String()
	res.Stderr = errW.String()
	res.Truncated = outW.truncated || errW.truncated

	res.ExitCode = exitCodeFrom(waitErr, res.TimedOut)
	return res, nil
}

// capWriter 是带上限的 Writer: 最多缓存 max 字节, 超出丢弃并置 truncated
// (不报错, 让进程继续跑完, 避免子进程因管道阻塞卡死)。并发写入由 exec 的单 goroutine 保证串行。
type capWriter struct {
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (w *capWriter) Write(p []byte) (int, error) {
	if w.max > 0 {
		room := w.max - w.buf.Len()
		if room <= 0 {
			w.truncated = true
			return len(p), nil
		}
		if len(p) > room {
			w.buf.Write(p[:room])
			w.truncated = true
			return len(p), nil
		}
	}
	return w.buf.Write(p)
}

// String 返回已缓存的输出。
func (w *capWriter) String() string { return w.buf.String() }

// exitCodeFrom 从 Wait 的 error 提炼退出码。超时固定返回 124 (与 timeout(1) 一致)。
func exitCodeFrom(err error, timedOut bool) int {
	if timedOut {
		return 124
	}
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ee.ExitCode() >= 0 {
			return ee.ExitCode()
		}
		return 137 // 被信号杀死
	}
	return -1
}

// wrapWithLimits 若 Linux 上存在 prlimit, 用它给命令套 RLIMIT (内存/CPU/进程数)。
// 其它平台或无 prlimit 时原样返回, 并给出告警。
func wrapWithLimits(cmd string, args []string, policy Policy) (string, []string, []string) {
	if !hasPrlimit() {
		var w []string
		if policy.MemoryBytes > 0 || policy.PidsLimit > 0 {
			w = append(w, "未找到 prlimit, 进程后端无法施加内存/进程数硬限制 (仅超时与输出上限生效)")
		}
		return cmd, args, w
	}
	pre := []string{}
	if policy.MemoryBytes > 0 {
		pre = append(pre, "--as="+strconv.FormatInt(policy.MemoryBytes, 10))
	}
	if policy.PidsLimit > 0 {
		pre = append(pre, "--nproc="+strconv.Itoa(policy.PidsLimit))
	}
	// CPU 配额无法用 prlimit 精确表达 (RLIMIT_CPU 是秒级 CPU 时间); 用超时兜底, 这里不加。
	if len(pre) == 0 {
		return cmd, args, nil
	}
	full := append(append([]string{}, pre...), append([]string{cmd}, args...)...)
	return "prlimit", full, nil
}
