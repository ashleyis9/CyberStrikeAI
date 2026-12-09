package knowledge

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"go.uber.org/zap"
)

// 导入限额，防止资源耗尽 / zip 炸弹。
const (
	importMaxFiles        = 1000             // 最多导入的 .md 条目数（展开 zip 后）
	importMaxFileBytes    = 5 * 1024 * 1024  // 单个 .md 最大字节
	importMaxTotalBytes   = 50 * 1024 * 1024 // 展开后总字节上限
	importMaxZipEntries   = 5000             // 单个 zip 内最多遍历的条目数
	importDefaultCategory = "未分类"
)

// ImportInput 为一个上传的文件（.md 或 .zip），Data 为其原始字节。
type ImportInput struct {
	Name string
	Data []byte
}

// ImportOptions 控制批量导入行为。
type ImportOptions struct {
	// DefaultCategory 顶层（无子目录）条目的分类；为空时用“未分类”。
	DefaultCategory string
	// Overwrite 为 true 时覆盖已存在的同名文件；否则跳过。
	Overwrite bool
}

// ImportFileResult 单个知识文件的导入结果。
type ImportFileResult struct {
	Source   string `json:"source"`   // 来源文件名（含 zip 内相对路径）
	Category string `json:"category"` // 落库分类
	Title    string `json:"title"`    // 标题
	Status   string `json:"status"`   // created | overwritten | skipped | failed
	Message  string `json:"message,omitempty"`
}

// ImportSummary 批量导入汇总。
type ImportSummary struct {
	Total       int                `json:"total"`
	Created     int                `json:"created"`
	Overwritten int                `json:"overwritten"`
	Skipped     int                `json:"skipped"`
	Failed      int                `json:"failed"`
	Changed     bool               `json:"changed"` // 是否有文件写入磁盘（需要后续 scan+index）
	Results     []ImportFileResult `json:"results"`
}

// mdEntry 为展开后的单条待写入知识。
type mdEntry struct {
	source   string
	category string
	title    string
	content  []byte
}

// ImportFiles 将上传的 .md / .zip 批量落到 base_path/<分类>/<标题>.md。
// 分类规则：zip 内含子目录时取第一层目录名作为分类；无子目录的 .md 用 DefaultCategory。
// 仅写入磁盘并返回结果；入库+索引由调用方在之后执行 ScanKnowledgeBase + 索引。
func (m *Manager) ImportFiles(files []ImportInput, opts ImportOptions) (*ImportSummary, error) {
	if m.basePath == "" {
		return nil, fmt.Errorf("知识库路径未配置")
	}
	defaultCat := strings.TrimSpace(opts.DefaultCategory)
	if defaultCat == "" {
		defaultCat = importDefaultCategory
	}

	// 1. 展开为 mdEntry 列表（解析 zip、过滤非 .md、限额校验）。
	var entries []mdEntry
	var total int64
	fail := func(results []ImportFileResult, source, msg string) []ImportFileResult {
		return append(results, ImportFileResult{Source: source, Status: "failed", Message: msg})
	}
	var preResults []ImportFileResult

	for _, f := range files {
		lower := strings.ToLower(strings.TrimSpace(f.Name))
		switch {
		case strings.HasSuffix(lower, ".zip"):
			zr, err := zip.NewReader(bytes.NewReader(f.Data), int64(len(f.Data)))
			if err != nil {
				preResults = fail(preResults, f.Name, "zip 解析失败: "+err.Error())
				continue
			}
			count := 0
			for _, zf := range zr.File {
				count++
				if count > importMaxZipEntries {
					preResults = fail(preResults, f.Name, fmt.Sprintf("zip 条目超过上限 %d，已停止", importMaxZipEntries))
					break
				}
				if zf.FileInfo().IsDir() || !strings.HasSuffix(strings.ToLower(zf.Name), ".md") {
					continue
				}
				if zf.UncompressedSize64 > importMaxFileBytes {
					preResults = fail(preResults, zf.Name, fmt.Sprintf("单文件超过 %d 字节", importMaxFileBytes))
					continue
				}
				rc, err := zf.Open()
				if err != nil {
					preResults = fail(preResults, zf.Name, "读取失败: "+err.Error())
					continue
				}
				content, err := io.ReadAll(io.LimitReader(rc, importMaxFileBytes+1))
				rc.Close()
				if err != nil {
					preResults = fail(preResults, zf.Name, "读取失败: "+err.Error())
					continue
				}
				if int64(len(content)) > importMaxFileBytes {
					preResults = fail(preResults, zf.Name, fmt.Sprintf("单文件超过 %d 字节", importMaxFileBytes))
					continue
				}
				cat, title, ok, reason := deriveCategoryTitle(zf.Name, defaultCat)
				if !ok {
					preResults = fail(preResults, zf.Name, reason)
					continue
				}
				total += int64(len(content))
				entries = append(entries, mdEntry{source: zf.Name, category: cat, title: title, content: content})
			}
		case strings.HasSuffix(lower, ".md"):
			if int64(len(f.Data)) > importMaxFileBytes {
				preResults = fail(preResults, f.Name, fmt.Sprintf("单文件超过 %d 字节", importMaxFileBytes))
				continue
			}
			// 单个 .md 没有目录信息，用默认分类；文件名即标题。
			cat, title, ok, reason := deriveCategoryTitle(filepath.Base(f.Name), defaultCat)
			if !ok {
				preResults = fail(preResults, f.Name, reason)
				continue
			}
			total += int64(len(f.Data))
			entries = append(entries, mdEntry{source: f.Name, category: cat, title: title, content: f.Data})
		default:
			preResults = fail(preResults, f.Name, "仅支持 .md 或 .zip")
		}
	}

	if len(entries) > importMaxFiles {
		return nil, fmt.Errorf("待导入知识条目 %d 超过上限 %d", len(entries), importMaxFiles)
	}
	if total > importMaxTotalBytes {
		return nil, fmt.Errorf("待导入内容总大小超过上限 %d 字节", importMaxTotalBytes)
	}

	// 2. 逐条写盘（带越界防护与覆盖策略）。
	summary := &ImportSummary{Results: preResults}
	for _, e := range entries {
		res := ImportFileResult{Source: e.source, Category: e.category, Title: e.title}
		targetPath, err := m.safeItemPath(e.category, e.title)
		if err != nil {
			res.Status = "failed"
			res.Message = err.Error()
			summary.Results = append(summary.Results, res)
			continue
		}
		_, statErr := os.Stat(targetPath)
		existed := statErr == nil
		if existed && !opts.Overwrite {
			res.Status = "skipped"
			res.Message = "同名已存在，未覆盖"
			summary.Results = append(summary.Results, res)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
			res.Status = "failed"
			res.Message = "创建目录失败: " + err.Error()
			summary.Results = append(summary.Results, res)
			continue
		}
		if err := os.WriteFile(targetPath, e.content, 0o644); err != nil {
			res.Status = "failed"
			res.Message = "写入失败: " + err.Error()
			summary.Results = append(summary.Results, res)
			continue
		}
		summary.Changed = true
		if existed {
			res.Status = "overwritten"
		} else {
			res.Status = "created"
		}
		summary.Results = append(summary.Results, res)
	}

	for _, r := range summary.Results {
		summary.Total++
		switch r.Status {
		case "created":
			summary.Created++
		case "overwritten":
			summary.Overwritten++
		case "skipped":
			summary.Skipped++
		default:
			summary.Failed++
		}
	}
	if m.logger != nil {
		m.logger.Info("知识库批量导入完成",
			zap.Int("total", summary.Total),
			zap.Int("created", summary.Created),
			zap.Int("overwritten", summary.Overwritten),
			zap.Int("skipped", summary.Skipped),
			zap.Int("failed", summary.Failed),
		)
	}
	return summary, nil
}

// deriveCategoryTitle 从（可能含目录的）名字推断分类与标题。
// 取第一层目录名为分类（自动归类）；无目录时用默认分类。标题=去掉 .md 的文件名。
func deriveCategoryTitle(name, defaultCat string) (category, title string, ok bool, reason string) {
	// zip 内路径统一用 "/"；本地单文件已取 Base，无分隔符。
	clean := strings.TrimLeft(strings.ReplaceAll(name, "\\", "/"), "/")
	parts := strings.Split(clean, "/")
	// 过滤空段。
	var segs []string
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			segs = append(segs, p)
		}
	}
	if len(segs) == 0 {
		return "", "", false, "空文件名"
	}
	base := segs[len(segs)-1]
	title = strings.TrimSuffix(base, filepath.Ext(base))
	title = strings.TrimSpace(title)
	if title == "" {
		return "", "", false, "空标题"
	}
	category = defaultCat
	if len(segs) >= 2 {
		category = strings.TrimSpace(segs[0])
	}
	if category == "" {
		category = defaultCat
	}
	// 组件级安全校验（不得含分隔符 / .. ）。
	if !safeComponent(category) {
		return "", "", false, "非法分类名: " + category
	}
	if !safeComponent(title) {
		return "", "", false, "非法标题: " + title
	}
	return category, title, true, ""
}

// safeComponent 校验单个路径组件安全（无分隔符、无 .. 、非空）。
func safeComponent(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	if strings.ContainsAny(s, "/\\") {
		return false
	}
	if strings.Contains(s, "..") {
		return false
	}
	return true
}

// safeItemPath 组装并校验目标路径必须落在 base_path 内（纵深防御）。
func (m *Manager) safeItemPath(category, title string) (string, error) {
	target := filepath.Join(m.basePath, category, title+".md")
	absBase, err := filepath.Abs(m.basePath)
	if err != nil {
		return "", fmt.Errorf("解析知识库路径失败: %w", err)
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return "", fmt.Errorf("解析目标路径失败: %w", err)
	}
	rel, err := filepath.Rel(absBase, absTarget)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("目标路径越界: %s", target)
	}
	return target, nil
}
