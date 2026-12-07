package egress

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// fetchRotatingProxy 访问"提取URL"拿一条新代理, 规整成代理 URL。
func fetchRotatingProxy(ctx context.Context, rc RotatingConfig) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, rc.RefreshURL, nil)
	if err != nil {
		return "", err
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("提取代理失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("提取代理返回 %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return "", err
	}
	raw, err := parseRotatingBody(string(body), rc)
	if err != nil {
		return "", err
	}
	return normalizeProxyURL(raw, rc.Scheme)
}

func parseRotatingBody(body string, rc RotatingConfig) (string, error) {
	switch strings.ToLower(strings.TrimSpace(rc.RefreshFormat)) {
	case "", "line":
		// 取第一行非空。
		for _, line := range strings.Split(body, "\n") {
			line = strings.TrimSpace(line)
			if line != "" {
				return line, nil
			}
		}
		return "", fmt.Errorf("提取代理返回空")
	case "json":
		var obj any
		if err := json.Unmarshal([]byte(body), &obj); err != nil {
			return "", fmt.Errorf("提取代理 JSON 解析失败: %w", err)
		}
		v := digJSON(obj, rc.JSONField)
		if v == "" {
			return "", fmt.Errorf("提取代理 JSON 字段 %q 为空", rc.JSONField)
		}
		return v, nil
	default:
		return "", fmt.Errorf("不支持的 refresh_format: %q", rc.RefreshFormat)
	}
}

// digJSON 按点路径 (a.b.c) 取字符串字段; 空路径取整体字符串。
func digJSON(obj any, path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		if s, ok := obj.(string); ok {
			return s
		}
		return ""
	}
	cur := obj
	for _, key := range strings.Split(path, ".") {
		mm, ok := cur.(map[string]any)
		if !ok {
			return ""
		}
		cur = mm[key]
	}
	switch v := cur.(type) {
	case string:
		return v
	case float64:
		return fmt.Sprintf("%v", v)
	default:
		return ""
	}
}

// normalizeProxyURL 把裸 ip:port 包成带 scheme 的 URL; 已有 scheme 的原样返回。
func normalizeProxyURL(raw, scheme string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("空代理")
	}
	if strings.Contains(raw, "://") {
		if _, err := url.Parse(raw); err != nil {
			return "", fmt.Errorf("代理 URL 非法: %w", err)
		}
		return raw, nil
	}
	if scheme == "" {
		scheme = "http"
	}
	full := scheme + "://" + raw
	if _, err := url.Parse(full); err != nil {
		return "", fmt.Errorf("代理地址非法: %w", err)
	}
	return full, nil
}
