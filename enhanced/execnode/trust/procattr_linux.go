//go:build linux

package trust

import (
	"os/exec"
	"syscall"
)

// applyShellProcAttr 让命令在独立进程组里跑, 便于整组击杀。
func applyShellProcAttr(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

// killShellGroup 向整个进程组发 SIGKILL。
func killShellGroup(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}
