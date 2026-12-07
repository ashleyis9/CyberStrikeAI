package execroute

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// TrustResult 是一次 trust 指令下发后的结果(节点执行后的最新状态)。
type TrustResult struct {
	Device    string `json:"device"`
	Action    string `json:"action"`
	Trusted   bool   `json:"trusted"`
	Eligible  bool   `json:"eligible"`
	Since     int64  `json:"since,omitempty"`
	ExpiresAt int64  `json:"expires_at,omitempty"`
	Actor     string `json:"actor,omitempty"`
	Session   string `json:"session,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// trustAdminResponse 是 relay admin POST /trust 的返回。
type trustAdminResponse struct {
	OK    bool       `json:"ok"`
	Error string     `json:"error"`
	State *trustWire `json:"state"`
}

// sendTrust 向 relay admin 下发一条 trust 指令并等待应答。
func (r *registry) sendTrust(ctx context.Context, node, action, actor, session string, ttlSeconds int) (*trustWire, error) {
	if r.adminURL == "" {
		return nil, fmt.Errorf("未配置 relay admin 地址, 无法下发 trust 指令")
	}
	payload, _ := json.Marshal(map[string]any{
		"node":        node,
		"action":      action,
		"actor":       actor,
		"session":     session,
		"ttl_seconds": ttlSeconds,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.adminURL+"/trust", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("连接 relay admin 失败: %w", err)
	}
	defer resp.Body.Close()
	var out trustAdminResponse
	if derr := json.NewDecoder(resp.Body).Decode(&out); derr != nil {
		return nil, fmt.Errorf("解析 relay 应答失败(HTTP %d): %w", resp.StatusCode, derr)
	}
	if !out.OK {
		msg := out.Error
		if msg == "" {
			msg = fmt.Sprintf("relay 返回 HTTP %d", resp.StatusCode)
		}
		return out.State, fmt.Errorf("%s", msg)
	}
	return out.State, nil
}

// Trust 下发一条逐主机 trust 指令(由 HTTP 层在用户经对话指令发起时调用; HITL)。
// device 必须是一个节点编号(不是 vps/auto)。actor/session 用于审计归属。
func (r *Router) Trust(ctx context.Context, device, action, actor, session string, ttlSeconds int) (TrustResult, error) {
	device = strings.TrimSpace(device)
	action = strings.ToLower(strings.TrimSpace(action))
	if device == "" || device == "vps" || device == "auto" {
		return TrustResult{}, fmt.Errorf("trust 只能作用于具体执行节点, 不能是 %q", device)
	}
	if action != "on" && action != "off" {
		return TrustResult{}, fmt.Errorf("action 需为 on|off, 收到 %q", action)
	}
	st, err := r.reg.sendTrust(ctx, device, action, actor, session, ttlSeconds)
	res := TrustResult{Device: device, Action: action}
	if st != nil {
		res.Trusted = st.Trusted
		res.Eligible = st.Eligible
		res.Since = st.Since
		res.ExpiresAt = st.ExpiresAt
		res.Actor = st.Actor
		res.Session = st.Session
		res.Reason = st.Reason
	}
	// VPS 侧审计: 不论成败都记一条(谁/哪会话/何时/结果)。
	r.auditTrust(trustAuditEntry{
		Time: time.Now(), Device: device, Action: action,
		Actor: actor, Session: session, TTLSeconds: ttlSeconds,
		Trusted: res.Trusted, OK: err == nil,
		Error: errString(err),
	})
	if err != nil {
		return res, err
	}
	// 成功后主动失效注册表缓存, 让后续列表立刻反映新 trust 状态。
	r.reg.invalidate()
	return res, nil
}

// --- VPS 侧 trust 审计(JSONL) ---

type trustAuditEntry struct {
	Time       time.Time `json:"time"`
	Device     string    `json:"device"`
	Action     string    `json:"action"`
	Actor      string    `json:"actor,omitempty"`
	Session    string    `json:"session,omitempty"`
	TTLSeconds int       `json:"ttl_seconds,omitempty"`
	Trusted    bool      `json:"trusted"`
	OK         bool      `json:"ok"`
	Error      string    `json:"error,omitempty"`
}

type trustAuditor struct {
	mu   sync.Mutex
	path string
}

func newTrustAuditor(path string) *trustAuditor { return &trustAuditor{path: path} }

func (r *Router) auditTrust(e trustAuditEntry) {
	if r.trustAudit == nil {
		return
	}
	r.trustAudit.log(e)
}

func (a *trustAuditor) log(e trustAuditEntry) {
	if a == nil || a.path == "" {
		return
	}
	b, err := json.Marshal(e)
	if err != nil {
		return
	}
	b = append(b, '\n')
	a.mu.Lock()
	defer a.mu.Unlock()
	if dir := filepath.Dir(a.path); dir != "" && dir != "." {
		_ = os.MkdirAll(dir, 0o755)
	}
	f, ferr := os.OpenFile(a.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if ferr != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(b)
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
