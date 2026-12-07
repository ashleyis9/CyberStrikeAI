//go:build !linux

package trust

import "os/exec"

// applyShellProcAttr 非 Linux 平台不设进程组属性(保持跨平台可编译)。
func applyShellProcAttr(cmd *exec.Cmd) {}

// killShellGroup 非 Linux 平台直接杀主进程(由 Cancel 兜底)。
func killShellGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
