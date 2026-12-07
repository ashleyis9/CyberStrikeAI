package execroute

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// nodeWire 是 relay admin API /nodes 返回的节点结构(与 tunnel.NodeInfo 的 JSON 对齐,
// 这里独立定义以免 server 二进制依赖 execnode/tunnel/yamux)。
type nodeWire struct {
	Name          string     `json:"name"`
	Fingerprint   string     `json:"fingerprint"`
	OS            string     `json:"os"`
	Arch          string     `json:"arch"`
	Hostname      string     `json:"hostname"`
	Version       string     `json:"version"`
	Tools         []string   `json:"tools"`
	Egress        string     `json:"egress"`
	TrustEligible bool       `json:"trust_eligible"`
	Trust         *trustWire `json:"trust"`
	LastSeen      time.Time  `json:"last_seen"`
}

// trustWire 与 tunnel.TrustState 的 JSON 对齐(时间戳为 unix 毫秒)。
type trustWire struct {
	Trusted   bool   `json:"trusted"`
	Eligible  bool   `json:"eligible"`
	Since     int64  `json:"since"`
	ExpiresAt int64  `json:"expires_at"`
	Actor     string `json:"actor"`
	Session   string `json:"session"`
	Reason    string `json:"reason"`
}

type nodesResponse struct {
	Nodes []nodeWire `json:"nodes"`
}

// registry 从 relay loopback admin API 拉在线节点, 带短 TTL 缓存避免频繁打。
type registry struct {
	adminURL string
	client   *http.Client

	mu       sync.Mutex
	cache    map[string]nodeWire
	cachedAt time.Time
	cacheTTL time.Duration
}

func newRegistry(adminURL string) *registry {
	return &registry{
		adminURL: adminURL,
		client:   &http.Client{Timeout: 3 * time.Second},
		cacheTTL: 5 * time.Second,
	}
}

// fetch 返回在线节点(名 -> 信息)。relay 不可达时返回空(优雅降级), 并复用上次缓存一小会。
func (r *registry) fetch(ctx context.Context) map[string]nodeWire {
	if r.adminURL == "" {
		return map[string]nodeWire{}
	}
	r.mu.Lock()
	if r.cache != nil && time.Since(r.cachedAt) < r.cacheTTL {
		out := r.cache
		r.mu.Unlock()
		return out
	}
	r.mu.Unlock()

	nodes, err := r.doFetch(ctx)
	r.mu.Lock()
	defer r.mu.Unlock()
	if err != nil {
		// 拉取失败: 短时间内复用旧缓存, 太旧则视为无节点。
		if r.cache != nil && time.Since(r.cachedAt) < 30*time.Second {
			return r.cache
		}
		return map[string]nodeWire{}
	}
	r.cache = nodes
	r.cachedAt = time.Now()
	return nodes
}

// invalidate 使缓存立即失效, 下次 fetch 强制回源(trust 变更后调用)。
func (r *registry) invalidate() {
	r.mu.Lock()
	r.cachedAt = time.Time{}
	r.mu.Unlock()
}

func (r *registry) doFetch(ctx context.Context) (map[string]nodeWire, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.adminURL+"/nodes", nil)
	if err != nil {
		return nil, err
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("relay admin 返回 %d", resp.StatusCode)
	}
	var out nodesResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	m := make(map[string]nodeWire, len(out.Nodes))
	for _, n := range out.Nodes {
		m[n.Name] = n
	}
	return m, nil
}
