// Package ai 是阶段三"AI 自动择优分配"薄层:在 ai.channels 已配置的多个模型渠道间,
// 按任务类型标签 + 成本权重 + 所需上下文窗口挑选一个"最优"渠道。
//
// 设计原则(与阶段一/二一致,主干只读、增量外挂):
//   - 纯配置驱动的本地评分函数,不发起任何网络请求,不读取/缓存任何真实用量或账单数据。
//   - 只在 internal/handler/agent.go 暴露的唯一钩子 EnhancedChannelSelector 接入,
//     钩子未安装或本层未启用时,行为与接入前完全一致(回落到 ai.default_channel)。
//   - 失败/候选为空一律返回 ok=false,调用方据此回落默认通道,不会导致请求失败。
package ai

import (
	"sort"
	"strings"

	"cyberstrike-ai/internal/config"
)

// 内置任务类型标签,供 enhanced/config/ai_router.yaml 的 profiles[].task_tags 及
// /enhanced/ai/select 的 taskType 参数使用。标签是自由文本,这里只是约定俗成的几个,
// 不做强校验——渠道画像可以写任意自定义标签,路由时按原文大小写不敏感比对。
const (
	TaskRecon     = "recon"      // 侦察/信息收集类工具调用, 偏好便宜/快的模型
	TaskExploit   = "exploit"    // 漏洞利用/攻击链构造, 偏好能力强的模型
	TaskReport    = "report"     // 报告/文档生成, 偏好长上下文模型
	TaskDeepThink = "deep_think" // 复杂推理/多步规划, 偏好推理能力强的模型
	TaskCheap     = "cheap"      // 显式要求最省钱的渠道
	TaskDefault   = "default"    // 未指定任务类型时的兜底标签
)

// ChannelProfile 描述某个 ai.channels.<id> 在"择优分配"里的画像。
// ChannelID 必须与 config.yaml 里 ai.channels 的 key 对应(大小写/下划线由
// config.NormalizeAIChannelID 统一规整后再比较,因此 "GPT_Fast" 与 "gpt-fast" 视为同一渠道)。
type ChannelProfile struct {
	ChannelID string `yaml:"channel_id" json:"channelId"`
	// TaskTags 列出该渠道适合承接的任务类型标签(见上面的 Task* 常量,或自定义值)。
	TaskTags []string `yaml:"task_tags,omitempty" json:"taskTags,omitempty"`
	// CostWeight 是相对成本权重,默认 1.0;越小越便宜,择优时同等条件下优先选更便宜的。
	// 阶段六 item5: 当启用真实用量计费(配置了单价 + 账本已有该渠道用量)时, 会用"实测每次调用
	// 成本"动态覆盖本字段; 二者都没有时仍用本手填值。
	CostWeight float64 `yaml:"cost_weight,omitempty" json:"costWeight,omitempty"`
	// Priority 是同成本下的平局决胜分,越大越优先(例如同样便宜时强制偏好某渠道)。
	Priority int `yaml:"priority,omitempty" json:"priority,omitempty"`
	// InputPricePer1K / OutputPricePer1K 是该渠道每 1K token 的单价(货币单位任意, 只要全渠道
	// 口径一致即可; 阶段六 item5)。配置后, 择优成本 = 单价 × 实测平均每次调用 token 数。
	InputPricePer1K  float64 `yaml:"input_price_per_1k,omitempty" json:"inputPricePer1k,omitempty"`
	OutputPricePer1K float64 `yaml:"output_price_per_1k,omitempty" json:"outputPricePer1k,omitempty"`
}

// RouterConfig 是"择优分配"薄层的全部运行时状态。
type RouterConfig struct {
	// Enabled 为 false 时 SelectBestChannel 总是返回 ok=false(相当于本层完全不介入)。
	Enabled bool `yaml:"enabled" json:"enabled"`
	// Profiles 给参与择优的渠道打标签;未在此列出的渠道仍可参与择优(走默认权重),
	// 只是不会因任务标签命中而被优先选中。
	Profiles []ChannelProfile `yaml:"profiles,omitempty" json:"profiles,omitempty"`
	// TaskDefaults 为某个任务类型强制指定一个优先渠道(若该渠道当前可用才生效,
	// 否则仍退回按评分排序的候选池第一名)。键是任务类型标签,值是 channel_id。
	TaskDefaults map[string]string `yaml:"task_defaults,omitempty" json:"taskDefaults,omitempty"`
}

type candidate struct {
	id         string
	costWeight float64
	priority   int
}

// SelectBestChannel 在 cfg.AI.Channels 范围内,依据任务类型标签、所需上下文窗口与成本权重
// 挑选一个"最优"渠道 ID。
//
// 规则:
//  1. 跳过未配置 api_key 且未配置 base_url 的渠道(视为占位/未启用)。
//  2. requiredContextWindow>0 时,过滤掉已知上下文窗口(AIChannelConfig.ContextWindow>0)
//     小于需求的渠道;上下文窗口未知(<=0)的渠道不因此被过滤,交由截断/压缩机制兜底。
//  3. 优先用 profiles 里 task_tags 命中 taskType 的渠道子集;命中为空则退回全部候选。
//  4. 候选按 CostWeight 升序(默认 1.0)、Priority 降序、channel ID 字典序排序取第一个。
//  5. 若 task_defaults[taskType] 指定的渠道本身在候选池中,优先直接采用(前提是它通过了
//     第 1/2 步的可用性与上下文窗口过滤)。
//
// router.Enabled=false、没有任何已配置渠道、或过滤后候选为空,均返回 ok=false。
func SelectBestChannel(cfg *config.Config, router RouterConfig, taskType string, requiredContextWindow int) (string, bool) {
	return SelectBestChannelWithCost(cfg, router, taskType, requiredContextWindow, nil)
}

// SelectBestChannelWithCost 与 SelectBestChannel 相同, 但多一个可选的动态成本提供者 costOf
// (阶段六 item5)。当 costOf(id) 返回 ok=true 时, 用它(实测每次调用成本)覆盖该渠道的
// 手填 cost_weight; 返回 ok=false 的渠道仍用手填值。costOf 为 nil 时行为与 SelectBestChannel 一致。
func SelectBestChannelWithCost(cfg *config.Config, router RouterConfig, taskType string, requiredContextWindow int, costOf func(channelID string) (float64, bool)) (string, bool) {
	if cfg == nil || !router.Enabled || len(cfg.AI.Channels) == 0 {
		return "", false
	}
	taskType = strings.ToLower(strings.TrimSpace(taskType))
	if taskType == "" {
		taskType = TaskDefault
	}

	profileByID := make(map[string]ChannelProfile, len(router.Profiles))
	for _, p := range router.Profiles {
		id := config.NormalizeAIChannelID(p.ChannelID)
		profileByID[id] = p
	}

	var tagged, all []candidate
	for id, ch := range cfg.AI.Channels {
		id = config.NormalizeAIChannelID(id)
		if strings.TrimSpace(ch.APIKey) == "" && strings.TrimSpace(ch.BaseURL) == "" {
			continue // 占位渠道(未填 key/地址), 不参与择优
		}
		if requiredContextWindow > 0 && ch.ContextWindow > 0 && ch.ContextWindow < requiredContextWindow {
			continue
		}
		profile, hasProfile := profileByID[id]
		cw, pr := 1.0, 0
		if hasProfile {
			if profile.CostWeight > 0 {
				cw = profile.CostWeight
			}
			pr = profile.Priority
		}
		// 阶段六 item5: 有实测成本则用它动态覆盖手填 cost_weight。
		if costOf != nil {
			if dyn, ok := costOf(id); ok && dyn > 0 {
				cw = dyn
			}
		}
		c := candidate{id: id, costWeight: cw, priority: pr}
		all = append(all, c)
		if hasProfile && taskType != TaskDefault && containsTag(profile.TaskTags, taskType) {
			tagged = append(tagged, c)
		}
	}

	pool := tagged
	if len(pool) == 0 {
		pool = all
	}
	if len(pool) == 0 {
		return "", false
	}

	sort.SliceStable(pool, func(i, j int) bool {
		if pool[i].costWeight != pool[j].costWeight {
			return pool[i].costWeight < pool[j].costWeight
		}
		if pool[i].priority != pool[j].priority {
			return pool[i].priority > pool[j].priority
		}
		return pool[i].id < pool[j].id
	})

	if want := strings.TrimSpace(router.TaskDefaults[taskType]); want != "" {
		wantID := config.NormalizeAIChannelID(want)
		for _, c := range pool {
			if c.id == wantID {
				return c.id, true
			}
		}
	}

	return pool[0].id, true
}

func containsTag(tags []string, tag string) bool {
	for _, t := range tags {
		if strings.EqualFold(strings.TrimSpace(t), tag) {
			return true
		}
	}
	return false
}
