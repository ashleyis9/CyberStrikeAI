package sandbox

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// prepareWorkdir 创建一个隔离的临时工作目录, 把 spec.Files 写进去。
// 返回工作目录绝对路径与清理函数。所有相对路径都被清洗, 禁止逃出工作目录。
func prepareWorkdir(spec Spec) (dir string, cleanup func(), err error) {
	dir, err = os.MkdirTemp("", "cs2k-sandbox-")
	if err != nil {
		return "", func() {}, fmt.Errorf("创建沙箱工作目录: %w", err)
	}
	cleanup = func() { _ = os.RemoveAll(dir) }

	if sub := strings.TrimSpace(spec.WorkdirName); sub != "" {
		clean, perr := safeJoin(dir, sub)
		if perr != nil {
			cleanup()
			return "", func() {}, perr
		}
		if err = os.MkdirAll(clean, 0o700); err != nil {
			cleanup()
			return "", func() {}, fmt.Errorf("创建子工作目录: %w", err)
		}
	}

	for rel, content := range spec.Files {
		target, perr := safeJoin(dir, rel)
		if perr != nil {
			cleanup()
			return "", func() {}, perr
		}
		if err = os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			cleanup()
			return "", func() {}, fmt.Errorf("创建文件父目录 %q: %w", rel, err)
		}
		if err = os.WriteFile(target, []byte(content), 0o600); err != nil {
			cleanup()
			return "", func() {}, fmt.Errorf("写入文件 %q: %w", rel, err)
		}
	}
	return dir, cleanup, nil
}

// safeJoin 把相对路径安全地拼到 base 下, 拒绝绝对路径与逃逸 (..)。
func safeJoin(base, rel string) (string, error) {
	if filepath.IsAbs(rel) {
		return "", fmt.Errorf("文件路径不能为绝对路径: %q", rel)
	}
	clean := filepath.Clean(filepath.Join(base, rel))
	// 确保结果仍在 base 之内。
	baseAbs, err := filepath.Abs(base)
	if err != nil {
		return "", err
	}
	rel2, err := filepath.Rel(baseAbs, clean)
	if err != nil || rel2 == ".." || strings.HasPrefix(rel2, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("文件路径逃出工作目录: %q", rel)
	}
	return clean, nil
}

// baseEnv 返回一个最小且安全的环境变量基线 (不继承宿主环境), 再叠加 spec.Env。
func baseEnv(extra []string) []string {
	env := []string{
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"HOME=/tmp",
		"LANG=C.UTF-8",
	}
	// 过滤 extra: 必须形如 KEY=VALUE。
	for _, e := range extra {
		if strings.Contains(e, "=") && !strings.HasPrefix(e, "=") {
			env = append(env, e)
		}
	}
	return env
}
