package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func doImport(t *testing.T, router http.Handler, content string, overwrite bool) ImportExternalMCPResult {
	t.Helper()
	body, _ := json.Marshal(ImportExternalMCPRequest{Content: content, Overwrite: overwrite})
	req := httptest.NewRequest(http.MethodPost, "/api/external-mcp/import", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("期望状态码200，实际%d: %s", w.Code, w.Body.String())
	}
	var res ImportExternalMCPResult
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatalf("解析导入结果失败: %v", err)
	}
	return res
}

// mcpServers 包裹格式（Claude Desktop / Cursor 等），一次多个，含 stdio 与 http。
func TestImportExternalMCP_McpServersWrapper(t *testing.T) {
	router, h, configPath := setupTestRouter()
	defer cleanupTestConfig(configPath)

	content := `{
		"mcpServers": {
			"fs": {"command": "npx", "args": ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"]},
			"remote": {"type": "http", "url": "https://mcp.example.com/mcp", "headers": {"Authorization": "Bearer x"}}
		}
	}`
	res := doImport(t, router, content, false)

	if res.Total != 2 || len(res.Imported) != 2 {
		t.Fatalf("期望导入2个，实际 total=%d imported=%v", res.Total, res.Imported)
	}
	if len(res.Failed) != 0 || len(res.Skipped) != 0 {
		t.Fatalf("不应有失败/跳过，failed=%v skipped=%v", res.Failed, res.Skipped)
	}
	// 导入项默认停用，不应自动拉起。
	cfgs := h.manager.GetConfigs()
	for _, name := range []string{"fs", "remote"} {
		cfg, ok := cfgs[name]
		if !ok {
			t.Fatalf("配置 %q 未写入", name)
		}
		if cfg.ExternalMCPEnable || !cfg.Disabled {
			t.Errorf("导入项 %q 应默认停用，实际 enable=%v disabled=%v", name, cfg.ExternalMCPEnable, cfg.Disabled)
		}
	}
}

// 裸映射格式 + transport 别名翻译为 type。
func TestImportExternalMCP_BareMapAndTransportAlias(t *testing.T) {
	router, h, configPath := setupTestRouter()
	defer cleanupTestConfig(configPath)

	content := `{"sse-svc": {"transport": "sse", "url": "http://127.0.0.1:9000/sse"}}`
	res := doImport(t, router, content, false)
	if len(res.Imported) != 1 {
		t.Fatalf("期望导入1个，实际 %v (failed=%v)", res.Imported, res.Failed)
	}
	cfg := h.manager.GetConfigs()["sse-svc"]
	if cfg.GetTransportType() != "sse" {
		t.Errorf("期望 transport 翻译为 type=sse，实际 %q", cfg.GetTransportType())
	}
}

// 数组格式，每项带 name。
func TestImportExternalMCP_ArrayFormat(t *testing.T) {
	router, _, configPath := setupTestRouter()
	defer cleanupTestConfig(configPath)

	content := `[{"name": "a", "command": "echo"}, {"name": "b", "type": "http", "url": "https://h/mcp"}]`
	res := doImport(t, router, content, false)
	if len(res.Imported) != 2 {
		t.Fatalf("期望导入2个，实际 %v (failed=%v)", res.Imported, res.Failed)
	}
}

// 非法条目被跳过并给出原因，合法项正常导入。
func TestImportExternalMCP_PartialInvalid(t *testing.T) {
	router, _, configPath := setupTestRouter()
	defer cleanupTestConfig(configPath)

	content := `{"good": {"command": "ls"}, "bad": {"description": "no transport"}}`
	res := doImport(t, router, content, false)
	if len(res.Imported) != 1 || res.Imported[0] != "good" {
		t.Fatalf("期望仅导入 good，实际 %v", res.Imported)
	}
	if len(res.Failed) != 1 || res.Failed[0].Name != "bad" {
		t.Fatalf("期望 bad 失败，实际 %v", res.Failed)
	}
}

// 冲突：默认跳过并上报冲突；overwrite 后覆盖。
func TestImportExternalMCP_ConflictAndOverwrite(t *testing.T) {
	router, _, configPath := setupTestRouter()
	defer cleanupTestConfig(configPath)

	first := `{"dup": {"command": "a"}}`
	if res := doImport(t, router, first, false); len(res.Imported) != 1 {
		t.Fatalf("首次导入失败: %v", res)
	}

	// 同名再导入，不覆盖 -> 跳过 + 冲突上报。
	content := `{"dup": {"command": "b"}, "fresh": {"command": "c"}}`
	res := doImport(t, router, content, false)
	if len(res.Imported) != 1 || res.Imported[0] != "fresh" {
		t.Fatalf("期望仅导入 fresh，实际 %v", res.Imported)
	}
	if len(res.Skipped) != 1 || res.Skipped[0].Name != "dup" {
		t.Fatalf("期望 dup 被跳过，实际 %v", res.Skipped)
	}
	if len(res.Conflicts) != 1 || res.Conflicts[0] != "dup" {
		t.Fatalf("期望冲突上报 dup，实际 %v", res.Conflicts)
	}

	// 勾选覆盖后再导入 -> 覆盖成功。
	res2 := doImport(t, router, `{"dup": {"command": "b"}}`, true)
	if len(res2.Imported) != 1 || res2.Imported[0] != "dup" {
		t.Fatalf("期望覆盖导入 dup，实际 %v", res2.Imported)
	}
}

// 非法输入：空内容 / 坏 JSON / 空对象。
func TestImportExternalMCP_BadInput(t *testing.T) {
	router, _, configPath := setupTestRouter()
	defer cleanupTestConfig(configPath)

	cases := []string{``, `{not json`, `{}`, `{"mcpServers": {}}`}
	for _, content := range cases {
		body, _ := json.Marshal(ImportExternalMCPRequest{Content: content})
		req := httptest.NewRequest(http.MethodPost, "/api/external-mcp/import", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Errorf("内容 %q 期望 400，实际 %d: %s", content, w.Code, w.Body.String())
		}
	}
}
