package provision

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"cyberstrike-ai/enhanced/execnode/toolspec"
)

// installURL 从 url 源下载二进制并安装, 供应链 fail-closed:
//   - 必须有 sha256 校验和(toolspec.Tool.Checksum, 形如 sha256:abc...)。
//   - 下载主机必须在 TrustedURLHosts 白名单内。
//   - 下载后校验 sha256 一致才落地; 不一致直接删掉报错。
func (p *Provisioner) installURL(ctx context.Context, rawURL string, t toolspec.Tool) error {
	rawURL = strings.TrimSpace(rawURL)
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" {
		return fmt.Errorf("url 源必须是 https 合法 URL: %q", rawURL)
	}
	// 可信主机白名单(fail-closed: 白名单空或不含该主机一律拒绝)。
	if !hostAllowed(u.Hostname(), p.cfg.TrustedURLHosts) {
		return fmt.Errorf("url 源主机 %q 不在可信主机白名单内(provision.trusted_url_hosts), 拒绝下载", u.Hostname())
	}
	// 必须有 sha256 校验和。
	want, err := parseSHA256(t.Checksum)
	if err != nil {
		return fmt.Errorf("工具 %q 的 url 源必须配 checksum(sha256:...): %w", t.Name, err)
	}

	// 下载到临时文件。
	data, err := download(ctx, rawURL)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	got := hex.EncodeToString(sum[:])
	if got != want {
		return fmt.Errorf("工具 %q 校验和不一致(期望 %s 实得 %s), 拒绝安装", t.Name, want, got)
	}

	// 落地到 InstallDir/<cmd>, 置可执行。
	if err := os.MkdirAll(p.cfg.InstallDir, 0o755); err != nil {
		return err
	}
	base := t.Cmd
	if strings.ContainsAny(base, `/\`) {
		base = filepath.Base(base)
	}
	dst := filepath.Join(p.cfg.InstallDir, base)
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, data, 0o755); err != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func download(ctx context.Context, rawURL string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 5 * time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("下载失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("下载返回 %d", resp.StatusCode)
	}
	// 上限 512MiB, 防恶意超大响应。
	data, err := io.ReadAll(io.LimitReader(resp.Body, 512<<20))
	if err != nil {
		return nil, err
	}
	return data, nil
}

func hostAllowed(host string, allow []string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return false
	}
	for _, a := range allow {
		if strings.ToLower(strings.TrimSpace(a)) == host {
			return true
		}
	}
	return false
}

// parseSHA256 解析 "sha256:<hex>" 校验和。
func parseSHA256(raw string) (string, error) {
	raw = strings.TrimSpace(strings.ToLower(raw))
	if raw == "" {
		return "", fmt.Errorf("缺少校验和")
	}
	if !strings.HasPrefix(raw, "sha256:") {
		return "", fmt.Errorf("校验和必须以 sha256: 开头")
	}
	h := strings.TrimPrefix(raw, "sha256:")
	if len(h) != 64 {
		return "", fmt.Errorf("sha256 长度应为 64 位十六进制")
	}
	if _, err := hex.DecodeString(h); err != nil {
		return "", fmt.Errorf("sha256 非法十六进制")
	}
	return h, nil
}
