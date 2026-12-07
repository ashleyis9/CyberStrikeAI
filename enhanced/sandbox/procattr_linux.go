//go:build linux

package sandbox

import (
	"os/exec"
	"os/user"
	"strconv"
	"strings"
	"syscall"
)

// hasPrlimit 判断系统是否有 prlimit 可执行文件。
func hasPrlimit() bool {
	_, err := exec.LookPath("prlimit")
	return err == nil
}

// applyProcAttr 在 Linux 上设置进程组 (便于整组击杀), 并在以 root 运行时
// 按 Policy.RunUser 降权到非特权 uid:gid。
func applyProcAttr(cmd *exec.Cmd, policy Policy) {
	attr := &syscall.SysProcAttr{Setpgid: true}
	if syscall.Getuid() == 0 {
		if uid, gid, ok := parseUserGroup(policy.RunUser); ok {
			attr.Credential = &syscall.Credential{Uid: uid, Gid: gid, NoSetGroups: true}
		}
	}
	cmd.SysProcAttr = attr
}

// killProcessGroup 杀掉子进程所在的整个进程组。
func killProcessGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	// 负 PID = 向整个进程组发信号。CommandContext 已对主进程发过 Kill, 这里补发整组。
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}

// parseUserGroup 解析 "uid:gid" 或用户名; 返回数字 uid/gid。
func parseUserGroup(s string) (uint32, uint32, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, 0, false
	}
	if i := strings.IndexByte(s, ':'); i >= 0 {
		uid, e1 := strconv.ParseUint(s[:i], 10, 32)
		gid, e2 := strconv.ParseUint(s[i+1:], 10, 32)
		if e1 == nil && e2 == nil {
			return uint32(uid), uint32(gid), true
		}
		return 0, 0, false
	}
	// 纯数字 uid。
	if uid, err := strconv.ParseUint(s, 10, 32); err == nil {
		return uint32(uid), uint32(uid), true
	}
	// 用户名。
	if u, err := user.Lookup(s); err == nil {
		uid, e1 := strconv.ParseUint(u.Uid, 10, 32)
		gid, e2 := strconv.ParseUint(u.Gid, 10, 32)
		if e1 == nil && e2 == nil {
			return uint32(uid), uint32(gid), true
		}
	}
	return 0, 0, false
}
