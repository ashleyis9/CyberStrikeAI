package bypass

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// 每个旁路会话(scope)最多保留的轮数(user+assistant 合计),超出丢最早的。
const maxStoredTurnsPerScope = 60

// Turn 是旁路讨论里持久化的一条消息。
type Turn struct {
	Role    string `json:"role"`
	Content string `json:"content"`
	At      int64  `json:"at"` // Unix 毫秒
}

// Session 是一个旁路会话:scope 下的多轮讨论。scope = 某个过程块(内容哈希)或 "conversation"。
type Session struct {
	Label string `json:"label,omitempty"`
	Turns []Turn `json:"turns"`
}

// Store 持久化旁路问答:data[conversationId][scopeId] = *Session。
// 独立于主对话历史存储——旁路讨论不写进主对话,只在这里单独保存、可单独清空。
// 用一个 JSON 文件 + 内存缓存 + 互斥(与 execroute.Store 同风格,enhanced 层自持久化,不碰主库)。
type Store struct {
	path string
	mu   sync.Mutex
	data map[string]map[string]*Session
}

// NewStore 打开(或初始化)存储文件。path 为空=纯内存(不落盘)。
func NewStore(path string) (*Store, error) {
	s := &Store{path: path, data: map[string]map[string]*Session{}}
	if path == "" {
		return s, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, fmt.Errorf("读取旁路问答存储失败: %w", err)
	}
	if len(b) > 0 {
		if err := json.Unmarshal(b, &s.data); err != nil {
			return nil, fmt.Errorf("解析旁路问答存储失败: %w", err)
		}
	}
	if s.data == nil {
		s.data = map[string]map[string]*Session{}
	}
	return s, nil
}

func normKey(s string) string { return strings.TrimSpace(s) }

// Get 返回某 scope 已存的会话轮次拷贝(不存在返回空切片)。
func (s *Store) Get(conversationID, scopeID string) []Turn {
	conversationID, scopeID = normKey(conversationID), normKey(scopeID)
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := s.data[conversationID][scopeID]
	if sess == nil {
		return nil
	}
	out := make([]Turn, len(sess.Turns))
	copy(out, sess.Turns)
	return out
}

// Save 覆盖写入某 scope 的会话轮次(裁到上限)并落盘。conversationID 为空=不持久化(直接返回)。
func (s *Store) Save(conversationID, scopeID, label string, turns []Turn) error {
	conversationID, scopeID = normKey(conversationID), normKey(scopeID)
	if conversationID == "" || scopeID == "" {
		return nil
	}
	if len(turns) > maxStoredTurnsPerScope {
		turns = turns[len(turns)-maxStoredTurnsPerScope:]
	}
	s.mu.Lock()
	if s.data[conversationID] == nil {
		s.data[conversationID] = map[string]*Session{}
	}
	cp := make([]Turn, len(turns))
	copy(cp, turns)
	s.data[conversationID][scopeID] = &Session{Label: strings.TrimSpace(label), Turns: cp}
	err := s.flushLocked()
	s.mu.Unlock()
	return err
}

// Clear 清空某 scope;scopeID 为空=清空该会话下全部旁路讨论。返回被清掉的 scope 数。
func (s *Store) Clear(conversationID, scopeID string) (int, error) {
	conversationID, scopeID = normKey(conversationID), normKey(scopeID)
	if conversationID == "" {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	scopes := s.data[conversationID]
	if scopes == nil {
		return 0, nil
	}
	n := 0
	if scopeID == "" {
		n = len(scopes)
		delete(s.data, conversationID)
	} else if _, ok := scopes[scopeID]; ok {
		delete(scopes, scopeID)
		n = 1
		if len(scopes) == 0 {
			delete(s.data, conversationID)
		}
	}
	if n == 0 {
		return 0, nil
	}
	return n, s.flushLocked()
}

// ListScopes 返回某会话下所有 scope 的概览(id + label + 轮数),按 label 排序。供"回看/管理"用。
func (s *Store) ListScopes(conversationID string) []map[string]interface{} {
	conversationID = normKey(conversationID)
	s.mu.Lock()
	defer s.mu.Unlock()
	scopes := s.data[conversationID]
	out := make([]map[string]interface{}, 0, len(scopes))
	for id, sess := range scopes {
		out = append(out, map[string]interface{}{
			"scopeId": id,
			"label":   sess.Label,
			"turns":   len(sess.Turns),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return fmt.Sprint(out[i]["label"]) < fmt.Sprint(out[j]["label"])
	})
	return out
}

func (s *Store) flushLocked() error {
	if s.path == "" {
		return nil
	}
	b, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}
