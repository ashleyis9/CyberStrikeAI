package execroute

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func fakeRelay(t *testing.T, body string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/nodes" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestStorePersist(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devices.json")
	s, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Set("node_home", DeviceMeta{DisplayName: "家里PC", Labels: []string{"tor", "家", "tor"}}); err != nil {
		t.Fatal(err)
	}
	// 重新打开, 校验落盘 + 标签去重排序。
	s2, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	m := s2.All()["node_home"]
	if m.DisplayName != "家里PC" {
		t.Errorf("displayName=%q", m.DisplayName)
	}
	if len(m.Labels) != 2 || m.Labels[0] != "tor" || m.Labels[1] != "家" {
		t.Errorf("labels=%v (应去重排序)", m.Labels)
	}
	// 清空
	if err := s2.Set("node_home", DeviceMeta{}); err != nil {
		t.Fatal(err)
	}
	if _, ok := s2.All()["node_home"]; ok {
		t.Error("清空后不应存在")
	}
}

func TestDevicesMerge(t *testing.T) {
	url := fakeRelay(t, `{"nodes":[{"name":"node_home","os":"linux","tools":["nmap"]}]}`)
	store, _ := NewStore("")
	_ = store.Set("node_home", DeviceMeta{DisplayName: "家里PC"})
	_ = store.Set("node_old", DeviceMeta{DisplayName: "旧机"}) // 离线但有备注
	r := NewRouter(url, store)

	devs := r.Devices(context.Background())
	byID := map[string]Device{}
	for _, d := range devs {
		byID[d.ID] = d
	}
	if v, ok := byID["vps"]; !ok || !v.Online {
		t.Error("应始终有在线 VPS")
	}
	if d, ok := byID["node_home"]; !ok || !d.Online || d.DisplayName != "家里PC" {
		t.Errorf("node_home 应在线且带备注名: %+v", d)
	}
	if d, ok := byID["node_old"]; !ok || d.Online {
		t.Errorf("node_old 应作为离线设备列出: %+v", d)
	}
}

func TestWrapAuthorizer(t *testing.T) {
	url := fakeRelay(t, `{"nodes":[{"name":"node_a"},{"name":"node_b"}]}`)
	r := NewRouter(url, mustStore(t))
	// 触发一次 Devices 以填充 knownNodes。
	r.Devices(context.Background())

	allow := r.WrapAuthorizer(nil)
	call := func(tool string) error { return allow(context.Background(), tool, nil) }

	// auto: 全放行
	r.SetActive("auto")
	for _, tool := range []string{"node_a::nmap", "node_b::nmap", "builtin_scan", "cua::click"} {
		if err := call(tool); err != nil {
			t.Errorf("auto 应放行 %s: %v", tool, err)
		}
	}

	// vps: 禁所有已知节点工具, 放行非命名空间与未知命名空间(CUA)
	r.SetActive("vps")
	if call("node_a::nmap") == nil {
		t.Error("vps 应禁 node_a::nmap")
	}
	if err := call("builtin_scan"); err != nil {
		t.Errorf("vps 应放行内建: %v", err)
	}
	if err := call("cua::click"); err != nil {
		t.Errorf("vps 不应管未知命名空间 cua: %v", err)
	}

	// node_a: 放行自己, 禁其它节点, 放行内建(非独占)
	r.SetActive("node_a")
	if err := call("node_a::nmap"); err != nil {
		t.Errorf("应放行 node_a 自己的工具: %v", err)
	}
	if call("node_b::nmap") == nil {
		t.Error("应禁 node_b 的工具")
	}
	if err := call("builtin_scan"); err != nil {
		t.Errorf("非独占模式应放行内建: %v", err)
	}
}

func TestWrapAuthorizerInnerErrorPropagates(t *testing.T) {
	r := NewRouter("", mustStore(t))
	r.SetActive("auto")
	sentinel := func(context.Context, string, map[string]interface{}) error {
		return context.Canceled
	}
	if err := r.WrapAuthorizer(sentinel)(context.Background(), "x", nil); err != context.Canceled {
		t.Errorf("inner 错误应透传, 得到 %v", err)
	}
}

func mustStore(t *testing.T) *Store {
	t.Helper()
	s, err := NewStore("")
	if err != nil {
		t.Fatal(err)
	}
	return s
}
