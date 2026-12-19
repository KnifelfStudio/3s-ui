package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/notify"
	"github.com/KnifelfStudio/cantabox/internal/secret"
	"github.com/KnifelfStudio/cantabox/internal/sysinfo"
	"github.com/KnifelfStudio/cantabox/internal/tgbot"
)

// Bot 的 Token 就是通知通道保存的那一个：没保存时打不开 Bot，保存之后 Bot 拿到同一个值（不另存一份）。
func TestTgBotUsesTheNotifyToken(t *testing.T) {
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	db, _, _ := testStack(t, log)
	box, err := secret.New(bytes.Repeat([]byte{9}, secret.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	sampler, err := sysinfo.NewSampler(sysinfo.SamplerConfig{Source: sysinfo.HostSource{DataDir: t.TempDir()}, Log: log})
	if err != nil {
		t.Fatal(err)
	}
	n, err := newNotifier(db, box, sampler, "", log)
	if err != nil {
		t.Fatal(err)
	}
	s := newInboundStack(t, "")
	users, err := newUserService(s.db, s.mgr, nil)
	if err != nil {
		t.Fatal(err)
	}
	bot, err := newTgBot(db, n, users, sampler, s.mgr, "", log)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bot.Update(ctx, tgbot.Input{Enabled: true, AllowedChatIDs: []int64{42}}); !errors.Is(err, tgbot.ErrNoToken) {
		t.Errorf("enable before the notify channel is saved = %v", err)
	}
	const token = "123456:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	if _, err := n.Update(ctx, notify.Input{Channel: notify.TelegramID, Config: map[string]string{"bot_token": token, "chat_id": "42"}, CooldownMinutes: 30}); err != nil {
		t.Fatal(err)
	}
	if got, err := botToken(n)(ctx); got != token || err != nil {
		t.Errorf("botToken = %q, %v", got, err)
	}
	v, err := bot.Update(ctx, tgbot.Input{Enabled: true, AllowedChatIDs: []int64{42}})
	if err != nil || !v.Enabled || !v.TokenReady {
		t.Errorf("enable = %+v, %v", v, err)
	}
	if st := (botCore{s.mgr}).Status(ctx); st.State != "not_installed" {
		t.Errorf("core status = %+v", st)
	}
}
