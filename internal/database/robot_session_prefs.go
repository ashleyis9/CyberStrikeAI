package database

import (
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// RobotSessionPrefs 机器人会话级 AI 渠道 / 思考模式覆盖（由「渠道」「思考」指令设置）。
// 独立于 RobotSessionBinding（会话/角色/代理模式）存储：换对话、重新绑定账号都不清空这里的选择；
// 三个字段空串均表示“不覆盖，跟随渠道/系统默认配置”，语义与 Web 端 ChatRequest.aiChannelId /
// ChatRequest.reasoning 留空一致。
type RobotSessionPrefs struct {
	SessionKey      string
	AIChannelID     string
	ReasoningMode   string
	ReasoningEffort string
	UpdatedAt       time.Time
}

// GetRobotSessionPrefs 按 session_key 获取机器人会话的渠道/思考偏好；不存在时返回 (nil, nil)。
func (db *DB) GetRobotSessionPrefs(sessionKey string) (*RobotSessionPrefs, error) {
	sessionKey = strings.TrimSpace(sessionKey)
	if sessionKey == "" {
		return nil, nil
	}
	var p RobotSessionPrefs
	var updatedAt string
	err := db.QueryRow(
		"SELECT session_key, ai_channel_id, reasoning_mode, reasoning_effort, updated_at FROM robot_session_prefs WHERE session_key = ?",
		sessionKey,
	).Scan(&p.SessionKey, &p.AIChannelID, &p.ReasoningMode, &p.ReasoningEffort, &updatedAt)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, fmt.Errorf("查询机器人会话渠道/思考偏好失败: %w", err)
	}
	if t, e := time.Parse("2006-01-02 15:04:05.999999999-07:00", updatedAt); e == nil {
		p.UpdatedAt = t
	} else if t, e := time.Parse("2006-01-02 15:04:05", updatedAt); e == nil {
		p.UpdatedAt = t
	} else {
		p.UpdatedAt, _ = time.Parse(time.RFC3339, updatedAt)
	}
	return &p, nil
}

// UpsertRobotSessionPrefs 写入或更新机器人会话的渠道/思考偏好。三个字段均可为空（表示不覆盖）。
func (db *DB) UpsertRobotSessionPrefs(sessionKey, aiChannelID, reasoningMode, reasoningEffort string) error {
	sessionKey = strings.TrimSpace(sessionKey)
	if sessionKey == "" {
		return nil
	}
	aiChannelID = strings.TrimSpace(aiChannelID)
	reasoningMode = strings.TrimSpace(reasoningMode)
	reasoningEffort = strings.TrimSpace(reasoningEffort)
	_, err := db.Exec(`
		INSERT INTO robot_session_prefs (session_key, ai_channel_id, reasoning_mode, reasoning_effort, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(session_key) DO UPDATE SET
			ai_channel_id = excluded.ai_channel_id,
			reasoning_mode = excluded.reasoning_mode,
			reasoning_effort = excluded.reasoning_effort,
			updated_at = excluded.updated_at
	`, sessionKey, aiChannelID, reasoningMode, reasoningEffort, time.Now())
	if err != nil {
		return fmt.Errorf("写入机器人会话渠道/思考偏好失败: %w", err)
	}
	return nil
}
