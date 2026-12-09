package handler

import (
	"fmt"
	"maps"
	"sort"
	"strings"

	"cyberstrike-ai/internal/config"
)

// AIChannelUpdate edits an existing channel without replacing the channel map.
// An empty ID selects the legacy openai configuration when there are no channels.
// Create adds a brand-new channel (the ID must not already exist); Delete removes
// an existing channel. Neither may be combined with the other.
type AIChannelUpdate struct {
	ChannelID           string  `json:"channel_id"`
	Create              bool    `json:"create,omitempty"`
	Delete              bool    `json:"delete,omitempty"`
	MakeDefault         bool    `json:"make_default,omitempty"`
	// Create 为 true 时允许新建一条当前不存在的通道(ID 规范化后不得与现有通道冲突)。
	// 默认 false 时行为与历史一致:只编辑已存在的通道,找不到就报错。这是「添加渠道」入口
	// (如 enhanced 的 Claude 订阅号/经桥)复用现有保存/校验/应用管线所需的最小接线钩子。
	Create              bool    `json:"create,omitempty"`
	Name                *string `json:"name,omitempty"`
	Provider            *string `json:"provider,omitempty"`
	BaseURL             *string `json:"base_url,omitempty"`
	APIKey              *string `json:"api_key,omitempty"`
	Model               *string `json:"model,omitempty"`
	ImageInput          *string `json:"image_input,omitempty"`
	ContextProfile      *string `json:"context_profile,omitempty"`
	ContextWindow       *int    `json:"context_window,omitempty"`
	MaxTotalTokens      *int    `json:"max_total_tokens,omitempty"`
	MaxCompletionTokens *int    `json:"max_completion_tokens,omitempty"`
}

func (u AIChannelUpdate) merge(cfg *config.Config) (*config.AIConfig, error) {
	if u.Create && u.Delete {
		return nil, fmt.Errorf("不能同时新建与删除通道")
	}
	ai := cfg.AI
	ai.Channels = maps.Clone(ai.Channels)
	if ai.Channels == nil {
		ai.Channels = make(map[string]config.AIChannelConfig)
	}

	// 删除通道：移除指定通道；不允许删到空，删默认通道则自动把默认指到剩余通道。
	if u.Delete {
		id := strings.TrimSpace(u.ChannelID)
		if _, ok := ai.Channels[id]; !ok {
			if norm := config.NormalizeAIChannelID(id); norm != id {
				if _, ok2 := ai.Channels[norm]; ok2 {
					id = norm
				}
			}
		}
		if id == "" {
			return nil, fmt.Errorf("请指定要删除的通道")
		}
		if _, ok := ai.Channels[id]; !ok {
			return nil, fmt.Errorf("通道已不存在，请刷新配置后重试")
		}
		if len(ai.Channels) <= 1 {
			return nil, fmt.Errorf("至少需要保留一个模型通道，无法删除")
		}
		delete(ai.Channels, id)
		if config.NormalizeAIChannelID(ai.DefaultChannel) == id || ai.DefaultChannel == id {
			remaining := make([]string, 0, len(ai.Channels))
			for key := range ai.Channels {
				remaining = append(remaining, key)
			}
			sort.Strings(remaining)
			ai.DefaultChannel = remaining[0]
		}
		return &ai, nil
	}

	id := strings.TrimSpace(u.ChannelID)

	// 新建通道：规范化 ID、拒绝冲突，先建空通道再走下面统一的字段赋值。
	if u.Create {
		if id == "" {
			return nil, fmt.Errorf("请填写通道 ID")
		}
		id = config.NormalizeAIChannelID(id)
		if _, exists := ai.Channels[id]; exists {
			return nil, fmt.Errorf("通道 ID「%s」已存在，请换一个", id)
		}
		ai.Channels[id] = config.AIChannelConfig{Provider: "openai_compatible"}
		if len(ai.Channels) == 1 && strings.TrimSpace(ai.DefaultChannel) == "" {
			ai.DefaultChannel = id
		}
	}

	if id == "" && len(ai.Channels) == 0 {
		ai.EnsureDefaultFromOpenAI(cfg.OpenAI)
		id = ai.DefaultChannel
	}
	ch, ok := ai.Channels[id]
	if !ok && u.Create {
		// 新建通道:规范化 ID(与保存后其它通道同一套命名规则),确保非空且不与现有通道冲突。
		nid := config.NormalizeAIChannelID(id)
		if strings.TrimSpace(id) == "" || nid == "" {
			return nil, fmt.Errorf("请填写通道 ID")
		}
		if ai.Channels == nil {
			ai.Channels = map[string]config.AIChannelConfig{}
		}
		if _, exists := ai.Channels[nid]; exists {
			return nil, fmt.Errorf("通道 %s 已存在，请换一个 ID 或直接编辑它", nid)
		}
		id = nid
		ch = config.AIChannelConfig{Provider: "openai_compatible"}
		ok = true
	}
	if !ok || id == "" {
		return nil, fmt.Errorf("通道已不存在，请刷新配置后重试")
	}
	if u.ImageInput != nil {
		switch strings.TrimSpace(*u.ImageInput) {
		case "", "auto":
			ch.ImageInput = ""
		case "enabled", "disabled":
			ch.ImageInput = strings.TrimSpace(*u.ImageInput)
		default:
			return nil, fmt.Errorf("图片输入模式无效")
		}
	} else if (u.Model != nil && strings.TrimSpace(*u.Model) != ch.Model) ||
		(u.BaseURL != nil && strings.TrimSpace(*u.BaseURL) != ch.BaseURL) ||
		(u.Provider != nil && strings.TrimSpace(*u.Provider) != ch.Provider) {
		ch.ImageInput = ""
	}

	for _, field := range []struct{ target, value *string }{
		{&ch.Name, u.Name},
		{&ch.Provider, u.Provider},
		{&ch.BaseURL, u.BaseURL},
		{&ch.APIKey, u.APIKey},
		{&ch.Model, u.Model},
		{&ch.ContextProfile, u.ContextProfile},
	} {
		if field.value != nil {
			*field.target = strings.TrimSpace(*field.value)
		}
	}
	for _, field := range []struct {
		name          string
		target, value *int
	}{
		{"context_window", &ch.ContextWindow, u.ContextWindow},
		{"max_total_tokens", &ch.MaxTotalTokens, u.MaxTotalTokens},
		{"max_completion_tokens", &ch.MaxCompletionTokens, u.MaxCompletionTokens},
	} {
		if field.value != nil {
			if *field.value < 0 {
				return nil, fmt.Errorf("%s 不能为负数", field.name)
			}
			*field.target = *field.value
		}
	}
	if u.MakeDefault {
		ai.DefaultChannel = id
	}
	ai.Channels[id] = ch
	return &ai, nil
}
