// Package reflector 是 CyberStrike 二开 enhanced 层的"防卡死"反思/熔断组件
// (定稿方案 v2 §4/§7, 阶段四第 1 块)。
//
// 设计定位 (参考 PentAGI 的反思循环): 挂在 Agent 执行循环"之外"的一层观察者,
// 不介入模型决策, 只根据最近一段动作序列判定是否出现"原地打转 / 无进展 / 错误连发",
// 给出三种裁决: 继续 (Continue) / 换策略 (ChangeStrategy) / 熔断停止 (Halt)。
//
// 本文件是纯库: 无网络请求、无全局状态、不 import 主循环的任何包。
// 由调用方 (HTTP 接口或未来的循环钩子) 逐个上报动作 (Observe), 拿到裁决后自行决定如何处置。
// 并发安全 (每个 Reflector 实例内部加锁)。
package reflector

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

// Verdict 是反思器对"下一步该怎么办"的裁决。
type Verdict int

const (
	// Continue 表示未检测到异常, 可以继续当前策略。
	Continue Verdict = iota
	// ChangeStrategy 表示检测到打转/无进展的早期迹象, 建议换一种方法
	// (调用方可据此给模型注入提示、切换子代理、或降档)。属"软刹车", 可恢复。
	ChangeStrategy
	// Halt 表示已达熔断条件, 建议立即停止该任务线并上报人工
	// (重复/错误/无进展已越过硬阈值, 或触发总量/时长熔断)。属"硬刹车"。
	Halt
)

func (v Verdict) String() string {
	switch v {
	case Continue:
		return "continue"
	case ChangeStrategy:
		return "change_strategy"
	case Halt:
		return "halt"
	default:
		return "unknown"
	}
}

// Action 是一次被观察的 Agent 动作 (通常是一次工具调用)。
// 调用方只需填自己有的字段; Signature 为空时会用 Tool+Args 自动指纹化。
type Action struct {
	// Tool 工具名 (如 "nmap-scan"); 必填。
	Tool string
	// Args 工具参数的稳定字符串表示 (如 JSON); 用于区分"同工具不同目标"。可空。
	Args string
	// Signature 动作指纹; 为空则由 normalizeSignature(Tool, Args) 计算。
	// 调用方若已有更语义化的指纹 (忽略时间戳/随机 ID 等噪声) 可自行传入。
	Signature string
	// Success 该动作是否成功 (false=报错/非零退出/异常)。用于错误连发检测。
	Success bool
	// ProgressKey 进展标记: 代表"这一步带来了新进展"的稳定键
	// (如新发现的指纹、新主机、产物哈希)。两次动作 ProgressKey 相同或为空,
	// 视为"未带来新进展"。用于无进展检测。可空。
	ProgressKey string
	// At 动作发生时间; 零值时填 time.Now()。用于时长熔断。
	At time.Time
}

// Decision 是一次 Observe 的完整裁决结果。
type Decision struct {
	Verdict Verdict `json:"verdict"`
	// Signal 触发该裁决的启发式名字 (repeat/oscillation/no_progress/error_streak/max_actions/wall_clock/ok)。
	Signal string `json:"signal"`
	// Reason 人类可读的中文原因, 可直接回传给操作者/注入给模型。
	Reason string `json:"reason"`
	// Metrics 当前窗口的统计快照 (便于 UI/日志展示)。
	Metrics Metrics `json:"metrics"`
}

// Metrics 是反思器的运行时统计快照。
type Metrics struct {
	Total           int           `json:"total"`             // 累计观察到的动作数
	WindowSize      int           `json:"window_size"`       // 当前历史窗口中的动作数
	LastSignature   string        `json:"last_signature"`    // 最近一次动作指纹
	RepeatRun       int           `json:"repeat_run"`        // 最近一次指纹的连续重复次数
	ErrorStreak     int           `json:"error_streak"`      // 当前连续失败次数
	NoProgressRun   int           `json:"no_progress_run"`   // 当前连续"无新进展"动作数
	DistinctRecent  int           `json:"distinct_recent"`   // 最近振荡窗口内的不同指纹数
	Elapsed         time.Duration `json:"elapsed_ns"`        // 从首个动作到最近动作的时长
	Tripped         bool          `json:"tripped"`           // 是否已熔断 (Halt 后置真, 需 Reset 清除)
}

// Config 是反思器的阈值配置。所有阈值 <=0 表示"关闭该项检测"
// (MaxWallClock<=0 表示不按时长熔断)。
type Config struct {
	// RepeatChangeThreshold 同一指纹连续重复达到该次数 -> ChangeStrategy。
	RepeatChangeThreshold int `json:"repeat_change_threshold" yaml:"repeat_change_threshold"`
	// RepeatHaltThreshold 同一指纹连续重复达到该次数 -> Halt。应 >= RepeatChangeThreshold。
	RepeatHaltThreshold int `json:"repeat_halt_threshold" yaml:"repeat_halt_threshold"`
	// OscillationWindow 在最近 OscillationWindow 个动作里, 若不同指纹数 <= OscillationDistinct
	// 且窗口已满, 视为小集合内来回打转 -> ChangeStrategy。
	OscillationWindow   int `json:"oscillation_window" yaml:"oscillation_window"`
	OscillationDistinct int `json:"oscillation_distinct" yaml:"oscillation_distinct"`
	// NoProgressChange 连续"无新进展"动作达到该数 -> ChangeStrategy。
	NoProgressChange int `json:"no_progress_change" yaml:"no_progress_change"`
	// NoProgressHalt 连续"无新进展"动作达到该数 -> Halt。应 >= NoProgressChange。
	NoProgressHalt int `json:"no_progress_halt" yaml:"no_progress_halt"`
	// ErrorStreakChange 连续失败达到该数 -> ChangeStrategy。
	ErrorStreakChange int `json:"error_streak_change" yaml:"error_streak_change"`
	// ErrorStreakHalt 连续失败达到该数 -> Halt。应 >= ErrorStreakChange。
	ErrorStreakHalt int `json:"error_streak_halt" yaml:"error_streak_halt"`
	// MaxActions 单任务总动作数硬上限 -> Halt (总量熔断)。
	MaxActions int `json:"max_actions" yaml:"max_actions"`
	// MaxWallClock 单任务墙钟时长硬上限 -> Halt (时长熔断)。
	MaxWallClock time.Duration `json:"max_wall_clock_ns" yaml:"max_wall_clock"`
	// HistoryCap 内部保留的动作历史上限 (仅用于振荡/窗口统计, 不影响累计计数)。
	// <=0 时回落到一个安全默认值。
	HistoryCap int `json:"history_cap" yaml:"history_cap"`
}

// DefaultConfig 返回"标准档"默认阈值。
func DefaultConfig() Config {
	return Config{
		RepeatChangeThreshold: 3,
		RepeatHaltThreshold:   6,
		OscillationWindow:     6,
		OscillationDistinct:   2,
		NoProgressChange:      6,
		NoProgressHalt:        12,
		ErrorStreakChange:     3,
		ErrorStreakHalt:       6,
		MaxActions:            200,
		MaxWallClock:          30 * time.Minute,
		HistoryCap:            64,
	}
}

// ConfigForGear 按档位名返回一组预设阈值, 与两开关 (policy.Gear) 对齐:
//   - aggressive (激进): 阈值放宽, 容忍更多重复/错误/时长, 适合高速自动化。
//   - standard   (标准): DefaultConfig。
//   - cautious   (谨慎): 阈值收紧, 更早刹车熔断, 适合敏感环境。
//
// 未知档位回落到标准档。
func ConfigForGear(gear string) Config {
	switch strings.ToLower(strings.TrimSpace(gear)) {
	case "aggressive", "激进":
		return Config{
			RepeatChangeThreshold: 5, RepeatHaltThreshold: 10,
			OscillationWindow: 8, OscillationDistinct: 2,
			NoProgressChange: 10, NoProgressHalt: 20,
			ErrorStreakChange: 5, ErrorStreakHalt: 10,
			MaxActions: 500, MaxWallClock: 60 * time.Minute, HistoryCap: 96,
		}
	case "cautious", "谨慎":
		return Config{
			RepeatChangeThreshold: 2, RepeatHaltThreshold: 4,
			OscillationWindow: 4, OscillationDistinct: 2,
			NoProgressChange: 4, NoProgressHalt: 8,
			ErrorStreakChange: 2, ErrorStreakHalt: 4,
			MaxActions: 100, MaxWallClock: 15 * time.Minute, HistoryCap: 48,
		}
	default: // standard / 标准 / 其它
		return DefaultConfig()
	}
}

// sanitize 修正明显不合理的配置 (负阈值、Halt<Change、HistoryCap 过小)。
func (c Config) sanitize() Config {
	if c.RepeatHaltThreshold > 0 && c.RepeatChangeThreshold > c.RepeatHaltThreshold {
		c.RepeatHaltThreshold = c.RepeatChangeThreshold
	}
	if c.NoProgressHalt > 0 && c.NoProgressChange > c.NoProgressHalt {
		c.NoProgressHalt = c.NoProgressChange
	}
	if c.ErrorStreakHalt > 0 && c.ErrorStreakChange > c.ErrorStreakHalt {
		c.ErrorStreakHalt = c.ErrorStreakChange
	}
	cap := c.HistoryCap
	if cap <= 0 {
		cap = 64
	}
	// 历史窗口至少要能装下振荡窗口。
	if c.OscillationWindow > cap {
		cap = c.OscillationWindow
	}
	c.HistoryCap = cap
	return c
}

// Reflector 是有状态的反思器。对单个任务/会话持续 Observe, 内部维护动作历史与各类连发计数。
// 并发安全。
type Reflector struct {
	mu  sync.Mutex
	cfg Config

	history []entry // 环形的最近动作记录 (至多 cfg.HistoryCap 条)

	total       int
	errorStreak int
	noProgRun   int
	repeatRun   int
	lastSig     string
	lastProg    string
	firstAt     time.Time
	lastAt      time.Time
	tripped     bool
}

type entry struct {
	sig string
	at  time.Time
}

// New 用给定配置创建反思器。配置会先经 sanitize 修正。
func New(cfg Config) *Reflector {
	return &Reflector{cfg: cfg.sanitize()}
}

// Reset 清空所有历史与计数 (如任务重启/换目标后调用), 保留配置。
func (r *Reflector) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.history = r.history[:0]
	r.total = 0
	r.errorStreak = 0
	r.noProgRun = 0
	r.repeatRun = 0
	r.lastSig = ""
	r.lastProg = ""
	r.firstAt = time.Time{}
	r.lastAt = time.Time{}
	r.tripped = false
}

// SetConfig 热切阈值 (运行时调参/档位切换), 不清空历史。
func (r *Reflector) SetConfig(cfg Config) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cfg = cfg.sanitize()
}

// Config 返回当前配置快照。
func (r *Reflector) Config() Config {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cfg
}

// normalizeSignature 把工具名+参数折成一个稳定指纹。调用方未显式给 Signature 时使用。
// 这里做的是保守归一化: 去首尾空白、压缩内部连续空白, 不试图解析参数语义
// (语义化去噪留给调用方)。
func normalizeSignature(tool, args string) string {
	t := strings.Join(strings.Fields(strings.TrimSpace(tool)), " ")
	a := strings.Join(strings.Fields(strings.TrimSpace(args)), " ")
	if a == "" {
		return t
	}
	return t + "|" + a
}

// Observe 上报一个动作并返回裁决。多个异常同时满足时, 按严重度取最高
// (Halt > ChangeStrategy > Continue), 并在 Reason 里说明首要信号。
//
// 一旦返回过 Halt, 后续 Observe 会持续返回 Halt (tripped 粘滞), 直到 Reset,
// 避免"熔断后又被放行"。
func (r *Reflector) Observe(a Action) Decision {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := a.At
	if now.IsZero() {
		now = time.Now()
	}
	sig := strings.TrimSpace(a.Signature)
	if sig == "" {
		sig = normalizeSignature(a.Tool, a.Args)
	}

	// 更新累计与时间。
	r.total++
	if r.firstAt.IsZero() {
		r.firstAt = now
	}
	r.lastAt = now

	// 重复连发 (与上一动作同指纹)。
	if sig == r.lastSig {
		r.repeatRun++
	} else {
		r.repeatRun = 1
	}
	r.lastSig = sig

	// 错误连发。
	if a.Success {
		r.errorStreak = 0
	} else {
		r.errorStreak++
	}

	// 无进展连发: ProgressKey 为空, 或与上次相同, 记为无新进展。
	prog := strings.TrimSpace(a.ProgressKey)
	if prog == "" || prog == r.lastProg {
		r.noProgRun++
	} else {
		r.noProgRun = 0
	}
	if prog != "" {
		r.lastProg = prog
	}

	// 写入历史窗口 (环形截断)。
	r.history = append(r.history, entry{sig: sig, at: now})
	if len(r.history) > r.cfg.HistoryCap {
		r.history = r.history[len(r.history)-r.cfg.HistoryCap:]
	}

	// 若已熔断, 粘滞返回 Halt。
	if r.tripped {
		return r.decide(Halt, "tripped", "反思器已处于熔断状态, 需人工介入并 Reset 后方可继续", now)
	}

	// —— 逐项评估, 记录最严重裁决 ——
	best := Continue
	signal := "ok"
	reason := "未检测到打转/无进展/错误连发, 继续"

	raise := func(v Verdict, sg, rs string) {
		if v > best {
			best, signal, reason = v, sg, rs
		}
	}

	// 1) 总量熔断 (硬刹车)。
	if r.cfg.MaxActions > 0 && r.total >= r.cfg.MaxActions {
		raise(Halt, "max_actions", fmt.Sprintf("动作总数已达上限 %d, 触发总量熔断", r.cfg.MaxActions))
	}
	// 2) 时长熔断 (硬刹车)。
	if r.cfg.MaxWallClock > 0 && now.Sub(r.firstAt) >= r.cfg.MaxWallClock {
		raise(Halt, "wall_clock", fmt.Sprintf("运行时长 %s 已达上限 %s, 触发时长熔断", now.Sub(r.firstAt).Round(time.Second), r.cfg.MaxWallClock))
	}
	// 3) 重复连发。
	if r.cfg.RepeatHaltThreshold > 0 && r.repeatRun >= r.cfg.RepeatHaltThreshold {
		raise(Halt, "repeat", fmt.Sprintf("同一动作 %q 连续重复 %d 次, 触发重复熔断", sig, r.repeatRun))
	} else if r.cfg.RepeatChangeThreshold > 0 && r.repeatRun >= r.cfg.RepeatChangeThreshold {
		raise(ChangeStrategy, "repeat", fmt.Sprintf("同一动作 %q 已连续重复 %d 次, 建议换策略", sig, r.repeatRun))
	}
	// 4) 错误连发。
	if r.cfg.ErrorStreakHalt > 0 && r.errorStreak >= r.cfg.ErrorStreakHalt {
		raise(Halt, "error_streak", fmt.Sprintf("连续失败 %d 次, 触发错误熔断", r.errorStreak))
	} else if r.cfg.ErrorStreakChange > 0 && r.errorStreak >= r.cfg.ErrorStreakChange {
		raise(ChangeStrategy, "error_streak", fmt.Sprintf("连续失败 %d 次, 建议换策略", r.errorStreak))
	}
	// 5) 无进展连发。
	if r.cfg.NoProgressHalt > 0 && r.noProgRun >= r.cfg.NoProgressHalt {
		raise(Halt, "no_progress", fmt.Sprintf("连续 %d 步无新进展, 触发无进展熔断", r.noProgRun))
	} else if r.cfg.NoProgressChange > 0 && r.noProgRun >= r.cfg.NoProgressChange {
		raise(ChangeStrategy, "no_progress", fmt.Sprintf("连续 %d 步无新进展, 建议换策略", r.noProgRun))
	}
	// 6) 振荡 (小集合内来回)。仅当窗口已满才判, 避免早期误报。
	if r.cfg.OscillationWindow > 0 && r.cfg.OscillationDistinct > 0 && len(r.history) >= r.cfg.OscillationWindow {
		distinct := r.distinctInWindow(r.cfg.OscillationWindow)
		if distinct <= r.cfg.OscillationDistinct {
			raise(ChangeStrategy, "oscillation", fmt.Sprintf("最近 %d 步在 %d 个动作间来回打转, 建议换策略", r.cfg.OscillationWindow, distinct))
		}
	}

	if best == Halt {
		r.tripped = true
	}
	return r.decide(best, signal, reason, now)
}

// distinctInWindow 统计历史尾部 n 个动作里的不同指纹数。调用方已持锁。
func (r *Reflector) distinctInWindow(n int) int {
	if n > len(r.history) {
		n = len(r.history)
	}
	seen := make(map[string]struct{}, n)
	for i := len(r.history) - n; i < len(r.history); i++ {
		seen[r.history[i].sig] = struct{}{}
	}
	return len(seen)
}

// decide 组装 Decision (调用方已持锁)。
func (r *Reflector) decide(v Verdict, signal, reason string, now time.Time) Decision {
	return Decision{
		Verdict: v,
		Signal:  signal,
		Reason:  reason,
		Metrics: r.metricsLocked(now),
	}
}

// Snapshot 返回当前统计快照 (供状态接口)。
func (r *Reflector) Snapshot() Metrics {
	r.mu.Lock()
	defer r.mu.Unlock()
	at := r.lastAt
	if at.IsZero() {
		at = time.Now()
	}
	return r.metricsLocked(at)
}

func (r *Reflector) metricsLocked(now time.Time) Metrics {
	var elapsed time.Duration
	if !r.firstAt.IsZero() {
		elapsed = now.Sub(r.firstAt)
	}
	distinct := 0
	if w := r.cfg.OscillationWindow; w > 0 {
		distinct = r.distinctInWindow(w)
	}
	return Metrics{
		Total:          r.total,
		WindowSize:     len(r.history),
		LastSignature:  r.lastSig,
		RepeatRun:      r.repeatRun,
		ErrorStreak:    r.errorStreak,
		NoProgressRun:  r.noProgRun,
		DistinctRecent: distinct,
		Elapsed:        elapsed,
		Tripped:        r.tripped,
	}
}
