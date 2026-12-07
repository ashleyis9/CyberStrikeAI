package egress

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestParseIP(t *testing.T) {
	cases := map[string]string{
		"203.0.113.7\n":                    "203.0.113.7",
		`{"ip":"198.51.100.22"}`:           "198.51.100.22",
		"your ip is 192.0.2.44 today":      "192.0.2.44",
		"no ip here":                       "",
		"2001:db8::1":                      "2001:db8::1",
	}
	for body, want := range cases {
		if got := ParseIP(body); got != want {
			t.Errorf("ParseIP(%q) = %q, want %q", body, got, want)
		}
	}
}

func TestPreflightConfigDefaults(t *testing.T) {
	var p PreflightConfig
	if p.Enabled() {
		t.Fatal("empty config should be disabled")
	}
	if !p.FailClosed() {
		t.Fatal("nil Require should default to fail-closed (true)")
	}
	f := false
	p.Require = &f
	if p.FailClosed() {
		t.Fatal("Require=false should not fail-closed")
	}
	if p.Timeout() != 15*time.Second {
		t.Fatalf("default timeout = %v, want 15s", p.Timeout())
	}
}

func TestProbeDirectIP(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("203.0.113.9"))
	}))
	defer srv.Close()
	m, err := New(Config{Mode: ModeDirect})
	if err != nil {
		t.Fatal(err)
	}
	ip, err := m.ProbeDirectIP(context.Background(), srv.URL, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if ip != "203.0.113.9" {
		t.Fatalf("got %q", ip)
	}
}

func TestProbeProxyIPRejectsNetns(t *testing.T) {
	m, err := New(Config{Mode: ModeVPN, VPN: NetnsConfig{SidecarContainer: "cs2k-vpn"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.ProbeProxyIP(context.Background(), "http://example.test", time.Second); err == nil {
		t.Fatal("netns mode must not be probed in-process")
	}
}

func TestProbeArgv(t *testing.T) {
	var p PreflightConfig
	cmd, args := p.ProbeArgv("http://echo.test/ip")
	if cmd != "curl" || len(args) == 0 || args[len(args)-1] != "http://echo.test/ip" {
		t.Fatalf("default probe = %s %v", cmd, args)
	}
	p.ProbeCmd = "wget -qO- {{url}}"
	cmd, args = p.ProbeArgv("http://echo.test/ip")
	if cmd != "wget" || args[len(args)-1] != "http://echo.test/ip" {
		t.Fatalf("templated probe = %s %v", cmd, args)
	}
}
