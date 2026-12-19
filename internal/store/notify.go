package store

import (
	"context"

	"github.com/KnifelfStudio/cantabox/internal/notify"
)

var _ notify.Store = (*Notify)(nil)

// Notify 实现 notify.Store：通知设置与到期提醒的记录是 settings 表里的两个 JSON 值。
type Notify struct {
	q Querier
}

func NewNotify(q Querier) *Notify { return &Notify{q: q} }

func (s *Notify) Settings(ctx context.Context) (notify.Settings, bool, error) {
	var v notify.Settings
	ok, err := getJSON(ctx, s.q, notify.SettingsKey, &v)
	return v, ok, err
}

func (s *Notify) SaveSettings(ctx context.Context, v notify.Settings) error {
	return setJSON(ctx, s.q, notify.SettingsKey, v)
}

func (s *Notify) Reminders(ctx context.Context) (map[string]notify.Reminder, error) {
	v := map[string]notify.Reminder{}
	_, err := getJSON(ctx, s.q, notify.RemindersKey, &v)
	return v, err
}

func (s *Notify) SaveReminders(ctx context.Context, v map[string]notify.Reminder) error {
	return setJSON(ctx, s.q, notify.RemindersKey, v)
}
