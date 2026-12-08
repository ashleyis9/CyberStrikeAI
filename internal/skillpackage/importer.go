package skillpackage

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// Import limits guard against oversized / malicious uploads.
const (
	MaxImportSkills     = 500              // skills created in one import batch
	MaxImportFiles      = 4000             // total files across the batch (matches maxPackageFiles)
	MaxImportTotalBytes = 128 << 20        // 128 MiB total uncompressed content per batch
	MaxImportFileBytes  = 10 << 20         // 10 MiB per single file
	MaxZipEntries       = 4000             // entries scanned inside one zip
)

// ImportCandidate is one skill ready to be written to disk.
type ImportCandidate struct {
	// DirName is the target directory name under skills root. It is taken from the
	// SKILL.md front-matter `name` (authoritative), not from the uploaded path.
	DirName string
	// Files maps a slash relative path inside the skill package to its content.
	// Always contains "SKILL.md".
	Files map[string][]byte
	// Source is the originating upload (file name or zip entry root) for reporting.
	Source string
}

// ImportResult reports the outcome for one skill in an import batch.
type ImportResult struct {
	Name   string `json:"name"`             // target directory name (or best-effort source)
	Status string `json:"status"`           // created | overwritten | conflict | failed
	Reason string `json:"reason,omitempty"` // human-readable detail for conflict/failed
	Source string `json:"source,omitempty"` // originating file / zip entry
	Files  int    `json:"files,omitempty"`  // number of files written
}

// VirtualFile is one uploaded unit: either a raw file or a zip archive to expand.
type VirtualFile struct {
	// Name is the upload path. For a directory upload or a path inside a zip it
	// contains slashes (e.g. "my-skill/SKILL.md"); for a loose file it is a bare name.
	Name string
	// Content is the raw bytes.
	Content []byte
	// IsZip marks the file as a zip archive to expand into the virtual tree.
	IsZip bool
}

// PlanImport turns uploaded files into import candidates plus immediate failures.
//
// Supported shapes:
//   - a loose "*.md" file (no slash in its name) → one single-file skill; the
//     target directory comes from the SKILL.md front-matter name.
//   - a directory upload or a zip whose entries carry "<skill>/SKILL.md" paths →
//     one skill per SKILL.md, with every sibling file under that root included.
//
// Zip entries are expanded in-memory with strict path-traversal and size limits.
func PlanImport(files []VirtualFile) (candidates []ImportCandidate, failures []ImportResult) {
	// vfs holds every slash-path (from directory uploads and expanded zips).
	vfs := map[string][]byte{}
	// loose holds top-level files with no slash in their name.
	type looseFile struct {
		name    string
		content []byte
	}
	var loose []looseFile

	var totalBytes int64
	addToVFS := func(key string, content []byte, source string) error {
		key = normalizeSlashPath(key)
		if key == "" {
			return fmt.Errorf("无效的文件路径")
		}
		if strings.Contains(key, "..") {
			return fmt.Errorf("路径包含非法的 .. 片段: %q", key)
		}
		if int64(len(content)) > MaxImportFileBytes {
			return fmt.Errorf("单文件超过 %d 字节上限: %q", MaxImportFileBytes, key)
		}
		totalBytes += int64(len(content))
		if totalBytes > MaxImportTotalBytes {
			return fmt.Errorf("本次导入总大小超过 %d 字节上限", MaxImportTotalBytes)
		}
		if len(vfs) >= MaxImportFiles {
			return fmt.Errorf("本次导入文件数超过 %d 上限", MaxImportFiles)
		}
		vfs[key] = content
		return nil
	}

	for _, f := range files {
		name := normalizeSlashPath(f.Name)
		if name == "" {
			failures = append(failures, ImportResult{Name: f.Name, Status: "failed", Reason: "文件名为空", Source: f.Name})
			continue
		}
		if f.IsZip || strings.HasSuffix(strings.ToLower(name), ".zip") {
			entries, err := expandZip(f.Content)
			if err != nil {
				failures = append(failures, ImportResult{Name: name, Status: "failed", Reason: "解压失败: " + err.Error(), Source: name})
				continue
			}
			var zipErr error
			for _, e := range entries {
				if err := addToVFS(e.name, e.content, name); err != nil {
					zipErr = err
					break
				}
			}
			if zipErr != nil {
				failures = append(failures, ImportResult{Name: name, Status: "failed", Reason: zipErr.Error(), Source: name})
			}
			continue
		}
		if !strings.Contains(name, "/") {
			// loose top-level file
			if !strings.HasSuffix(strings.ToLower(name), ".md") {
				failures = append(failures, ImportResult{Name: name, Status: "failed", Reason: "不支持的文件类型（仅支持 .md / .zip，或整个技能目录）", Source: name})
				continue
			}
			if int64(len(f.Content)) > MaxImportFileBytes {
				failures = append(failures, ImportResult{Name: name, Status: "failed", Reason: fmt.Sprintf("单文件超过 %d 字节上限", MaxImportFileBytes), Source: name})
				continue
			}
			totalBytes += int64(len(f.Content))
			if totalBytes > MaxImportTotalBytes {
				failures = append(failures, ImportResult{Name: name, Status: "failed", Reason: fmt.Sprintf("本次导入总大小超过 %d 字节上限", MaxImportTotalBytes), Source: name})
				continue
			}
			loose = append(loose, looseFile{name: name, content: f.Content})
			continue
		}
		// directory-upload path with slashes
		if err := addToVFS(name, f.Content, name); err != nil {
			failures = append(failures, ImportResult{Name: name, Status: "failed", Reason: err.Error(), Source: name})
		}
	}

	// 1) loose *.md files each become a single-file skill.
	for _, lf := range loose {
		cand, err := candidateFromSingleMD(lf.name, lf.content)
		if err != nil {
			failures = append(failures, ImportResult{Name: lf.name, Status: "failed", Reason: err.Error(), Source: lf.name})
			continue
		}
		candidates = append(candidates, cand)
	}

	// 2) group vfs entries by the skill root (directory containing a SKILL.md).
	var roots []string
	for k := range vfs {
		if path.Base(k) == "SKILL.md" {
			roots = append(roots, path.Dir(k)) // "." when SKILL.md is at the top of the tree
		}
	}
	// Deterministic order; longest root first so nested skills claim their files.
	sort.Slice(roots, func(i, j int) bool {
		if len(roots[i]) != len(roots[j]) {
			return len(roots[i]) > len(roots[j])
		}
		return roots[i] < roots[j]
	})

	claimed := map[string]bool{}
	for _, root := range roots {
		files := map[string][]byte{}
		prefix := root + "/"
		if root == "." {
			prefix = ""
		}
		for k, v := range vfs {
			if claimed[k] {
				continue
			}
			if root == "." {
				// top of tree: only files without a deeper SKILL.md directory
				if strings.Contains(k, "/") {
					continue
				}
			} else if !strings.HasPrefix(k, prefix) {
				continue
			}
			rel := strings.TrimPrefix(k, prefix)
			if rel == "" {
				continue
			}
			files[rel] = v
			claimed[k] = true
		}
		mdRaw, ok := files["SKILL.md"]
		if !ok {
			continue
		}
		source := root
		if root == "." {
			source = "SKILL.md"
		}
		cand, err := candidateFromFiles(files, source)
		if err != nil {
			failures = append(failures, ImportResult{Name: lastPathSegment(root), Status: "failed", Reason: err.Error(), Source: source})
			continue
		}
		_ = mdRaw
		candidates = append(candidates, cand)
	}

	// 3) report orphan files (inside a folder but with no SKILL.md root).
	for k := range vfs {
		if claimed[k] {
			continue
		}
		top := strings.SplitN(k, "/", 2)[0]
		// Only report once per orphan top dir.
		failures = appendOnceFailure(failures, ImportResult{
			Name:   top,
			Status: "failed",
			Reason: "该目录内未找到 SKILL.md",
			Source: top,
		})
	}

	return candidates, failures
}

// candidateFromSingleMD builds a one-file skill from a standalone SKILL.md body.
func candidateFromSingleMD(name string, content []byte) (ImportCandidate, error) {
	m, _, err := ParseSkillMD(content)
	if err != nil {
		return ImportCandidate{}, err
	}
	dir := strings.TrimSpace(m.Name)
	if dir == "" {
		return ImportCandidate{}, fmt.Errorf("SKILL.md front matter 缺少 name")
	}
	if err := ValidateSkillMDPackage(content, dir); err != nil {
		return ImportCandidate{}, err
	}
	return ImportCandidate{
		DirName: dir,
		Files:   map[string][]byte{"SKILL.md": content},
		Source:  name,
	}, nil
}

// candidateFromFiles builds a skill (with attached files) from a collected tree.
func candidateFromFiles(files map[string][]byte, source string) (ImportCandidate, error) {
	mdRaw := files["SKILL.md"]
	m, _, err := ParseSkillMD(mdRaw)
	if err != nil {
		return ImportCandidate{}, err
	}
	dir := strings.TrimSpace(m.Name)
	if dir == "" {
		return ImportCandidate{}, fmt.Errorf("SKILL.md front matter 缺少 name")
	}
	if err := ValidateSkillMDPackage(mdRaw, dir); err != nil {
		return ImportCandidate{}, err
	}
	// Reject any attached file whose relative path would escape the skill dir.
	for rel := range files {
		if rel == "SKILL.md" {
			continue
		}
		if _, err := SafeRelPath("/__skillroot__", rel); err != nil {
			return ImportCandidate{}, fmt.Errorf("非法的附属文件路径 %q: %w", rel, err)
		}
	}
	return ImportCandidate{DirName: dir, Files: files, Source: source}, nil
}

// WriteCandidate writes one candidate under skillsRoot. When the skill already
// exists it is only replaced if overwrite is true (and the old directory is
// removed first); otherwise a conflict result is returned.
func WriteCandidate(skillsRoot string, cand ImportCandidate, overwrite bool) ImportResult {
	res := ImportResult{Name: cand.DirName, Source: cand.Source}
	if !isValidImportDirName(cand.DirName) {
		res.Status = "failed"
		res.Reason = "目录名非法（须为小写字母、数字、连字符）"
		return res
	}
	skillDir := filepath.Join(skillsRoot, cand.DirName)
	_, statErr := os.Stat(filepath.Join(skillDir, "SKILL.md"))
	exists := statErr == nil
	if exists && !overwrite {
		res.Status = "conflict"
		res.Reason = "同名技能已存在"
		return res
	}
	if exists && overwrite {
		if err := os.RemoveAll(skillDir); err != nil {
			res.Status = "failed"
			res.Reason = "移除旧目录失败: " + err.Error()
			return res
		}
	}
	if err := os.MkdirAll(skillDir, 0755); err != nil {
		res.Status = "failed"
		res.Reason = "创建目录失败: " + err.Error()
		return res
	}
	written := 0
	// Write SKILL.md first, then attachments.
	order := make([]string, 0, len(cand.Files))
	order = append(order, "SKILL.md")
	for rel := range cand.Files {
		if rel != "SKILL.md" {
			order = append(order, rel)
		}
	}
	for _, rel := range order {
		content, ok := cand.Files[rel]
		if !ok {
			continue
		}
		abs, err := SafeRelPath(skillDir, rel)
		if err != nil {
			res.Status = "failed"
			res.Reason = "非法路径 " + rel + ": " + err.Error()
			return res
		}
		if err := os.MkdirAll(filepath.Dir(abs), 0755); err != nil {
			res.Status = "failed"
			res.Reason = "创建子目录失败: " + err.Error()
			return res
		}
		if err := os.WriteFile(abs, content, 0644); err != nil {
			res.Status = "failed"
			res.Reason = "写入文件失败: " + err.Error()
			return res
		}
		written++
	}
	res.Files = written
	if exists {
		res.Status = "overwritten"
	} else {
		res.Status = "created"
	}
	return res
}

type zipEntry struct {
	name    string
	content []byte
}

// expandZip reads a zip archive into entries with strict traversal/size guards.
func expandZip(data []byte) ([]zipEntry, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	if len(zr.File) > MaxZipEntries {
		return nil, fmt.Errorf("zip 条目数超过 %d 上限", MaxZipEntries)
	}
	var out []zipEntry
	var total int64
	for _, zf := range zr.File {
		name := normalizeSlashPath(zf.Name)
		if name == "" {
			continue
		}
		if strings.HasSuffix(zf.Name, "/") || zf.FileInfo().IsDir() {
			continue // directory entry
		}
		if !zf.Mode().IsRegular() {
			continue // skip symlinks / special files
		}
		if strings.Contains(name, "..") {
			return nil, fmt.Errorf("zip 条目路径非法: %q", zf.Name)
		}
		if zf.UncompressedSize64 > uint64(MaxImportFileBytes) {
			return nil, fmt.Errorf("zip 内单文件超过 %d 字节上限: %q", MaxImportFileBytes, name)
		}
		rc, err := zf.Open()
		if err != nil {
			return nil, err
		}
		content, err := io.ReadAll(io.LimitReader(rc, MaxImportFileBytes+1))
		rc.Close()
		if err != nil {
			return nil, err
		}
		if int64(len(content)) > MaxImportFileBytes {
			return nil, fmt.Errorf("zip 内单文件超过 %d 字节上限: %q", MaxImportFileBytes, name)
		}
		total += int64(len(content))
		if total > MaxImportTotalBytes {
			return nil, fmt.Errorf("zip 解压总大小超过 %d 字节上限", MaxImportTotalBytes)
		}
		out = append(out, zipEntry{name: name, content: content})
	}
	return out, nil
}

// normalizeSlashPath cleans a path to forward-slash form, dropping any leading
// slash and a common "./" prefix. Returns "" for empty/dot paths.
func normalizeSlashPath(p string) string {
	p = strings.TrimSpace(p)
	p = strings.ReplaceAll(p, "\\", "/")
	p = strings.TrimPrefix(p, "./")
	p = strings.TrimPrefix(p, "/")
	if p == "" || p == "." {
		return ""
	}
	return p
}

func lastPathSegment(p string) string {
	if p == "" || p == "." {
		return ""
	}
	parts := strings.Split(p, "/")
	return parts[len(parts)-1]
}

func isValidImportDirName(name string) bool {
	if name == "" || len(name) > 100 {
		return false
	}
	for _, r := range name {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-') {
			return false
		}
	}
	return true
}

func appendOnceFailure(list []ImportResult, f ImportResult) []ImportResult {
	for _, x := range list {
		if x.Source == f.Source && x.Status == f.Status {
			return list
		}
	}
	return append(list, f)
}
