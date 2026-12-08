package subscription

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func init() { gin.SetMode(gin.TestMode) }

// reset 清空全局注册,保证用例之间互不影响(本包测试不并行)。
func reset() { Register(nil); RegisterPoller(nil) }

func newRouter() *gin.Engine {
	r := gin.New()
	(&Service{Timeout: 2 * time.Second}).RegisterRoutes(r)
	return r
}

func do(t *testing.T, r *gin.Engine, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	r.ServeHTTP(res, req)
	return res
}

func TestStatusReflectsRegistration(t *testing.T) {
	reset()
	r := newRouter()
	res := do(t, r, http.MethodGet, "/enhanced/subscription/status", "")
	if res.Code != 200 || !strings.Contains(res.Body.String(), `"registered":false`) {
		t.Fatalf("unregistered status = %d %s", res.Code, res.Body.String())
	}
	Register(func(ctx context.Context, account string) (LoginResult, error) { return LoginResult{}, nil })
	res = do(t, r, http.MethodGet, "/enhanced/subscription/status", "")
	if !strings.Contains(res.Body.String(), `"registered":true`) {
		t.Fatalf("registered status = %s", res.Body.String())
	}
}

func TestLoginUnregisteredFallsBack(t *testing.T) {
	reset()
	res := do(t, newRouter(), http.MethodPost, "/enhanced/subscription/login", `{"account":"main"}`)
	if res.Code != http.StatusNotImplemented {
		t.Fatalf("code = %d, want 501", res.Code)
	}
	if !strings.Contains(res.Body.String(), "手动填写") {
		t.Fatalf("body = %s, want fallback hint", res.Body.String())
	}
}

func TestLoginBlockingSuccessReturnsDraft(t *testing.T) {
	reset()
	var gotAccount string
	Register(func(ctx context.Context, account string) (LoginResult, error) {
		gotAccount = account
		return LoginResult{
			BaseURL: "http://127.0.0.1:8787/v1", Key: "sk-sub",
			Models: []string{"claude-opus-4-1", "claude-sonnet-4-5"},
			ContextWindow: 200000, MaxOutput: 32000, Name: "主力",
		}, nil
	})
	res := do(t, newRouter(), http.MethodPost, "/enhanced/subscription/login", `{"account":"main"}`)
	if res.Code != 200 {
		t.Fatalf("code = %d: %s", res.Code, res.Body.String())
	}
	if gotAccount != "main" {
		t.Fatalf("account = %q, want main", gotAccount)
	}
	var out loginResponse
	if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Pending || out.Draft == nil {
		t.Fatalf("want completed draft, got %+v", out)
	}
	d := out.Draft
	if d.Provider != "openai_compatible" || d.BaseURL != "http://127.0.0.1:8787/v1" || d.APIKey != "sk-sub" {
		t.Fatalf("draft wrong: %+v", d)
	}
	if d.Model != "claude-opus-4-1" { // 未显式给 model → 取 models[0]
		t.Fatalf("model = %q, want models[0]", d.Model)
	}
	if d.ContextWindow != 200000 || d.MaxCompletionTokens != 32000 {
		t.Fatalf("window/max = %d/%d", d.ContextWindow, d.MaxCompletionTokens)
	}
}

func TestLoginProviderErrorSurfaces(t *testing.T) {
	reset()
	Register(func(ctx context.Context, account string) (LoginResult, error) {
		return LoginResult{}, errors.New("邮件授权被拒绝")
	})
	res := do(t, newRouter(), http.MethodPost, "/enhanced/subscription/login", `{}`)
	if res.Code != http.StatusBadGateway || !strings.Contains(res.Body.String(), "邮件授权被拒绝") {
		t.Fatalf("code=%d body=%s", res.Code, res.Body.String())
	}
}

func TestLoginMissingBaseURLOrKeyRejected(t *testing.T) {
	reset()
	Register(func(ctx context.Context, account string) (LoginResult, error) {
		return LoginResult{Key: "k", Model: "m"}, nil // 缺 base_url
	})
	res := do(t, newRouter(), http.MethodPost, "/enhanced/subscription/login", `{}`)
	if res.Code != http.StatusBadGateway || !strings.Contains(res.Body.String(), "base_url") {
		t.Fatalf("code=%d body=%s", res.Code, res.Body.String())
	}
}

func TestAsyncPendingThenPoll(t *testing.T) {
	reset()
	Register(func(ctx context.Context, account string) (LoginResult, error) {
		return LoginResult{Pending: true, Handle: "h-123"}, nil
	})
	done := false
	RegisterPoller(func(ctx context.Context, handle string) (LoginResult, error) {
		if handle != "h-123" {
			t.Fatalf("handle = %q", handle)
		}
		if !done {
			done = true
			return LoginResult{Pending: true, Handle: "h-123"}, nil
		}
		return LoginResult{BaseURL: "http://x/v1", Key: "k", Model: "m"}, nil
	})
	r := newRouter()

	res := do(t, r, http.MethodPost, "/enhanced/subscription/login", `{"account":"main"}`)
	var out loginResponse
	_ = json.Unmarshal(res.Body.Bytes(), &out)
	if !out.Pending || out.Handle != "h-123" {
		t.Fatalf("want pending+handle, got %+v", out)
	}
	// 第一次 poll 仍 pending
	res = do(t, r, http.MethodPost, "/enhanced/subscription/poll", `{"handle":"h-123"}`)
	out = loginResponse{}
	_ = json.Unmarshal(res.Body.Bytes(), &out)
	if !out.Pending {
		t.Fatalf("first poll want pending, got %+v", out)
	}
	// 第二次 poll 完成
	res = do(t, r, http.MethodPost, "/enhanced/subscription/poll", `{"handle":"h-123"}`)
	out = loginResponse{}
	_ = json.Unmarshal(res.Body.Bytes(), &out)
	if out.Pending || out.Draft == nil || out.Draft.BaseURL != "http://x/v1" {
		t.Fatalf("second poll want draft, got %+v", out)
	}
}

func TestPollWithoutPollerOrHandle(t *testing.T) {
	reset()
	r := newRouter()
	if res := do(t, r, http.MethodPost, "/enhanced/subscription/poll", `{}`); res.Code != http.StatusBadRequest {
		t.Fatalf("missing handle code = %d, want 400", res.Code)
	}
	if res := do(t, r, http.MethodPost, "/enhanced/subscription/poll", `{"handle":"h"}`); res.Code != http.StatusNotImplemented {
		t.Fatalf("no poller code = %d, want 501", res.Code)
	}
}

func TestPendingWithoutHandleIsError(t *testing.T) {
	reset()
	Register(func(ctx context.Context, account string) (LoginResult, error) {
		return LoginResult{Pending: true}, nil // pending 但没给 handle
	})
	res := do(t, newRouter(), http.MethodPost, "/enhanced/subscription/login", `{}`)
	if res.Code != http.StatusBadGateway || !strings.Contains(res.Body.String(), "handle") {
		t.Fatalf("code=%d body=%s", res.Code, res.Body.String())
	}
}

func TestProviderPanicRecovered(t *testing.T) {
	reset()
	Register(func(ctx context.Context, account string) (LoginResult, error) { panic("boom") })
	res := do(t, newRouter(), http.MethodPost, "/enhanced/subscription/login", `{}`)
	if res.Code != http.StatusBadGateway || !strings.Contains(res.Body.String(), "panic") {
		t.Fatalf("code=%d body=%s", res.Code, res.Body.String())
	}
}

func TestLoginTimeout(t *testing.T) {
	reset()
	Register(func(ctx context.Context, account string) (LoginResult, error) {
		<-ctx.Done()
		return LoginResult{}, ctx.Err()
	})
	svc := &Service{Timeout: 50 * time.Millisecond}
	r := gin.New()
	svc.RegisterRoutes(r)
	res := do(t, r, http.MethodPost, "/enhanced/subscription/login", `{}`)
	if res.Code != http.StatusGatewayTimeout {
		t.Fatalf("code = %d, want 504: %s", res.Code, res.Body.String())
	}
}

func TestFlowIDReachesProviderViaContext(t *testing.T) {
	reset()
	var seen string
	Register(func(ctx context.Context, account string) (LoginResult, error) {
		seen = FlowID(ctx)
		return LoginResult{BaseURL: "http://x/v1", Key: "k", Model: "m"}, nil
	})
	do(t, newRouter(), http.MethodPost, "/enhanced/subscription/login", `{"account":"a","flow_id":"flow-xyz"}`)
	if seen != "flow-xyz" {
		t.Fatalf("FlowID(ctx) = %q, want flow-xyz", seen)
	}
}

func TestProgressReportAndGet(t *testing.T) {
	reset()
	progressStore = map[string]Stage{}
	r := newRouter()

	// 未上报 → found:false
	res := do(t, r, http.MethodGet, "/enhanced/subscription/login/progress?flow_id=f1", "")
	if res.Code != 200 || !strings.Contains(res.Body.String(), `"found":false`) {
		t.Fatalf("empty progress = %d %s", res.Code, res.Body.String())
	}
	// 上报一个阶段(未知取值也原样存)
	res = do(t, r, http.MethodPost, "/enhanced/subscription/login/progress", `{"flow_id":"f1","stage":"reading_email","detail":"正在读邮件"}`)
	if res.Code != 200 {
		t.Fatalf("report = %d %s", res.Code, res.Body.String())
	}
	res = do(t, r, http.MethodGet, "/enhanced/subscription/login/progress?flow_id=f1", "")
	if !strings.Contains(res.Body.String(), `"found":true`) ||
		!strings.Contains(res.Body.String(), "reading_email") ||
		!strings.Contains(res.Body.String(), "正在读邮件") {
		t.Fatalf("progress body = %s", res.Body.String())
	}
	// 覆盖为最新阶段
	do(t, r, http.MethodPost, "/enhanced/subscription/login/progress", `{"flow_id":"f1","stage":"authorizing"}`)
	res = do(t, r, http.MethodGet, "/enhanced/subscription/login/progress?flow_id=f1", "")
	if !strings.Contains(res.Body.String(), "authorizing") || strings.Contains(res.Body.String(), "reading_email") {
		t.Fatalf("latest stage not reflected: %s", res.Body.String())
	}
}

func TestProgressMissingFlowID(t *testing.T) {
	reset()
	r := newRouter()
	if res := do(t, r, http.MethodPost, "/enhanced/subscription/login/progress", `{"stage":"x"}`); res.Code != http.StatusBadRequest {
		t.Fatalf("report without flow_id = %d, want 400", res.Code)
	}
	if res := do(t, r, http.MethodGet, "/enhanced/subscription/login/progress", ""); res.Code != http.StatusBadRequest {
		t.Fatalf("get without flow_id = %d, want 400", res.Code)
	}
}

func TestReportProgressHelperIgnoresEmptyFlow(t *testing.T) {
	progressStore = map[string]Stage{}
	ReportProgress("", "x", "y")
	if len(progressStore) != 0 {
		t.Fatalf("empty flow_id should not store, got %d", len(progressStore))
	}
	ReportProgress("f", "reading_email", "")
	if s, ok := Progress("f"); !ok || s.Stage != "reading_email" {
		t.Fatalf("Progress(f) = %+v ok=%v", s, ok)
	}
}
