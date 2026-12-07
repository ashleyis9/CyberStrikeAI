package trust

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"runtime"
	"time"
)

// ShellConfig 配置 trusted 模式下的裸 shell 工具(仅节点被 trust 时可调用)。
type ShellConfig struct {
	// Enabled 是否暴露裸 shell 工具。nil=默认 true。即使 true, 也只有 trusted 时才真正执行。
	Enabled *bool `yaml:"enabled,omitempty"`
	// Name 工具名(节点命名空间下)。默认 "shell"。
	Name string `yaml:"name,omitempty"`
	// Command 执行一条命令行时的前缀 argv; 命令文本作为最后一个参数追加。
	// 默认: 类 Unix = ["/bin/sh","-c"]; Windows = ["cmd","/c"]。
	Command []string `yaml:"command,omitempty"`
	// WorkDir 命令的工作目录。空=runner 进程当前目录(= 全主机视角, 非沙箱临时目录)。
	WorkDir string `yaml:"work_dir,omitempty"`
	// TimeoutSeconds 单条命令墙钟超时。默认 600s。
	TimeoutSeconds int `yaml:"timeout_seconds,omitempty"`
	// MaxOutputBytes stdout/stderr 各自上限。默认 1MiB。
	MaxOutputBytes int `yaml:"max_output_bytes,omitempty"`
}

func (s ShellConfig) enabled() bool {
	if s.Enabled == nil {
		return true
	}
	return *s.Enabled
}

func (s ShellConfig) toolName() string {
	if s.Name != "" {
		return s.Name
	}
	return "shell"
}

func (s ShellConfig) prefix() []string {
	if len(s.Command) > 0 {
		return s.Command
	}
	if runtime.GOOS == "windows" {
		return []string{"cmd", "/c"}
	}
	return []string{"/bin/sh", "-c"}
}

func (s ShellConfig) timeout() time.Duration {
	if s.TimeoutSeconds > 0 {
		return time.Duration(s.TimeoutSeconds) * time.Second
	}
	return 10 * time.Minute
}

func (s ShellConfig) maxOutput() int {
	if s.MaxOutputBytes > 0 {
		return s.MaxOutputBytes
	}
	return 1 << 20 // 1 MiB
}

// ShellResult 是一次 trusted 裸命令执行的结果。
type ShellResult struct {
	ExitCode  int
	Stdout    string
	Stderr    string
	TimedOut  bool
	Truncated bool
	Duration  time.Duration
}

// ShellEnabled 返回是否暴露裸 shell 工具。
func (m *Manager) ShellEnabled() bool { return m.cfg.Shell.enabled() }

// ShellToolName 返回裸 shell 工具名。
func (m *Manager) ShellToolName() string { return m.cfg.Shell.toolName() }

// RunShell 在 trusted 模式下执行一条裸命令(全主机权限: 继承宿主全部环境 + 真实工作目录)。
// 调用方必须先确认 Trusted()==true; 这里再次兜底检查, 非 trusted 直接拒绝。
// extraEnv 为 KEY=VALUE 形式(如出口代理), 追加在继承环境之后。
func (m *Manager) RunShell(ctx context.Context, command string, extraEnv []string) (ShellResult, bool) {
	if !m.Trusted() {
		return ShellResult{}, false // 锁死模式, 拒绝(调用方据此回错)
	}
	sc := m.cfg.Shell
	argv := append(append([]string{}, sc.prefix()...), command)

	timeout := sc.timeout()
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, argv[0], argv[1:]...)
	if sc.WorkDir != "" {
		cmd.Dir = sc.WorkDir
	}
	// trusted = 全权限: 继承宿主完整环境(与锁死沙箱刻意相反), 再叠加出口代理 env。
	cmd.Env = append(os.Environ(), extraEnv...)

	maxOut := sc.maxOutput()
	outW := &capBuf{max: maxOut}
	errW := &capBuf{max: maxOut}
	cmd.Stdout = outW
	cmd.Stderr = errW

	// 整进程组击杀(平台相关), 防子孙进程残留卡住 Wait。
	applyShellProcAttr(cmd)
	cmd.Cancel = func() error {
		killShellGroup(cmd)
		if cmd.Process != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
	cmd.WaitDelay = 2 * time.Second

	start := time.Now()
	var res ShellResult
	if err := cmd.Start(); err != nil {
		res.Stderr = err.Error()
		res.ExitCode = -1
		res.Duration = time.Since(start)
		return res, true
	}
	waitErr := cmd.Wait()
	res.Duration = time.Since(start)
	if runCtx.Err() == context.DeadlineExceeded {
		res.TimedOut = true
		killShellGroup(cmd)
	}
	res.Stdout = outW.String()
	res.Stderr = errW.String()
	res.Truncated = outW.truncated || errW.truncated
	res.ExitCode = shellExitCode(waitErr, res.TimedOut)
	return res, true
}

// capBuf 带上限缓冲(超出丢弃并标记), 避免失控输出撑爆内存。
type capBuf struct {
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (w *capBuf) Write(p []byte) (int, error) {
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

func (w *capBuf) String() string { return w.buf.String() }

func shellExitCode(err error, timedOut bool) int {
	if timedOut {
		return 124
	}
	if err == nil {
		return 0
	}
	if ee, ok := err.(*exec.ExitError); ok {
		if c := ee.ExitCode(); c >= 0 {
			return c
		}
	}
	return 1
}
