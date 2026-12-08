package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"cyberstrike-ai/internal/audit"
	"cyberstrike-ai/internal/config"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// maxImportContentBytes 限制单次导入文件体积，避免超大文件撑爆内存。
const maxImportContentBytes = 1 << 20 // 1 MiB

// maxImportServers 限制单次导入的服务器数量。
const maxImportServers = 200

// ImportExternalMCPRequest 从配置文件批量导入外部 MCP 的请求。
// content 是上传文件的原始文本（JSON），解析与规范化全部在后端完成；
// overwrite=true 时才覆盖同名的已有配置，否则同名项被跳过并在结果中提示。
type ImportExternalMCPRequest struct {
	Content   string `json:"content"`
	Overwrite bool   `json:"overwrite"`
}

// ImportItemError 描述单个条目被跳过或导入失败的原因。
type ImportItemError struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// ImportExternalMCPResult 批量导入结果汇总。
type ImportExternalMCPResult struct {
	Imported  []string          `json:"imported"`  // 成功写入的服务名
	Skipped   []ImportItemError `json:"skipped"`   // 同名未覆盖而跳过
	Failed    []ImportItemError `json:"failed"`    // 校验失败
	Conflicts []string          `json:"conflicts"` // 已存在的服务名（供前端询问是否覆盖）
	Total     int               `json:"total"`     // 文件中解析出的条目总数
	Message   string            `json:"message"`
}

// ImportExternalMCP 从上传的配置文件批量导入外部 MCP。
//
// 支持的文件格式（均为 JSON）：
//   - {"mcpServers": {"name": {...}, ...}}  —— Claude Desktop / Cursor / VS Code 等客户端的常见格式
//   - {"servers": {"name": {...}, ...}}      —— 平台自身 external_mcp 段的格式
//   - {"name": {...}, ...}                   —— 直接以服务名为键的映射
//   - [{"name": "x", ...}, ...]              —— 数组格式，每项带 name 字段
//
// 安全边界：导入只做"配置登记"，上传内容一律当数据；stdio 的 command
// 不会在导入阶段执行——所有导入项默认停用（external_mcp_enable=false），
// 需用户在列表里手动"启动"时才由平台按既有逻辑拉起。内置工具编译进程序，
// 无法从文件添加，本接口只针对外部 MCP。
func (h *ExternalMCPHandler) ImportExternalMCP(c *gin.Context) {
	var req ImportExternalMCPRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的请求参数: " + err.Error()})
		return
	}

	content := strings.TrimSpace(req.Content)
	if content == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "文件内容为空"})
		return
	}
	if len(content) > maxImportContentBytes {
		c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("文件过大（上限 %d KB）", maxImportContentBytes/1024)})
		return
	}

	servers, err := parseImportServers(content)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if len(servers) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "未从文件中解析出任何 MCP 配置"})
		return
	}
	if len(servers) > maxImportServers {
		c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("配置数量过多（%d），单次导入上限 %d", len(servers), maxImportServers)})
		return
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	if h.config.ExternalMCP.Servers == nil {
		h.config.ExternalMCP.Servers = make(map[string]config.ExternalMCPServerConfig)
	}
	existing := h.manager.GetConfigs()

	result := ImportExternalMCPResult{Total: len(servers)}
	applied := 0

	// 稳定顺序，便于结果可读与测试。
	names := make([]string, 0, len(servers))
	for name := range servers {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		cfg := servers[name]
		trimmed := strings.TrimSpace(name)
		if trimmed == "" {
			result.Failed = append(result.Failed, ImportItemError{Name: name, Reason: "服务名不能为空"})
			continue
		}

		if err := h.validateConfig(cfg); err != nil {
			result.Failed = append(result.Failed, ImportItemError{Name: name, Reason: err.Error()})
			continue
		}

		prev, exists := existing[name]
		if exists {
			result.Conflicts = append(result.Conflicts, name)
			if !req.Overwrite {
				result.Skipped = append(result.Skipped, ImportItemError{Name: name, Reason: "已存在，未勾选覆盖"})
				continue
			}
			// 覆盖已有项：保留原有启用状态，不擅自启停。
			cfg.ExternalMCPEnable = prev.ExternalMCPEnable
			cfg.Disabled = !prev.ExternalMCPEnable
		} else {
			// 新导入项默认停用，导入阶段不拉起任何进程/连接。
			cfg.ExternalMCPEnable = false
			cfg.Disabled = true
		}

		// 展开 ${VAR} 环境变量，与单条添加保持一致。
		config.ExpandConfigEnv(&cfg)

		if err := h.manager.AddOrUpdateConfig(name, cfg); err != nil {
			result.Failed = append(result.Failed, ImportItemError{Name: name, Reason: err.Error()})
			continue
		}
		h.config.ExternalMCP.Servers[name] = cfg
		result.Imported = append(result.Imported, name)
		applied++
	}

	// 仅在确有写入时落盘一次。
	if applied > 0 {
		if err := h.saveConfig(); err != nil {
			h.logger.Error("导入后保存配置失败", zap.Error(err))
			c.JSON(http.StatusInternalServerError, gin.H{"error": "保存配置失败: " + err.Error()})
			return
		}
	}

	result.Message = fmt.Sprintf("成功 %d，跳过 %d，失败 %d",
		len(result.Imported), len(result.Skipped), len(result.Failed))

	h.logger.Info("批量导入外部MCP",
		zap.Int("imported", len(result.Imported)),
		zap.Int("skipped", len(result.Skipped)),
		zap.Int("failed", len(result.Failed)))
	if h.audit != nil {
		h.audit.Record(c, audit.Entry{
			Category:     "external_mcp",
			Action:       "import",
			Result:       "success",
			ResourceType: "external_mcp",
			ResourceID:   strings.Join(result.Imported, ","),
			Message:      "从文件批量导入外部 MCP：" + result.Message,
		})
	}

	c.JSON(http.StatusOK, result)
}

// parseImportServers 把上传文件的原始文本规范化为 name -> 配置 的映射。
// 兼容 mcpServers 包裹、servers 包裹、裸映射、数组四种常见形态，
// 并把非官方的 transport 字段翻译成官方 type 字段。
func parseImportServers(content string) (map[string]config.ExternalMCPServerConfig, error) {
	var root interface{}
	if err := json.Unmarshal([]byte(content), &root); err != nil {
		return nil, fmt.Errorf("JSON 解析失败: %s", err.Error())
	}

	switch node := root.(type) {
	case map[string]interface{}:
		// 优先识别 mcpServers / servers 包裹层。
		for _, key := range []string{"mcpServers", "servers"} {
			if inner, ok := node[key]; ok {
				if m, ok := inner.(map[string]interface{}); ok {
					return decodeServerMap(m)
				}
				return nil, fmt.Errorf("%q 字段必须是对象", key)
			}
		}
		// 否则把整个对象当作 name -> 配置 的映射。
		return decodeServerMap(node)
	case []interface{}:
		return decodeServerArray(node)
	default:
		return nil, fmt.Errorf("不支持的配置结构，顶层应为对象或数组")
	}
}

// decodeServerMap 把 name -> 原始值 的映射解析为平台配置。
func decodeServerMap(raw map[string]interface{}) (map[string]config.ExternalMCPServerConfig, error) {
	out := make(map[string]config.ExternalMCPServerConfig, len(raw))
	for name, value := range raw {
		cfg, err := decodeServerConfig(value)
		if err != nil {
			return nil, fmt.Errorf("%q: %s", name, err.Error())
		}
		out[name] = cfg
	}
	return out, nil
}

// decodeServerArray 把数组形态（每项带 name）解析为平台配置。
func decodeServerArray(raw []interface{}) (map[string]config.ExternalMCPServerConfig, error) {
	out := make(map[string]config.ExternalMCPServerConfig, len(raw))
	for i, value := range raw {
		obj, ok := value.(map[string]interface{})
		if !ok {
			return nil, fmt.Errorf("第 %d 项必须是对象", i+1)
		}
		name, _ := obj["name"].(string)
		if strings.TrimSpace(name) == "" {
			return nil, fmt.Errorf("第 %d 项缺少 name 字段", i+1)
		}
		cfg, err := decodeServerConfig(obj)
		if err != nil {
			return nil, fmt.Errorf("%q: %s", name, err.Error())
		}
		out[name] = cfg
	}
	return out, nil
}

// decodeServerConfig 把单个条目的原始值映射到 ExternalMCPServerConfig，
// 过程中处理 transport->type 的兼容，并剔除导入阶段不应由文件决定的启用字段。
func decodeServerConfig(value interface{}) (config.ExternalMCPServerConfig, error) {
	var cfg config.ExternalMCPServerConfig
	obj, ok := value.(map[string]interface{})
	if !ok {
		return cfg, fmt.Errorf("配置必须是对象")
	}

	// 复制一份以便改写，不影响调用方。
	normalized := make(map[string]interface{}, len(obj))
	for k, v := range obj {
		normalized[k] = v
	}
	// transport 是部分客户端的别名，官方字段是 type。
	if _, hasType := normalized["type"]; !hasType {
		if tr, ok := normalized["transport"].(string); ok && tr != "" {
			normalized["type"] = tr
		}
	}
	delete(normalized, "transport")
	// 启用状态不由导入文件决定，统一由导入逻辑设置（默认停用）。
	delete(normalized, "external_mcp_enable")

	buf, err := json.Marshal(normalized)
	if err != nil {
		return cfg, fmt.Errorf("序列化失败: %s", err.Error())
	}
	if err := json.Unmarshal(buf, &cfg); err != nil {
		return cfg, fmt.Errorf("字段不匹配: %s", err.Error())
	}
	return cfg, nil
}
