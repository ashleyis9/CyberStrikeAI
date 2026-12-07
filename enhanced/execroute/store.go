package execroute

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// DeviceMeta 是用户对一个执行设备可编辑的元数据(备注名/标签)。
type DeviceMeta struct {
	DisplayName string   `json:"display_name,omitempty"`
	Labels      []string `json:"labels,omitempty"`
}

// Store 持久化执行设备的备注名/标签, 键为设备 ID(节点名或 "vps")。
// 用一个 JSON 文件 + 内存缓存 + 互斥。
type Store struct {
	path string
	mu   sync.RWMutex
	data map[string]DeviceMeta
}

// NewStore 打开(或初始化)一个存储文件。path 为空=纯内存(不落盘)。
func NewStore(path string) (*Store, error) {
	s := &Store{path: path, data: map[string]DeviceMeta{}}
	if path == "" {
		return s, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, fmt.Errorf("读取执行设备存储失败: %w", err)
	}
	if len(b) > 0 {
		if err := json.Unmarshal(b, &s.data); err != nil {
			return nil, fmt.Errorf("解析执行设备存储失败: %w", err)
		}
	}
	return s, nil
}

// All 返回所有设备元数据的拷贝。
func (s *Store) All() map[string]DeviceMeta {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]DeviceMeta, len(s.data))
	for k, v := range s.data {
		out[k] = v
	}
	return out
}

// Set 设置某设备的备注名/标签并落盘。displayName/labels 为零值表示清空该项。
func (s *Store) Set(id string, meta DeviceMeta) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("设备 id 不能为空")
	}
	// 规整标签: 去空、去重、排序。
	meta.Labels = normalizeLabels(meta.Labels)
	s.mu.Lock()
	if meta.DisplayName == "" && len(meta.Labels) == 0 {
		delete(s.data, id)
	} else {
		s.data[id] = meta
	}
	err := s.flushLocked()
	s.mu.Unlock()
	return err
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

func normalizeLabels(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, l := range in {
		l = strings.TrimSpace(l)
		if l == "" || seen[l] {
			continue
		}
		seen[l] = true
		out = append(out, l)
	}
	sort.Strings(out)
	return out
}
