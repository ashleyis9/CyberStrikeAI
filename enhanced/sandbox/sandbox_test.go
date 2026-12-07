package sandbox

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"
)

// 进程后端可用性恒真。
func TestProcessBackendAvailable(t *testing.T) {
	if !NewProcessExecutor().Available() {
		t.Fatal("进程后端应始终可用")
	}
}

// 基本执行: echo 出正确 stdout 与退出码 0。Windows 用不同命令, 这里只在类 Unix 跑。
func TestProcessRunEcho(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("类 Unix 专用")
	}
	s := New(DefaultPolicy())
	s.SetPolicy(Policy{PreferProcess: true, AllowProcessFallback: true, DefaultTimeout: 10 * time.Second, DefaultMaxOutputBytes: 1 << 20})
	res, err := s.Run(context.Background(), Spec{Cmd: "sh", Args: []string{"-c", "printf hello"}})
	if err != nil {
		t.Fatalf("Run 出错: %v", err)
	}
	if res.ExitCode != 0 || !strings.Contains(res.Stdout, "hello") {
		t.Fatalf("期望 exit0+hello, 得 exit=%d out=%q err=%q", res.ExitCode, res.Stdout, res.Stderr)
	}
	if res.Backend != BackendProcess {
		t.Fatalf("期望进程后端, 得 %s", res.Backend)
	}
}

// 非零退出码如实透传, 且不作为 Go error。
func TestProcessNonZeroExit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("类 Unix 专用")
	}
	s := New(Policy{PreferProcess: true, AllowProcessFallback: true, DefaultTimeout: 10 * time.Second, DefaultMaxOutputBytes: 1 << 16})
	res, err := s.Run(context.Background(), Spec{Cmd: "sh", Args: []string{"-c", "exit 7"}})
	if err != nil {
		t.Fatalf("沙箱本身不应报错: %v", err)
	}
	if res.ExitCode != 7 {
		t.Fatalf("期望退出码 7, 得 %d", res.ExitCode)
	}
}

// 超时: sleep 超过超时, 应标记 TimedOut 且退出码 124。
func TestProcessTimeout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("类 Unix 专用")
	}
	s := New(Policy{PreferProcess: true, AllowProcessFallback: true, DefaultTimeout: 300 * time.Millisecond, DefaultMaxOutputBytes: 1 << 16})
	start := time.Now()
	res, err := s.Run(context.Background(), Spec{Cmd: "sh", Args: []string{"-c", "sleep 5"}})
	if err != nil {
		t.Fatalf("不应报错: %v", err)
	}
	if !res.TimedOut || res.ExitCode != 124 {
		t.Fatalf("期望超时(124), 得 timedOut=%v exit=%d", res.TimedOut, res.ExitCode)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("超时未及时生效, 耗时 %s", time.Since(start))
	}
}

// 输出上限: 大量输出被截断并标记。
func TestProcessOutputTruncation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("类 Unix 专用")
	}
	s := New(Policy{PreferProcess: true, AllowProcessFallback: true, DefaultTimeout: 10 * time.Second, DefaultMaxOutputBytes: 100})
	res, err := s.Run(context.Background(), Spec{Cmd: "sh", Args: []string{"-c", "head -c 100000 /dev/zero | tr '\\0' 'A'"}})
	if err != nil {
		t.Fatalf("不应报错: %v", err)
	}
	if !res.Truncated || len(res.Stdout) > 100 {
		t.Fatalf("期望截断到<=100, 得 truncated=%v len=%d", res.Truncated, len(res.Stdout))
	}
}

// 文件投喂 + 执行脚本。
func TestProcessWithFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("类 Unix 专用")
	}
	s := New(Policy{PreferProcess: true, AllowProcessFallback: true, DefaultTimeout: 10 * time.Second, DefaultMaxOutputBytes: 1 << 16})
	res, err := s.Run(context.Background(), Spec{
		Cmd:   "sh",
		Args:  []string{"run.sh"},
		Files: map[string]string{"run.sh": "echo from-file"},
	})
	if err != nil {
		t.Fatalf("不应报错: %v", err)
	}
	if !strings.Contains(res.Stdout, "from-file") {
		t.Fatalf("期望脚本输出, 得 %q (err=%q)", res.Stdout, res.Stderr)
	}
}

// 环境变量白名单: 宿主变量不泄漏, spec.Env 透传。
func TestProcessEnvAllowlist(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("类 Unix 专用")
	}
	t.Setenv("CS2K_SECRET_SHOULD_NOT_LEAK", "leaked")
	s := New(Policy{PreferProcess: true, AllowProcessFallback: true, DefaultTimeout: 10 * time.Second, DefaultMaxOutputBytes: 1 << 16})
	res, _ := s.Run(context.Background(), Spec{
		Cmd:  "sh",
		Args: []string{"-c", "echo S=$CS2K_SECRET_SHOULD_NOT_LEAK A=$ALLOWED"},
		Env:  []string{"ALLOWED=yes"},
	})
	if strings.Contains(res.Stdout, "leaked") {
		t.Fatalf("宿主环境变量泄漏进沙箱: %q", res.Stdout)
	}
	if !strings.Contains(res.Stdout, "A=yes") {
		t.Fatalf("spec.Env 未透传: %q", res.Stdout)
	}
}

// 谨慎档禁止回退: Docker 不可用时应返回 ErrNoBackend。
func TestCautiousNoFallback(t *testing.T) {
	p := PolicyForGear("cautious")
	if p.AllowProcessFallback {
		t.Fatal("谨慎档应禁止进程回退")
	}
	s := New(p)
	if s.docker.Available() {
		t.Skip("此环境 Docker 可用, 跳过'无回退'用例")
	}
	_, err := s.Run(context.Background(), Spec{Cmd: "sh", Args: []string{"-c", "echo hi"}})
	if err == nil {
		t.Fatal("谨慎档 + 无 Docker 应报错 ErrNoBackend")
	}
}

// safeJoin: 拒绝逃逸与绝对路径。
func TestSafeJoinRejectsEscape(t *testing.T) {
	base := t.TempDir()
	if _, err := safeJoin(base, "../evil"); err == nil {
		t.Fatal("应拒绝 ../evil")
	}
	if _, err := safeJoin(base, "/etc/passwd"); err == nil {
		t.Fatal("应拒绝绝对路径")
	}
	if _, err := safeJoin(base, "sub/ok.txt"); err != nil {
		t.Fatalf("正常相对路径不应被拒: %v", err)
	}
}

// 档位策略: 谨慎更紧, 激进更松, 且谨慎默认断网。
func TestPolicyForGear(t *testing.T) {
	ag, st, ca := PolicyForGear("aggressive"), PolicyForGear("standard"), PolicyForGear("cautious")
	if !(ca.MemoryBytes < st.MemoryBytes && st.MemoryBytes < ag.MemoryBytes) {
		t.Fatal("内存上限应 谨慎<标准<激进")
	}
	if ca.AllowNetwork || !ag.AllowNetwork {
		t.Fatal("谨慎应断网, 激进应可联网")
	}
}

// networkEnabled: 需档位总闸与单次申请同时为真。
func TestNetworkGate(t *testing.T) {
	p := DefaultPolicy() // AllowNetwork=false
	if p.networkEnabled(Spec{Network: true}) {
		t.Fatal("档位断网时单次申请不应放开")
	}
	p.AllowNetwork = true
	if p.networkEnabled(Spec{Network: false}) {
		t.Fatal("未单次申请不应放开")
	}
	if !p.networkEnabled(Spec{Network: true}) {
		t.Fatal("两者皆真应放开")
	}
}

// 空命令报错。
func TestEmptyCmd(t *testing.T) {
	s := New(Policy{PreferProcess: true, AllowProcessFallback: true})
	if _, err := s.Run(context.Background(), Spec{}); err == nil {
		t.Fatal("空 Cmd 应报错")
	}
}

func TestProcessBackendRefusesNetworkMode(t *testing.T) {
	// 进程后端遇到网络层出口(network_mode)必须 fail-closed 拒绝, 防真实 IP 泄露。
	pol := DefaultPolicy()
	pol.PreferProcess = true
	pol.AllowProcessFallback = true
	pol.AllowNetwork = true
	sb := New(pol)
	_, err := sb.Run(context.Background(), Spec{Cmd: "echo", Args: []string{"hi"}, NetworkMode: "container:cs2k-vpn"})
	if err == nil {
		t.Fatal("进程后端遇到 network_mode 应拒绝执行")
	}
}
