//go:build !linux

package sandbox

import "os/exec"

// 非 Linux 平台: 进程后端仅提供超时与输出上限, 不做进程组/降权/RLIMIT。
// (生产部署按方案在 Linux 上运行; 这里保证 go build ./... 跨平台可过。)

func hasPrlimit() bool { return false }

func applyProcAttr(cmd *exec.Cmd, policy Policy) {}

func killProcessGroup(cmd *exec.Cmd) {
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
