package database

import (
	"fmt"
	"strings"
	"time"
)

// AIChannelUsageRow 是 ai_channel_usage_log 的一行(enhanced/ai 每次调用的真实用量)。
type AIChannelUsageRow struct {
	ID               int64     `json:"id"`
	ChannelID        string    `json:"channelId"`
	Model            string    `json:"model"`
	ConversationID   string    `json:"conversationId"`
	PromptTokens     int64     `json:"promptTokens"`
	CompletionTokens int64     `json:"completionTokens"`
	TotalTokens      int64     `json:"totalTokens"`
	Cost             float64   `json:"cost"`
	CreatedAt        time.Time `json:"createdAt"`
}

// InsertAIChannelUsage 追加一条渠道调用用量记录。
func (db *DB) InsertAIChannelUsage(at time.Time, channelID, model, conversationID string, prompt, completion, total int, cost float64) error {
	if db == nil {
		return fmt.Errorf("database is nil")
	}
	if at.IsZero() {
		at = time.Now()
	}
	_, err := db.Exec(`INSERT INTO ai_channel_usage_log
(channel_id, model, conversation_id, prompt_tokens, completion_tokens, total_tokens, cost, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		strings.TrimSpace(channelID), strings.TrimSpace(model), strings.TrimSpace(conversationID),
		prompt, completion, total, cost, at)
	if err != nil {
		return fmt.Errorf("写入AI渠道用量失败: %w", err)
	}
	return nil
}

// ListAIChannelUsage 按时间倒序读取最近用量(channelID 为空=全部; limit 默认50, 上限500)。
func (db *DB) ListAIChannelUsage(channelID string, limit int) ([]AIChannelUsageRow, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	q := `SELECT id, channel_id, model, conversation_id, prompt_tokens, completion_tokens, total_tokens, cost, created_at FROM ai_channel_usage_log`
	args := []interface{}{}
	if c := strings.TrimSpace(channelID); c != "" {
		q += ` WHERE channel_id = ?`
		args = append(args, c)
	}
	q += ` ORDER BY created_at DESC, id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := db.Query(q, args...)
	if err != nil {
		return nil, fmt.Errorf("查询AI渠道用量失败: %w", err)
	}
	defer rows.Close()
	out := []AIChannelUsageRow{}
	for rows.Next() {
		var r AIChannelUsageRow
		var created string
		if err := rows.Scan(&r.ID, &r.ChannelID, &r.Model, &r.ConversationID, &r.PromptTokens, &r.CompletionTokens, &r.TotalTokens, &r.Cost, &created); err != nil {
			return nil, fmt.Errorf("扫描AI渠道用量失败: %w", err)
		}
		r.CreatedAt = parseModelTokenUsageTime(created)
		out = append(out, r)
	}
	return out, rows.Err()
}
