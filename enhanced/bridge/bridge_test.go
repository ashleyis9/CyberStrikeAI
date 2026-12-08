package bridge

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestImport_InfoSuccess(t *testing.T) {
	var gotPath, gotAuth, gotMethod string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth, gotMethod = r.URL.Path, r.Header.Get("Authorization"), r.Method
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"base_url":"http://127.0.0.1:8787/v1","key":"sk-bridge-xyz","models":["claude-opus-4-1","claude-sonnet-4-5"],"context_window":200000,"max_output":32000,"name":"Claude 主力"}`))
	}))
	defer srv.Close()

	draft, err := Import(context.Background(), srv.Client(), ImportRequest{BaseURL: srv.URL, Key: "BK123"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotMethod != http.MethodGet {
		t.Fatalf("method = %q, want GET", gotMethod)
	}
	if gotPath != DefaultInfoPath {
		t.Fatalf("path = %q, want %q", gotPath, DefaultInfoPath)
	}
	if gotAuth != "Bearer BK123" {
		t.Fatalf("auth = %q, want Bearer BK123", gotAuth)
	}
	if draft.Provider != "openai_compatible" {
		t.Fatalf("provider = %q, want openai_compatible", draft.Provider)
	}
	if draft.BaseURL != "http://127.0.0.1:8787/v1" || draft.APIKey != "sk-bridge-xyz" {
		t.Fatalf("draft base/key = %q/%q", draft.BaseURL, draft.APIKey)
	}
	if draft.Model != "claude-opus-4-1" {
		t.Fatalf("model = %q, want first of models", draft.Model)
	}
	if draft.ContextWindow != 200000 || draft.MaxCompletionTokens != 32000 {
		t.Fatalf("window/max = %d/%d", draft.ContextWindow, draft.MaxCompletionTokens)
	}
}

func TestImport_LoginUsesPost(t *testing.T) {
	var gotPath, gotMethod string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotMethod = r.URL.Path, r.Method
		_, _ = w.Write([]byte(`{"base_url":"http://x/v1","key":"k","model":"m"}`))
	}))
	defer srv.Close()

	if _, err := Import(context.Background(), srv.Client(), ImportRequest{BaseURL: srv.URL, Key: "k", Login: true}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotMethod != http.MethodPost {
		t.Fatalf("method = %q, want POST", gotMethod)
	}
	if gotPath != DefaultLoginPath {
		t.Fatalf("path = %q, want %q", gotPath, DefaultLoginPath)
	}
}

func TestImport_StripsTrailingV1FromBase(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_, _ = w.Write([]byte(`{"base_url":"http://x/v1","key":"k","model":"m"}`))
	}))
	defer srv.Close()

	// 用户误把以 /v1 结尾的交付 base_url 填进来,仍应打到 /instance-info 而非 /v1/instance-info。
	if _, err := Import(context.Background(), srv.Client(), ImportRequest{BaseURL: srv.URL + "/v1", Key: "k"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotPath != DefaultInfoPath {
		t.Fatalf("path = %q, want %q (trailing /v1 should be stripped)", gotPath, DefaultInfoPath)
	}
}

func TestImport_FallsBackToRequestBaseAndKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 桥只回模型列表,不回 base_url/key:应回落到请求里填的桥地址与 BRIDGE_KEY。
		_, _ = w.Write([]byte(`{"models":["m1"]}`))
	}))
	defer srv.Close()

	draft, err := Import(context.Background(), srv.Client(), ImportRequest{BaseURL: srv.URL, Key: "BKFALL"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if draft.APIKey != "BKFALL" {
		t.Fatalf("api_key = %q, want fallback BKFALL", draft.APIKey)
	}
	if !strings.HasPrefix(draft.BaseURL, "http://") {
		t.Fatalf("base_url = %q, want request base fallback", draft.BaseURL)
	}
	if draft.Model != "m1" {
		t.Fatalf("model = %q, want m1", draft.Model)
	}
}

func TestImport_Non200GivesClearError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`boom`))
	}))
	defer srv.Close()

	_, err := Import(context.Background(), srv.Client(), ImportRequest{BaseURL: srv.URL, Key: "k"})
	if err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("err = %v, want mention of HTTP 500", err)
	}
}

func TestImport_UnauthorizedMentionsKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	_, err := Import(context.Background(), srv.Client(), ImportRequest{BaseURL: srv.URL, Key: "bad"})
	if err == nil || !strings.Contains(err.Error(), "BRIDGE_KEY") {
		t.Fatalf("err = %v, want mention of BRIDGE_KEY", err)
	}
}

func TestImport_BridgeReportedError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"error":"not logged in"}`))
	}))
	defer srv.Close()

	_, err := Import(context.Background(), srv.Client(), ImportRequest{BaseURL: srv.URL, Key: "k"})
	if err == nil || !strings.Contains(err.Error(), "not logged in") {
		t.Fatalf("err = %v, want bridge-reported error", err)
	}
}

func TestImport_InvalidJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html>nope`))
	}))
	defer srv.Close()

	_, err := Import(context.Background(), srv.Client(), ImportRequest{BaseURL: srv.URL, Key: "k"})
	if err == nil || !strings.Contains(err.Error(), "JSON") {
		t.Fatalf("err = %v, want JSON parse error", err)
	}
}

func TestImport_BadBaseURL(t *testing.T) {
	for _, bad := range []string{"", "127.0.0.1:8787", "ftp://x"} {
		if _, err := Import(context.Background(), http.DefaultClient, ImportRequest{BaseURL: bad, Key: "k"}); err == nil {
			t.Fatalf("base_url=%q: expected error", bad)
		}
	}
}

func TestImport_Unreachable(t *testing.T) {
	// 指向一个没人监听的端口:应给"连接桥失败"而非 panic/卡死。
	_, err := Import(context.Background(), &http.Client{}, ImportRequest{BaseURL: "http://127.0.0.1:1", Key: "k"})
	if err == nil || !strings.Contains(err.Error(), "连接桥失败") {
		t.Fatalf("err = %v, want 连接桥失败", err)
	}
}
