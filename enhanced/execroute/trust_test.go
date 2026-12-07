package execroute

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

// fakeRelayWithTrust 同时响应 /nodes(带 trust 字段) 与 /trust(下发指令)。
func fakeRelayWithTrust(t *testing.T, nodesBody string, onTrust func(body map[string]any) (int, string)) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/nodes":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(nodesBody))
		case "/trust":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			code, resp := onTrust(body)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			_, _ = w.Write([]byte(resp))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestDevicesCarryTrust(t *testing.T) {
	body := `{"nodes":[{"name":"n1","fingerprint":"ab12cd","trust_eligible":true,` +
		`"trust":{"trusted":true,"eligible":true,"since":1700000000000,"actor":"tiger","session":"conv-1"}}]}`
	adminURL := fakeRelayWithTrust(t, body, nil)
	store, _ := NewStore("")
	r := NewRouter(adminURL, store)
	devs := r.Devices(context.Background())
	var n1 *Device
	for i := range devs {
		if devs[i].ID == "n1" {
			n1 = &devs[i]
		}
	}
	if n1 == nil {
		t.Fatal("应列出节点 n1")
	}
	if !n1.Trusted || !n1.TrustEligible {
		t.Fatalf("Device 应带 trusted/eligible, got %+v", n1)
	}
	if n1.Fingerprint != "ab12cd" {
		t.Fatalf("应带指纹, got %q", n1.Fingerprint)
	}
	if n1.TrustActor != "tiger" || n1.TrustSession != "conv-1" {
		t.Fatalf("应带触发者/会话, got %+v", n1)
	}
}

func TestTrustSendOK(t *testing.T) {
	var got map[string]any
	adminURL := fakeRelayWithTrust(t, `{"nodes":[]}`, func(body map[string]any) (int, string) {
		got = body
		return http.StatusOK, `{"ok":true,"state":{"trusted":true,"eligible":true,"actor":"tiger","session":"conv-9"}}`
	})
	store, _ := NewStore("")
	r := NewRouter(adminURL, store)
	r.SetTrustAuditor(filepath.Join(t.TempDir(), "audit.log"))

	res, err := r.Trust(context.Background(), "n1", "on", "tiger", "conv-9", 300)
	if err != nil {
		t.Fatalf("Trust on 应成功: %v", err)
	}
	if !res.Trusted {
		t.Fatalf("结果应 trusted, got %+v", res)
	}
	// 确认下发到 relay 的 payload 正确(actor/session/ttl 透传)。
	if got["node"] != "n1" || got["action"] != "on" || got["actor"] != "tiger" || got["session"] != "conv-9" {
		t.Fatalf("relay 收到的 payload 不符: %+v", got)
	}
	if ttl, _ := got["ttl_seconds"].(float64); int(ttl) != 300 {
		t.Fatalf("ttl 应为 300, got %v", got["ttl_seconds"])
	}
}

func TestTrustRejectsVPSAndAuto(t *testing.T) {
	store, _ := NewStore("")
	r := NewRouter("http://127.0.0.1:1", store) // 地址不会被用到, 设备校验先失败
	for _, dev := range []string{"vps", "auto", ""} {
		if _, err := r.Trust(context.Background(), dev, "on", "a", "c", 0); err == nil {
			t.Fatalf("trust 作用于 %q 应被拒绝", dev)
		}
	}
}

func TestTrustPropagatesRelayError(t *testing.T) {
	adminURL := fakeRelayWithTrust(t, `{"nodes":[]}`, func(body map[string]any) (int, string) {
		return http.StatusBadGateway, `{"ok":false,"error":"节点不允许被远程 trust","state":{"trusted":false,"eligible":false}}`
	})
	store, _ := NewStore("")
	r := NewRouter(adminURL, store)
	res, err := r.Trust(context.Background(), "locked", "on", "a", "c", 0)
	if err == nil {
		t.Fatal("relay 返回错误时应传播")
	}
	if res.Trusted {
		t.Fatal("被拒时结果不应 trusted")
	}
}
