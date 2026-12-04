package tgbot

import (
	"errors"
	"fmt"
	"slices"
	"time"
)

// SettingsKey 是 settings 表里的键：Settings 整体存成一个 JSON 值，写入即原子。
const SettingsKey = "tgbot.config"

// Settings 是存库的 Bot 设置。Token 不在这里：复用通知通道保存的那一个（见 Config.Token）。
type Settings struct {
	Enabled bool `json:"enabled"`
	// AllowedChatIDs 是白名单：只有这些人在与 Bot 的私聊里发的命令才会被处理。升序、去重。
	AllowedChatIDs []int64 `json:"allowed_chat_ids,omitempty"`
}

const (
	// MaxAllowed 是白名单的上限：单管理员面板，几个就够；名单越长，能停用用户的人越多。
	MaxAllowed = 5
	// maxChatID 是 JS 的最大安全整数：前端用 number 表示 chat id，再大就会被悄悄改写成别人的 id。
	// Telegram 的用户 id 至多 52 位有效位，远在其内。
	maxChatID = 1<<53 - 1
)

// normalizeIDs 校验白名单并整理成升序、去重。只收正数：私聊的 chat id 就是对方的用户 id，是正数；群组与频道是负数，不支持。
func normalizeIDs(ids []int64) ([]int64, error) {
	out := slices.Compact(slices.Sorted(slices.Values(ids)))
	if len(out) > MaxAllowed {
		return nil, &InputError{Msg: fmt.Sprintf("at most %d allowed chat ids", MaxAllowed)}
	}
	for _, id := range out {
		if id < 1 || id > maxChatID {
			return nil, &InputError{Msg: "allowed chat ids must be positive user ids (private chats only)"}
		}
	}
	return out, nil
}

// Input 是保存设置的请求（整体替换）。
type Input struct {
	Enabled        bool
	AllowedChatIDs []int64
}

// State 是轮询的状态。
type State string

const (
	StateOff      State = "off"      // 关着
	StateStarting State = "starting" // 刚打开，第一次轮询还没回来
	StateRunning  State = "running"  // 最近一次轮询成功
	// StateError：连不上 Telegram、通知里还没有 Token 等，正在退避重试；原因在 LastError。
	StateError State = "error"
	// StateRejected：Telegram 拒绝了 Token（401/404）。不再轮询，直到 Token 换了（通知里重新保存）或在这里重新保存一次。
	StateRejected State = "rejected"
)

// Status 是自面板启动以来的运行情况，只在内存里。
type Status struct {
	State         State
	LastError     string // 最近一次失败；之后轮询成功一次就清空
	LastErrorAt   time.Time
	LastPollAt    time.Time // 最近一次成功的 getUpdates：与 Telegram 是通的
	LastCommandAt time.Time // 最近一次处理白名单里的命令
}

// View 是给管理员看的设置与状态。
type View struct {
	Settings
	TokenReady bool // 通知通道里有可用的 Bot Token
	Status     Status
}

// InputError 表示请求不合格（400）。
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }

// ErrNoToken 表示通知通道里还没有可用的 Telegram Bot Token（没保存过、通道不是 Telegram、解不开）。
var ErrNoToken = errors.New("tgbot: save the Telegram notification channel (bot token) first")
