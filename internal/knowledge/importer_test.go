package knowledge

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"go.uber.org/zap"
)

func newTestManager(t *testing.T) (*Manager, string) {
	t.Helper()
	dir := t.TempDir()
	return NewManager(nil, dir, zap.NewNop()), dir
}

func makeZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func TestImportFiles_MarkdownAndZip_AutoCategory(t *testing.T) {
	m, base := newTestManager(t)

	zipData := makeZip(t, map[string]string{
		"SQL注入/报错注入.md": "# 报错注入\npayload",
		"SQL注入/盲注.md":    "# 盲注\npayload",
		"XSS/存储型.md":     "# 存储型 XSS",
		"顶层无目录.md":       "顶层内容", // zip 内无子目录 → 默认分类
	})

	inputs := []ImportInput{
		{Name: "手工加的.md", Data: []byte("单文件内容")}, // 裸 .md → 默认分类
		{Name: "pack.zip", Data: zipData},
	}

	summary, err := m.ImportFiles(inputs, ImportOptions{DefaultCategory: "通用"})
	if err != nil {
		t.Fatalf("ImportFiles: %v", err)
	}
	if summary.Created != 5 {
		t.Fatalf("expected 5 created, got %d (summary=%+v)", summary.Created, summary)
	}
	if !summary.Changed {
		t.Fatal("expected Changed=true")
	}

	// 分类目录正确
	wantPaths := []string{
		filepath.Join(base, "SQL注入", "报错注入.md"),
		filepath.Join(base, "SQL注入", "盲注.md"),
		filepath.Join(base, "XSS", "存储型.md"),
		filepath.Join(base, "通用", "顶层无目录.md"),
		filepath.Join(base, "通用", "手工加的.md"),
	}
	for _, p := range wantPaths {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("expected file %s: %v", p, err)
		}
	}
}

func TestImportFiles_SkipAndOverwrite(t *testing.T) {
	m, base := newTestManager(t)

	// 预置一个已存在文件
	if err := os.MkdirAll(filepath.Join(base, "A"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "A", "x.md"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	zipData := makeZip(t, map[string]string{"A/x.md": "new"})

	// 默认不覆盖 → skipped
	s1, err := m.ImportFiles([]ImportInput{{Name: "p.zip", Data: zipData}}, ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if s1.Skipped != 1 || s1.Changed {
		t.Fatalf("expected skip without overwrite, got %+v", s1)
	}
	if b, _ := os.ReadFile(filepath.Join(base, "A", "x.md")); string(b) != "old" {
		t.Fatalf("file should be unchanged, got %q", b)
	}

	// 覆盖 → overwritten
	s2, err := m.ImportFiles([]ImportInput{{Name: "p.zip", Data: zipData}}, ImportOptions{Overwrite: true})
	if err != nil {
		t.Fatal(err)
	}
	if s2.Overwritten != 1 || !s2.Changed {
		t.Fatalf("expected overwrite, got %+v", s2)
	}
	if b, _ := os.ReadFile(filepath.Join(base, "A", "x.md")); string(b) != "new" {
		t.Fatalf("file should be overwritten, got %q", b)
	}
}

func TestImportFiles_RejectsNonMarkdownAndTraversal(t *testing.T) {
	m, base := newTestManager(t)

	zipData := makeZip(t, map[string]string{
		"notes.txt":       "ignored, not .md",
		"../escape.md":    "should be blocked",
		"ok目录/正常.md":      "ok",
	})
	summary, err := m.ImportFiles([]ImportInput{
		{Name: "bad.exe", Data: []byte("x")}, // 非 md/zip
		{Name: "p.zip", Data: zipData},
	}, ImportOptions{})
	if err != nil {
		t.Fatalf("ImportFiles: %v", err)
	}
	// 正常的一条应创建
	if summary.Created != 1 {
		t.Fatalf("expected 1 created (ok目录/正常.md), got %d: %+v", summary.Created, summary)
	}
	// 越界文件不应落盘到 base 之外
	if _, err := os.Stat(filepath.Join(filepath.Dir(base), "escape.md")); err == nil {
		t.Fatal("traversal file escaped base path")
	}
	if summary.Failed < 2 {
		t.Fatalf("expected non-md + traversal to fail, got %+v", summary)
	}
}
