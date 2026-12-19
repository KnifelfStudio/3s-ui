package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/KnifelfStudio/cantabox/internal/core"
	"github.com/KnifelfStudio/cantabox/internal/notify"
	"github.com/KnifelfStudio/cantabox/internal/store"
	"github.com/KnifelfStudio/cantabox/internal/sysinfo"
	"github.com/KnifelfStudio/cantabox/internal/tgbot"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

// newTgBot 组装 Telegram Bot（4.5）：设置在 settings 表里，Token 复用通知的 Telegram 通道保存的那一个，
// 用户的查询与启停走 user.Service（与网页同一条路径），状态读 sysinfo 的缓存与核心状态。
// telegramAPI 非空时替换 Bot API 的基址（只用于本机联调，与通知相同）。
func newTgBot(db *store.DB, n *notify.Service, users *user.Service, sampler *sysinfo.Sampler, mgr *core.Manager, telegramAPI string, log *slog.Logger) (*tgbot.Service, error) {
	svc, err := tgbot.NewService(tgbot.Config{
		Store: store.NewTgBot(db), Token: botToken(n), Users: users, System: sampler, Core: botCore{mgr}, API: telegramAPI, Log: log,
	})
	if err != nil {
		return nil, fmt.Errorf("telegram bot: %w", err)
	}
	return svc, nil
}

// botToken 取通知通道里的 Bot Token。通道没保存、不是 Telegram 或解不开都是 tgbot.ErrNoToken。
func botToken(n *notify.Service) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		tok, err := n.Credential(ctx, notify.TelegramID, "bot_token")
		if errors.Is(err, notify.ErrNotConfigured) {
			return "", tgbot.ErrNoToken
		}
		return tok, err
	}
}

// botCore 把核心状态换成 Bot 要显示的那几项（tgbot 不引用 core，理由见 tgbot.Core）。
type botCore struct{ m *core.Manager }

func (c botCore) Status(ctx context.Context) tgbot.CoreStatus {
	st := c.m.Status(ctx)
	return tgbot.CoreStatus{State: string(st.State), Version: st.Version, Uptime: st.Uptime, Restarts: st.Restarts, LastError: st.LastError, Stats: st.Features.V2RayAPI}
}
