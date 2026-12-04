package notify

import (
	"errors"
	"fmt"
	"slices"
	"time"
)

// settings 表里的键。
const (
	SettingsKey  = "notify.config"    // Settings，一个 JSON 值，整体写入即原子
	RemindersKey = "notify.reminders" // map[string]Reminder：到期提醒已经发到哪一级
)

// Settings 是存库的通知设置。
type Settings struct {
	Enabled bool              `json:"enabled"`
	Channel string            `json:"channel"`
	Config  map[string]string `json:"config,omitempty"` // 通道的普通字段
	// Sealed 是通道的秘密字段（JSON）经 secret.Box 加密的结果，aad 绑定通道 id。
	Sealed []byte `json:"sealed,omitempty"`
	// Disabled 是关掉的事件类型：不在其中的都开着，所以以后新加的类型缺省开启。
	Disabled []Kind `json:"disabled,omitempty"`
	// Thresholds 是改过的阈值；没有的取 KindSpec 的默认值。
	Thresholds      map[Kind][]int `json:"thresholds,omitempty"`
	CooldownMinutes int            `json:"cooldown_minutes"`
	Recovery        bool           `json:"recovery"`
}

const (
	defaultCooldown = 30
	maxCooldown     = 24 * 60
	maxThresholds   = 5
)

// defaultSettings 是没保存过时的样子：关着、缺省通道、全部事件开启、发恢复通知。
func defaultSettings(channel string) Settings {
	return Settings{Channel: channel, CooldownMinutes: defaultCooldown, Recovery: true}
}

func (s Settings) on(k Kind) bool { return !slices.Contains(s.Disabled, k) }

// threshold 是 k 在用的阈值；关掉的类型与没有阈值的类型返回空。
func (s Settings) threshold(k Kind) []int {
	spec, ok := kindSpec(k)
	if !ok || spec.Threshold == nil || !s.on(k) {
		return nil
	}
	if v, ok := s.Thresholds[k]; ok {
		return v
	}
	return spec.Threshold.Default
}

func (s Settings) cooldown() time.Duration { return time.Duration(s.CooldownMinutes) * time.Minute }

// Rule 是一类事件的开关与阈值。
type Rule struct {
	Enabled   bool
	Threshold []int // 没有阈值的类型为空
}

// rules 是全部类型的生效值，给页面看。
func (s Settings) rules() map[Kind]Rule {
	out := make(map[Kind]Rule, len(kinds))
	for _, k := range kinds {
		r := Rule{Enabled: s.on(k.ID)}
		if k.Threshold != nil {
			r.Threshold = k.Threshold.Default
			if v, ok := s.Thresholds[k.ID]; ok {
				r.Threshold = v
			}
		}
		out[k.ID] = r
	}
	return out
}

// applyRules 校验 in 并写进 s（Disabled、Thresholds）。没给出的类型按开启、默认阈值处理。
func (s *Settings) applyRules(in map[Kind]Rule) error {
	for k := range in {
		if _, ok := kindSpec(k); !ok {
			return &InputError{Msg: fmt.Sprintf("unknown event type %q", k)}
		}
	}
	s.Disabled, s.Thresholds = nil, nil
	for _, k := range kinds {
		r, given := in[k.ID]
		if given && !r.Enabled {
			s.Disabled = append(s.Disabled, k.ID)
		}
		th := k.Threshold
		switch {
		case th == nil && given && len(r.Threshold) > 0:
			return &InputError{Msg: fmt.Sprintf("%s has no threshold", k.ID)}
		case th == nil || !given || len(r.Threshold) == 0:
			continue
		case !th.Multi && len(r.Threshold) != 1:
			return &InputError{Msg: string(k.ID) + " takes one threshold"}
		case len(r.Threshold) > maxThresholds:
			return &InputError{Msg: fmt.Sprintf("%s takes at most %d thresholds", k.ID, maxThresholds)}
		}
		v := slices.Clone(r.Threshold)
		for _, n := range v {
			if n < th.Min || n > th.Max {
				return &InputError{Msg: fmt.Sprintf("%s threshold must be %d-%d", k.ID, th.Min, th.Max)}
			}
		}
		slices.Sort(v)
		v = slices.Compact(v)
		slices.Reverse(v) // 提前天数从大到小，看起来与提醒的先后一致
		if !slices.Equal(v, th.Default) {
			if s.Thresholds == nil {
				s.Thresholds = map[Kind][]int{}
			}
			s.Thresholds[k.ID] = v
		}
	}
	return nil
}

// Input 是保存设置的请求。Config 是所选通道的全部字段：秘密字段留空保持原值（通道没换时），其余以提交的为准。
type Input struct {
	Enabled         bool
	Channel         string
	Config          map[string]string
	Rules           map[Kind]Rule
	CooldownMinutes int
	Recovery        bool
}

// Status 是自面板启动以来的发送情况，只在内存里。
type Status struct {
	LastSentAt  time.Time
	LastError   string // 最近一次发送失败的原因；之后成功一次就清空
	LastErrorAt time.Time
	Sent        int
	Suppressed  int // 冷却期内被合并掉的告警
	Dropped     int // 队列满时丢掉的最旧事件
}

// View 是给管理员看的设置与状态：没有秘密字段的值，只有"是否已设置"。
type View struct {
	Enabled         bool
	Channel         string
	Config          map[string]string
	Set             map[string]bool // 当前通道的秘密字段是否已设置
	Configured      bool            // 保存过设置
	Rules           map[Kind]Rule
	CooldownMinutes int
	Recovery        bool
	Status          Status
}

// InputError 表示请求不合格（400）。信息里不含凭据。
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }

var (
	// ErrNotConfigured 表示还没保存过通道（发测试消息时）。
	ErrNotConfigured = errors.New("notify: no channel is configured")
)

// TooSoonError 表示测试消息发得太勤（429）。
type TooSoonError struct{ RetryAfter time.Duration }

func (e *TooSoonError) Error() string { return "wait before sending another test message" }

// SendError 表示通道没能把消息发出去（测试消息，502）；Err 里没有凭据，可以给管理员看。
type SendError struct{ Err error }

func (e *SendError) Error() string { return e.Err.Error() }
func (e *SendError) Unwrap() error { return e.Err }
