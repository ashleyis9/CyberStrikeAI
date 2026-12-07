// Package execroute 是 VPS 侧的"执行设备"路由薄层(阶段九切片2):
//   - 从 relay 的 loopback admin API 读在线执行节点, 叠加用户编辑的备注名/标签, 列成"执行设备"。
//   - 持有当前选中的执行设备(VPS 默认 / auto / 某节点), 用一层可选授权器把工具调用约束到选中设备。
//
// 遵循"主干只读、增量外挂": 授权器用 WrapAuthorizer 包住上游(不替换), 选 auto/空=不约束(行为不变);
// 本层只约束"外部节点命名空间"工具(节点名::工具名), 对 VPS 内建工具与其它外部 MCP(如 CUA) 不干预。
package execroute

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// AuthorizeFunc 与上游 SetToolAuthorizer 的签名一致。
type AuthorizeFunc = func(context.Context, string, map[string]interface{}) error

// Device 是展示给前端「执行设备」下拉的一项。
type Device struct {
	ID          string    `json:"id"`           // "vps" 或节点名(= 证书 CN)
	Kind        string    `json:"kind"`         // "vps" | "node"
	DisplayName string    `json:"display_name"` // 备注名(用户可编辑, 默认 = ID)
	Online      bool      `json:"online"`
	OS          string    `json:"os,omitempty"`
	Arch        string    `json:"arch,omitempty"`
	Hostname    string    `json:"hostname,omitempty"`
	Version     string    `json:"version,omitempty"`
	Egress      string    `json:"egress,omitempty"`
	Tools       []string  `json:"tools,omitempty"`
	Labels      []string  `json:"labels,omitempty"`
	LastSeen    time.Time `json:"last_seen,omitempty"`
}

// Router 持有设备注册表来源、备注名存储与当前选中设备。
type Router struct {
	reg   *registry
	store *Store

	mu        sync.RWMutex
	active    string // "" / "auto" / "vps" / 节点名
	exclusive bool   // 预留: true 时选节点也禁 VPS 内建(需同时包 server 授权器, 切片2 未接)

	// knownNodes 缓存最近一次注册表看到的节点名集合, 供授权器快速判定。
	knownNodes atomic.Value // map[string]bool
}

// NewRouter 创建路由层。adminURL 为 relay loopback admin(如 http://127.0.0.1:7900); 空=无节点源。
func NewRouter(adminURL string, store *Store) *Router {
	r := &Router{
		reg:    newRegistry(adminURL),
		store:  store,
		active: "auto",
	}
	r.knownNodes.Store(map[string]bool{})
	return r
}

// SetActive 设置当前选中的执行设备。
func (r *Router) SetActive(id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		id = "auto"
	}
	r.mu.Lock()
	r.active = id
	r.mu.Unlock()
}

// Active 返回当前选中设备。
func (r *Router) Active() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.active
}

// Devices 返回"执行设备"列表: VPS(默认) + 各节点(在线取自 relay, 离线取自备注存储)。
func (r *Router) Devices(ctx context.Context) []Device {
	online := r.reg.fetch(ctx) // 节点名 -> wire
	// 刷新已知节点集合, 供授权器使用。
	known := make(map[string]bool, len(online))
	for name := range online {
		known[name] = true
	}
	r.knownNodes.Store(known)

	meta := r.store.All()

	// VPS 伪设备始终在列、始终在线。
	vps := Device{ID: "vps", Kind: "vps", DisplayName: "VPS (大脑)", Online: true}
	if m, ok := meta["vps"]; ok {
		if m.DisplayName != "" {
			vps.DisplayName = m.DisplayName
		}
		vps.Labels = m.Labels
	}
	devices := []Device{vps}

	// 合并在线节点与有备注的离线节点。
	seen := map[string]bool{}
	for name, w := range online {
		d := Device{
			ID: name, Kind: "node", DisplayName: name, Online: true,
			OS: w.OS, Arch: w.Arch, Hostname: w.Hostname, Version: w.Version,
			Egress: w.Egress, Tools: w.Tools, LastSeen: w.LastSeen,
		}
		if m, ok := meta[name]; ok {
			if m.DisplayName != "" {
				d.DisplayName = m.DisplayName
			}
			d.Labels = m.Labels
		}
		devices = append(devices, d)
		seen[name] = true
	}
	for name, m := range meta {
		if name == "vps" || seen[name] {
			continue
		}
		dn := m.DisplayName
		if dn == "" {
			dn = name
		}
		devices = append(devices, Device{ID: name, Kind: "node", DisplayName: dn, Online: false, Labels: m.Labels})
	}
	return devices
}

// WrapAuthorizer 把执行设备约束组合进上游授权器(先跑 inner 保留 RBAC/scope, 再附加路由约束)。
// 只约束"节点命名空间"工具(名字含 ::), 对 VPS 内建/其它外部 MCP 不干预。
func (r *Router) WrapAuthorizer(inner AuthorizeFunc) AuthorizeFunc {
	return func(ctx context.Context, toolName string, args map[string]interface{}) error {
		if inner != nil {
			if err := inner(ctx, toolName, args); err != nil {
				return err
			}
		}
		active := r.Active()
		if active == "" || active == "auto" {
			return nil // 不约束
		}
		ns, hasNS := namespaceOf(toolName)
		if !hasNS {
			return nil // 非命名空间工具(VPS 内建或无前缀), 本层不管
		}
		known, _ := r.knownNodes.Load().(map[string]bool)
		if known == nil || !known[ns] {
			return nil // 不是已知执行节点(可能是 CUA 等其它外部 MCP), 不管
		}
		if active == "vps" {
			return deniedf("已选 VPS 执行, 工具 %q 属于节点 %q, 不路由", toolName, ns)
		}
		if ns != active {
			return deniedf("已选执行设备 %q, 工具 %q 属于另一节点 %q, 不路由", active, toolName, ns)
		}
		return nil
	}
}

// namespaceOf 取 "节点名::工具名" 的前缀; 无 "::" 返回 ("", false)。
func namespaceOf(toolName string) (string, bool) {
	if idx := strings.Index(toolName, "::"); idx > 0 {
		return toolName[:idx], true
	}
	return "", false
}
