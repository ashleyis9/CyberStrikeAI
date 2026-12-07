package egress

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNewAndEnvFor(t *testing.T) {
	// direct: 无代理 env
	m, err := New(Config{Mode: ModeDirect})
	if err != nil {
		t.Fatal(err)
	}
	if len(m.EnvFor()) != 0 {
		t.Error("direct 不应有代理 env")
	}
	if m.Summary() != "direct" {
		t.Errorf("summary=%s", m.Summary())
	}

	// fixed
	m, err = New(Config{Mode: ModeFixed, Fixed: "http://u:p@1.2.3.4:8080"})
	if err != nil {
		t.Fatal(err)
	}
	env := m.EnvFor()
	found := false
	for _, e := range env {
		if e == "HTTP_PROXY=http://u:p@1.2.3.4:8080" {
			found = true
		}
	}
	if !found {
		t.Errorf("fixed env 缺 HTTP_PROXY: %v", env)
	}
	if !strings.Contains(m.Summary(), "***@") {
		t.Errorf("fixed summary 应抹掉口令: %s", m.Summary())
	}

	// tor
	m, err = New(Config{Mode: ModeTor})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(m.EnvFor()[0], "socks5://127.0.0.1:9050") {
		t.Errorf("tor env=%v", m.EnvFor())
	}
	if m.MaxRetries() != 2 {
		t.Errorf("tor 默认 MaxRetries=%d", m.MaxRetries())
	}

	// fixed 缺 URL 报错
	if _, err := New(Config{Mode: ModeFixed}); err == nil {
		t.Error("fixed 缺 URL 应报错")
	}
	// rotating 缺配置报错
	if _, err := New(Config{Mode: ModeRotating}); err == nil {
		t.Error("rotating 缺配置应报错")
	}
}

func TestDetectBan(t *testing.T) {
	if !DetectBan(true, 0, "", "").Banned {
		t.Error("超时应判被封")
	}
	if !DetectBan(false, 1, "HTTP/1.1 403 Forbidden", "").Banned {
		t.Error("403 应判被封")
	}
	if !DetectBan(false, 1, "", "connection reset by peer").Banned {
		t.Error("连接重置应判被封")
	}
	if DetectBan(false, 1, "no vulnerabilities found", "").Banned {
		t.Error("单纯非零退出不应判被封")
	}
	if DetectBan(false, 0, "200 OK", "").Banned {
		t.Error("正常不应判被封")
	}
}

func TestRotatingRefreshLineAndJSON(t *testing.T) {
	// line 格式: 裸 ip:port
	srvLine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("\n5.6.7.8:3128\n"))
	}))
	defer srvLine.Close()
	m, err := New(Config{Mode: ModeRotating, Rotating: RotatingConfig{RefreshURL: srvLine.URL, Scheme: "http"}})
	if err != nil {
		t.Fatal(err)
	}
	if m.currentProxy() != "" {
		t.Error("提取型初始代理应为空")
	}
	if err := m.Rotate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if m.currentProxy() != "http://5.6.7.8:3128" {
		t.Errorf("rotate 后 proxy=%q", m.currentProxy())
	}

	// json 格式
	srvJSON := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"proxy":"socks5://9.9.9.9:1080"}}`))
	}))
	defer srvJSON.Close()
	m2, _ := New(Config{Mode: ModeRotating, Rotating: RotatingConfig{RefreshURL: srvJSON.URL, RefreshFormat: "json", JSONField: "data.proxy"}})
	if err := m2.Rotate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if m2.currentProxy() != "socks5://9.9.9.9:1080" {
		t.Errorf("json rotate proxy=%q", m2.currentProxy())
	}
}

func TestTorNewnym(t *testing.T) {
	// 伪 Tor 控制端口: 对 AUTHENTICATE / SIGNAL NEWNYM 都回 250 OK。
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		br := bufio.NewReader(conn)
		for i := 0; i < 2; i++ {
			if _, err := br.ReadString('\n'); err != nil {
				return
			}
			_, _ = conn.Write([]byte("250 OK\r\n"))
		}
	}()
	m, _ := New(Config{Mode: ModeTor, Tor: TorConfig{ControlAddr: ln.Addr().String(), ControlPassword: "secret"}})
	if err := m.Rotate(context.Background()); err != nil {
		t.Fatalf("NEWNYM 应成功: %v", err)
	}
}

func TestNetworkLayerModes(t *testing.T) {
	// vpn
	m, err := New(Config{Mode: ModeVPN, VPN: NetnsConfig{SidecarContainer: "cs2k-vpn"}})
	if err != nil {
		t.Fatal(err)
	}
	if m.NetworkMode() != "container:cs2k-vpn" {
		t.Errorf("vpn NetworkMode=%q", m.NetworkMode())
	}
	if len(m.EnvFor()) != 0 {
		t.Error("vpn 不应注入代理 env(netns 层接管)")
	}
	if m.Summary() != "vpn:cs2k-vpn" {
		t.Errorf("vpn summary=%q", m.Summary())
	}
	// tun2socks
	m2, err := New(Config{Mode: ModeTun2socks, Tun2socks: NetnsConfig{SidecarContainer: "cs2k-t2s"}})
	if err != nil {
		t.Fatal(err)
	}
	if m2.NetworkMode() != "container:cs2k-t2s" {
		t.Errorf("tun2socks NetworkMode=%q", m2.NetworkMode())
	}
	// 应用层模式无 NetworkMode
	m3, _ := New(Config{Mode: ModeFixed, Fixed: "http://1.2.3.4:8080"})
	if m3.NetworkMode() != "" {
		t.Errorf("fixed 不应有 NetworkMode: %q", m3.NetworkMode())
	}
	// 缺 sidecar 报错
	if _, err := New(Config{Mode: ModeVPN}); err == nil {
		t.Error("vpn 缺 sidecar_container 应报错")
	}
	if _, err := New(Config{Mode: ModeTun2socks}); err == nil {
		t.Error("tun2socks 缺 sidecar_container 应报错")
	}
}
