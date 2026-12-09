package skillpackage

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func skillMD(name, desc string) []byte {
	return []byte("---\nname: " + name + "\ndescription: " + desc + "\n---\n\n# " + name + "\n\nbody text here.\n")
}

func resultByName(results []ImportResult, name string) *ImportResult {
	for i := range results {
		if results[i].Name == name {
			return &results[i]
		}
	}
	return nil
}

func writeAll(t *testing.T, root string, cands []ImportCandidate, overwrite bool) []ImportResult {
	t.Helper()
	var out []ImportResult
	for _, c := range cands {
		out = append(out, WriteCandidate(root, c, overwrite))
	}
	return out
}

func TestPlanImportSingleMD(t *testing.T) {
	files := []VirtualFile{
		{Name: "my-skill.md", Content: skillMD("my-skill", "a test skill")},
	}
	cands, failures := PlanImport(files)
	if len(failures) != 0 {
		t.Fatalf("unexpected failures: %+v", failures)
	}
	if len(cands) != 1 || cands[0].DirName != "my-skill" {
		t.Fatalf("expected 1 candidate my-skill, got %+v", cands)
	}
	if _, ok := cands[0].Files["SKILL.md"]; !ok {
		t.Fatalf("candidate missing SKILL.md")
	}
}

func TestPlanImportMultipleMD(t *testing.T) {
	files := []VirtualFile{
		{Name: "alpha.md", Content: skillMD("alpha", "d1")},
		{Name: "beta.md", Content: skillMD("beta", "d2")},
	}
	cands, failures := PlanImport(files)
	if len(failures) != 0 {
		t.Fatalf("unexpected failures: %+v", failures)
	}
	if len(cands) != 2 {
		t.Fatalf("expected 2 candidates, got %d", len(cands))
	}
}

func TestPlanImportDirectoryUpload(t *testing.T) {
	files := []VirtualFile{
		{Name: "alpha/SKILL.md", Content: skillMD("alpha", "d1")},
		{Name: "alpha/scripts/run.py", Content: []byte("print('hi')\n")},
		{Name: "beta/SKILL.md", Content: skillMD("beta", "d2")},
	}
	cands, failures := PlanImport(files)
	if len(failures) != 0 {
		t.Fatalf("unexpected failures: %+v", failures)
	}
	if len(cands) != 2 {
		t.Fatalf("expected 2 candidates, got %d", len(cands))
	}
	var alpha *ImportCandidate
	for i := range cands {
		if cands[i].DirName == "alpha" {
			alpha = &cands[i]
		}
	}
	if alpha == nil {
		t.Fatalf("alpha candidate missing")
	}
	if _, ok := alpha.Files["scripts/run.py"]; !ok {
		t.Fatalf("alpha missing attached script, files=%v", keys(alpha.Files))
	}
}

func TestPlanImportNameMismatchFails(t *testing.T) {
	// directory folder name differs from frontmatter name — frontmatter wins,
	// and validation (name==dir) passes because dir is derived from frontmatter.
	files := []VirtualFile{
		{Name: "wrong-folder/SKILL.md", Content: skillMD("real-name", "d")},
	}
	cands, failures := PlanImport(files)
	if len(failures) != 0 {
		t.Fatalf("unexpected failures: %+v", failures)
	}
	if len(cands) != 1 || cands[0].DirName != "real-name" {
		t.Fatalf("expected dir real-name, got %+v", cands)
	}
}

func TestPlanImportBadFrontmatterFails(t *testing.T) {
	files := []VirtualFile{
		{Name: "bad.md", Content: []byte("no front matter here")},
	}
	cands, failures := PlanImport(files)
	if len(cands) != 0 {
		t.Fatalf("expected no candidates, got %+v", cands)
	}
	if len(failures) != 1 || failures[0].Status != "failed" {
		t.Fatalf("expected 1 failed, got %+v", failures)
	}
}

func TestPlanImportUnsupportedType(t *testing.T) {
	files := []VirtualFile{
		{Name: "notes.txt", Content: []byte("hello")},
	}
	_, failures := PlanImport(files)
	if len(failures) != 1 {
		t.Fatalf("expected 1 failure, got %+v", failures)
	}
}

func TestPlanImportZip(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(name string, data []byte) {
		w, _ := zw.Create(name)
		w.Write(data)
	}
	add("gamma/SKILL.md", skillMD("gamma", "zipped skill"))
	add("gamma/reference.md", []byte("ref content"))
	add("delta/SKILL.md", skillMD("delta", "second zipped"))
	zw.Close()

	files := []VirtualFile{{Name: "pack.zip", Content: buf.Bytes(), IsZip: true}}
	cands, failures := PlanImport(files)
	if len(failures) != 0 {
		t.Fatalf("unexpected failures: %+v", failures)
	}
	if len(cands) != 2 {
		t.Fatalf("expected 2 candidates from zip, got %d", len(cands))
	}
}

func TestPlanImportZipTraversalRejected(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("../evil/SKILL.md")
	w.Write(skillMD("evil", "x"))
	zw.Close()

	files := []VirtualFile{{Name: "evil.zip", Content: buf.Bytes(), IsZip: true}}
	cands, failures := PlanImport(files)
	if len(cands) != 0 {
		t.Fatalf("traversal should yield no candidates, got %+v", cands)
	}
	if len(failures) == 0 {
		t.Fatalf("expected a failure for traversal zip")
	}
}

func TestWriteCandidateConflictAndOverwrite(t *testing.T) {
	root := t.TempDir()
	cands, _ := PlanImport([]VirtualFile{{Name: "dup.md", Content: skillMD("dup", "v1")}})
	if len(cands) != 1 {
		t.Fatalf("setup: expected 1 candidate")
	}
	// first write creates
	res := WriteCandidate(root, cands[0], false)
	if res.Status != "created" {
		t.Fatalf("expected created, got %+v", res)
	}
	mdPath := filepath.Join(root, "dup", "SKILL.md")
	if _, err := os.Stat(mdPath); err != nil {
		t.Fatalf("SKILL.md not written: %v", err)
	}
	// second write without overwrite → conflict
	res2 := WriteCandidate(root, cands[0], false)
	if res2.Status != "conflict" {
		t.Fatalf("expected conflict, got %+v", res2)
	}
	// with overwrite → overwritten
	cands2, _ := PlanImport([]VirtualFile{{Name: "dup.md", Content: skillMD("dup", "v2")}})
	res3 := WriteCandidate(root, cands2[0], true)
	if res3.Status != "overwritten" {
		t.Fatalf("expected overwritten, got %+v", res3)
	}
	got, _ := os.ReadFile(mdPath)
	if !bytes.Contains(got, []byte("v2")) {
		t.Fatalf("overwrite did not update content: %s", got)
	}
}

func TestWriteCandidateWritesAttachments(t *testing.T) {
	root := t.TempDir()
	files := []VirtualFile{
		{Name: "pkg/SKILL.md", Content: skillMD("pkg", "with files")},
		{Name: "pkg/scripts/a.py", Content: []byte("x=1")},
		{Name: "pkg/data/b.txt", Content: []byte("data")},
	}
	cands, failures := PlanImport(files)
	if len(failures) != 0 || len(cands) != 1 {
		t.Fatalf("setup failed: cands=%d failures=%+v", len(cands), failures)
	}
	res := WriteCandidate(root, cands[0], false)
	if res.Status != "created" || res.Files != 3 {
		t.Fatalf("expected created with 3 files, got %+v", res)
	}
	for _, rel := range []string{"SKILL.md", "scripts/a.py", "data/b.txt"} {
		if _, err := os.Stat(filepath.Join(root, "pkg", filepath.FromSlash(rel))); err != nil {
			t.Fatalf("missing written file %s: %v", rel, err)
		}
	}
}

func TestWriteCandidateInvalidDirNameRejected(t *testing.T) {
	root := t.TempDir()
	cand := ImportCandidate{DirName: "Bad_Name", Files: map[string][]byte{"SKILL.md": skillMD("x", "y")}}
	res := WriteCandidate(root, cand, false)
	if res.Status != "failed" {
		t.Fatalf("expected failed for bad dir name, got %+v", res)
	}
}

func keys(m map[string][]byte) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}
