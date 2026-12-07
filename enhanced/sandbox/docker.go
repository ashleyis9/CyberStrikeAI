package sandbox

import (
	"context"
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DockerExecutor 是容器后端 (首选强隔离)。用 `docker run` 以收紧的安全参数跑命令:
//   - --network none            默认断网 (放开需档位总闸 + 单次申请)
//   - --read-only + tmpfs       只读根文件系统, 仅工作目录可写
//   - --cap-drop ALL            丢弃所有 Linux capability
//   - --security-opt no-new-privileges
//   - --user <nobody>           非 root 运行
//   - --memory/--cpus/--pids-limit  资源上限
//   - --rm                      退出即删
//
// 工作目录以 bind mount 挂进容器 /work 并设为 cwd。
type DockerExecutor struct {
	once      sync.Once
	available bool
	bin       string
}

// NewDockerExecutor 创建容器后端 (惰性探测 docker)。
func NewDockerExecutor() *DockerExecutor { return &DockerExecutor{} }

// Name 实现 Executor。
func (e *DockerExecutor) Name() Backend { return BackendDocker }

// Available 探测 docker 是否就绪 (存在且 `docker info` 可用)。结果缓存一次。
func (e *DockerExecutor) Available() bool {
	e.once.Do(func() {
		bin, err := exec.LookPath("docker")
		if err != nil {
			return
		}
		e.bin = bin
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		// `docker info` 能连上守护进程才算真可用 (仅有客户端不够)。
		if err := exec.CommandContext(ctx, bin, "info", "--format", "{{.ServerVersion}}").Run(); err == nil {
			e.available = true
		}
	})
	return e.available
}

// Run 用默认策略执行 (实现 Executor)。
func (e *DockerExecutor) Run(ctx context.Context, spec Spec) (Result, error) {
	return e.runWithPolicy(ctx, spec, DefaultPolicy())
}

func (e *DockerExecutor) runWithPolicy(ctx context.Context, spec Spec, policy Policy) (Result, error) {
	if !e.Available() {
		return Result{Backend: BackendDocker}, errors.New("sandbox: Docker 不可用")
	}
	if strings.TrimSpace(spec.Cmd) == "" {
		return Result{Backend: BackendDocker}, errors.New("sandbox: Spec.Cmd 为空")
	}
	timeout := policy.resolveTimeout(spec)
	maxOut := policy.resolveMaxOutput(spec)

	dir, cleanup, err := prepareWorkdir(spec)
	if err != nil {
		return Result{Backend: BackendDocker}, err
	}
	defer cleanup()

	image := strings.TrimSpace(spec.Image)
	if image == "" {
		image = policy.DefaultImage
	}
	user := strings.TrimSpace(policy.RunUser)
	if user == "" {
		user = "65534:65534"
	}

	dockerArgs := []string{
		"run", "--rm", "-i",
		"--read-only",
		"--tmpfs", "/tmp:rw,noexec,nosuid,size=64m",
		"--cap-drop", "ALL",
		"--security-opt", "no-new-privileges",
		"--user", user,
		"-v", dir + ":/work:rw",
		"-w", "/work",
	}
	if strings.TrimSpace(spec.NetworkMode) != "" {
		// 网络层出口: 共享 sidecar 的 netns (VPN/tun2socks 整机出口)。
		dockerArgs = append(dockerArgs, "--network", spec.NetworkMode)
	} else if policy.networkEnabled(spec) {
		dockerArgs = append(dockerArgs, "--network", "bridge")
	} else {
		dockerArgs = append(dockerArgs, "--network", "none")
	}
	if policy.MemoryBytes > 0 {
		dockerArgs = append(dockerArgs, "--memory", strconv.FormatInt(policy.MemoryBytes, 10), "--memory-swap", strconv.FormatInt(policy.MemoryBytes, 10))
	}
	if policy.CPUs > 0 {
		dockerArgs = append(dockerArgs, "--cpus", strconv.FormatFloat(policy.CPUs, 'f', 2, 64))
	}
	if policy.PidsLimit > 0 {
		dockerArgs = append(dockerArgs, "--pids-limit", strconv.Itoa(policy.PidsLimit))
	}
	for _, kv := range baseEnv(spec.Env) {
		dockerArgs = append(dockerArgs, "-e", kv)
	}
	dockerArgs = append(dockerArgs, image, spec.Cmd)
	dockerArgs = append(dockerArgs, spec.Args...)

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, e.bin, dockerArgs...)
	if spec.Stdin != "" {
		cmd.Stdin = strings.NewReader(spec.Stdin)
	}
	outW := &capWriter{max: maxOut}
	errW := &capWriter{max: maxOut}
	cmd.Stdout = outW
	cmd.Stderr = errW
	// 超时时击杀 docker 客户端进程组; `docker run --rm` 会随之清理容器。
	cmd.Cancel = func() error {
		killProcessGroup(cmd)
		if cmd.Process != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
	cmd.WaitDelay = 3 * time.Second
	applyProcAttr(cmd, policy)

	start := time.Now()
	waitErr := cmd.Run()

	res := Result{Backend: BackendDocker, StartedAt: start, Duration: time.Since(start)}
	if runCtx.Err() == context.DeadlineExceeded {
		res.TimedOut = true
	}
	res.Stdout, res.Stderr = outW.String(), errW.String()
	res.Truncated = outW.truncated || errW.truncated
	res.ExitCode = exitCodeFrom(waitErr, res.TimedOut)
	return res, nil
}
