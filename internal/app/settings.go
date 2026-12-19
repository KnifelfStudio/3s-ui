package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"strconv"

	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/panelhttps"
	"github.com/KnifelfStudio/cantabox/internal/settings"
	"github.com/KnifelfStudio/cantabox/internal/share"
	"github.com/KnifelfStudio/cantabox/internal/store"
	"github.com/KnifelfStudio/cantabox/internal/subscription"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

// settingsTx 把几项设置的写入放进一个数据库事务（实现 settings.TxRunner）。
type settingsTx struct{ db *store.DB }

func (t settingsTx) InTx(ctx context.Context, fn func(settings.Writer) error) error {
	return t.db.WithTx(ctx, func(q store.Querier) error { return fn(store.NewSettings(q)) })
}

// settingsRuntime 是设置服务要用的、只有启动后才知道的东西。
type settingsRuntime struct {
	panelHTTPS *panelhttps.Service
	activePort int   // 这次启动面板监听的端口
	portLocked bool  // 端口由 -listen / PANEL_LISTEN 指定，设置里改不了
	reserved   []int // 面板自己占着的端口（面板、统计、Clash API）；证书验证端口与入站端口每次现查
}

func newSettingsService(db *store.DB, rt settingsRuntime) (*settings.Service, error) {
	svc, err := settings.NewService(settings.Config{
		Store: store.NewSettings(db), Tx: settingsTx{db: db},
		ActivePort: rt.activePort, PortLocked: rt.portLocked,
		CheckPort: func(ctx context.Context, port int) error { return checkPanelPort(ctx, db, port, rt.reserved) },
		HTTPS:     panelHTTPSOn(rt.panelHTTPS),
	})
	if err != nil {
		return nil, fmt.Errorf("settings service: %w", err)
	}
	return svc, nil
}

// checkPanelPort 确认面板能改用 port：不是面板自己占着的、证书验证用的或入站的端口，而且此刻能监听
// （被别的程序占了、没有权限绑定低端口都在保存时报出来，而不是重启之后才发现）。
//
// ponytail: 只在保存时检查。保存之后、重启之前有入站占了这个端口，重启后面板起不来；入站的端口冲突检查只认启动时的面板端口。
func checkPanelPort(ctx context.Context, db *store.DB, port int, reserved []int) error {
	certPort, err := certHTTPPort(ctx, db)
	if err != nil {
		return err
	}
	taken := append(reserved[:len(reserved):len(reserved)], certPort)
	inbounds, err := store.NewInbounds(db).List(ctx)
	if err != nil {
		return err
	}
	for _, in := range inbounds {
		taken = append(taken, in.Port)
	}
	if slices.Contains(taken, port) {
		return fmt.Errorf("port %d is already used by the panel or an inbound", port)
	}
	ln, err := net.Listen("tcp", net.JoinHostPort("0.0.0.0", strconv.Itoa(port)))
	if err != nil {
		return fmt.Errorf("cannot listen on port %d: %w", port, err)
	}
	return ln.Close()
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

func (s subscriptionStore) Text(ctx context.Context, key string) (string, error) {
	v, err := store.NewSettings(s.db).Get(ctx, key)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	return v, err
}

func (s subscriptionStore) SetText(ctx context.Context, key, text string) error {
	return store.NewSettings(s.db).Set(ctx, key, text)
}

func newSubscriptionService(db *store.DB, settings subscription.Settings, ruleSets subscription.RuleSets, table subscription.Table, log *slog.Logger) (*subscription.Service, error) {
	svc, err := subscription.NewService(subscription.Config{
		Store: subscriptionStore{shareSource{db: db}}, Settings: settings, RuleSets: ruleSets, Table: table, Log: log,
	})
	if err != nil {
		return nil, fmt.Errorf("subscription service: %w", err)
	}
	return svc, nil
}
