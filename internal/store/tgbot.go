package store

import (
	"context"

	"github.com/KnifelfStudio/cantabox/internal/tgbot"
)

var _ tgbot.Store = (*TgBot)(nil)

// TgBot 实现 tgbot.Store：Bot 的设置是 settings 表里的一个 JSON 值。
type TgBot struct {
	q Querier
}

func NewTgBot(q Querier) *TgBot { return &TgBot{q: q} }

func (s *TgBot) Settings(ctx context.Context) (tgbot.Settings, bool, error) {
	var v tgbot.Settings
	ok, err := getJSON(ctx, s.q, tgbot.SettingsKey, &v)
	return v, ok, err
}

func (s *TgBot) SaveSettings(ctx context.Context, v tgbot.Settings) error {
	return setJSON(ctx, s.q, tgbot.SettingsKey, v)
}
