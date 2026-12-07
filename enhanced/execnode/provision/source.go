package provision

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
)

// source 解析后的来源。
type source struct {
	scheme string // apt | go | docker | url
	rest   string // scheme 后的部分
}

// parseSource 解析 "scheme:rest" 形式的来源, 只认白名单 scheme。
func parseSource(raw string) (source, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return source{}, fmt.Errorf("缺少 source(无法自动安装)")
	}
	if raw == "docker" {
		return source{scheme: "docker"}, nil
	}
	idx := strings.Index(raw, ":")
	if idx <= 0 {
		return source{}, fmt.Errorf("source 格式应为 scheme:rest, 得到 %q", raw)
	}
	sch := raw[:idx]
	rest := raw[idx+1:]
	switch sch {
	case "apt", "go", "url", "docker":
		return source{scheme: sch, rest: rest}, nil
	default:
		return source{}, fmt.Errorf("不认可的来源 scheme %q(只允许 apt/go/docker/url)", sch)
	}
}

// installApt 用 apt-get 安装(给了 version 则锁版本)。需要 root/无交互环境。
func (p *Provisioner) installApt(ctx context.Context, pkg, version string) error {
	pkg = strings.TrimSpace(pkg)
	if pkg == "" {
		return fmt.Errorf("apt 源缺少包名")
	}
	if strings.ContainsAny(pkg, " \t;|&$`") {
		return fmt.Errorf("apt 包名非法: %q", pkg)
	}
	target := pkg
	if v := strings.TrimSpace(version); v != "" {
		target = pkg + "=" + v // 锁版本
	}
	cmd := exec.CommandContext(ctx, "apt-get", "install", "-y", "--no-install-recommends", target)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("apt 安装 %q 失败: %v: %s", target, err, trim(out))
	}
	return nil
}

// installGo 用 go install 安装, **必须锁版本**(module@vX)。
func (p *Provisioner) installGo(ctx context.Context, module string) error {
	module = strings.TrimSpace(module)
	if module == "" {
		return fmt.Errorf("go 源缺少 module")
	}
	if !strings.Contains(module, "@") {
		return fmt.Errorf("go 源必须锁版本(module@vX.Y.Z), 得到 %q", module)
	}
	ver := module[strings.LastIndex(module, "@")+1:]
	if ver == "" || ver == "latest" {
		return fmt.Errorf("go 源不允许 @latest/空版本, 必须锁具体版本: %q", module)
	}
	if strings.ContainsAny(module, " \t;|&$`") {
		return fmt.Errorf("go module 非法: %q", module)
	}
	cmd := exec.CommandContext(ctx, "go", "install", module)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("go install %q 失败: %v: %s", module, err, trim(out))
	}
	return nil
}

func trim(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 500 {
		return s[:500] + "…"
	}
	return s
}
