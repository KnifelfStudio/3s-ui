package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/knifelf/3s-ui/internal/core"
	"github.com/knifelf/3s-ui/internal/inbound"
	"github.com/knifelf/3s-ui/internal/settings"
	"github.com/knifelf/3s-ui/internal/share"
	"github.com/knifelf/3s-ui/internal/store"
	"github.com/knifelf/3s-ui/internal/subscription"
	"github.com/knifelf/3s-ui/internal/user"
)

// settingsTx 把几项设置的写入放进一个数据库事务（实现 settings.TxRunner）。
type settingsTx struct{ db *store.DB }

func (t settingsTx) InTx(ctx context.Context, fn func(settings.Writer) error) error {
	return t.db.WithTx(ctx, func(q store.Querier) error { return fn(store.NewSettings(q)) })
}

func newSettingsService(db *store.DB) (*settings.Service, error) {
	svc, err := settings.NewService(settings.Config{Store: store.NewSettings(db), Tx: settingsTx{db: db}, CheckFile: core.CheckBinaryFile, CheckRun: core.CheckBinary})
	if err != nil {
		return nil, fmt.Errorf("settings service: %w", err)
	}
	return svc, nil
}

// shareSource 把 store 里的用户、入站与绑定交给 share（实现 share.Source）。
type shareSource struct{ db *store.DB }

func (s shareSource) Users(ctx context.Context) ([]user.User, error) {
	return store.NewUsers(s.db).List(ctx)
}

func (s shareSource) Inbounds(ctx context.Context) ([]inbound.Inbound, error) {
	return store.NewInbounds(s.db).List(ctx)
}

func (s shareSource) Bindings(ctx context.Context) ([]user.Binding, error) {
	return store.NewUsers(s.db).Bindings(ctx)
}

func newShareService(db *store.DB, hosts share.Hosts) (*share.Service, error) {
	svc, err := share.NewService(share.Config{Source: shareSource{db: db}, Hosts: hosts})
	if err != nil {
		return nil, fmt.Errorf("share service: %w", err)
	}
	return svc, nil
}

// subscriptionStore 把 store 交给 subscription（实现 subscription.Store）：用户、入站与绑定的读法与分享链接相同，
// 另加按令牌找用户和换令牌。
type subscriptionStore struct{ shareSource }

func (s subscriptionStore) UserByToken(ctx context.Context, token string) (user.User, error) {
	return store.NewUsers(s.db).ByToken(ctx, token)
}

func (s subscriptionStore) SetSubToken(ctx context.Context, userID int64, token string) error {
	return store.NewUsers(s.db).SetSubToken(ctx, userID, token)
}

func (s subscriptionStore) Period(ctx context.Context, userID int64) (user.Period, error) {
	// ponytail: 读全部用户的累计再挑一个，量级同 Inbounds/Bindings；量大了给 store.Usage 加按用户读的方法。
	periods, err := store.NewUsage(s.db).Periods(ctx)
	return periods[userID], err
}

// settingCustomRules 是 settings 里订阅自定义规则的键（Clash 语法的文本，见 rules.ParseCustom），缺失表示没有。
const settingCustomRules = "subscription.custom_rules"

func (s subscriptionStore) CustomRules(ctx context.Context) (string, error) {
	v, err := store.NewSettings(s.db).Get(ctx, settingCustomRules)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	return v, err
}

func (s subscriptionStore) SetCustomRules(ctx context.Context, text string) error {
	return store.NewSettings(s.db).Set(ctx, settingCustomRules, text)
}

func newSubscriptionService(db *store.DB, settings subscription.Settings, ruleSets subscription.RuleSets, log *slog.Logger) (*subscription.Service, error) {
	svc, err := subscription.NewService(subscription.Config{
		Store: subscriptionStore{shareSource{db: db}}, Settings: settings, RuleSets: ruleSets, Log: log,
	})
	if err != nil {
		return nil, fmt.Errorf("subscription service: %w", err)
	}
	return svc, nil
}
