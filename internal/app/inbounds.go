package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"

	"github.com/KnifelfStudio/cantabox/internal/core"
	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/portfwd"
	"github.com/KnifelfStudio/cantabox/internal/settings"
	"github.com/KnifelfStudio/cantabox/internal/store"
)

// inboundTx 把入站 service 的"事务"接到真实的数据库和 sing-box 上：
// 在同一个 SQLite 事务里改库，再用同一个事务让 core.Manager 生成配置并应用。
// 与 userTx 一起，是同时认识 store 与 core 的地方（inbound、user 包两者都不依赖）。
//
// 端口跳跃的转发（portfwd）也在这里同步：它是入站定义的一部分，和 sing-box 配置一样由数据库推出。
type inboundTx struct {
	db   *store.DB
	core *core.Manager
	fwd  forwarder
}

// forwarder 把端口跳跃的转发同步进内核，*portfwd.Forwarder 满足它；测试换成假的，免得碰开发机的 nftables。
type forwarder interface {
	Sync(ctx context.Context, rules []portfwd.Rule) error
}

func (t inboundTx) InTx(ctx context.Context, fn func(inbound.Store, func(context.Context) error) error) error {
	synced := false
	err := t.db.WithTx(ctx, func(q store.Querier) error {
		st := store.NewInbounds(q)
		applyCore := applyTo(t.core, q)
		return fn(st, func(ctx context.Context) error {
			// 先转发后核心：nft 是原子的，失败时内核没变，整个写入干净回滚；
			// 反过来则核心已经换成新配置而数据库回滚，两边会分叉。
			synced = true
			if err := syncForwards(ctx, t.fwd, st); err != nil {
				return err
			}
			return applyCore(ctx)
		})
	})
	if err != nil && synced {
		// 转发已换成新状态而核心或提交失败、库回滚了：按已提交的库把转发改回去，否则依赖旧端口范围的客户端会一直连不上。
		// 用脱离调用方的 context，请求被取消时也要把规则纠正回来。
		if rerr := syncForwards(context.WithoutCancel(ctx), t.fwd, store.NewInbounds(t.db)); rerr != nil {
			err = errors.Join(err, fmt.Errorf("restore port hopping rules: %w", rerr))
		}
	}
	return err
}

// syncForwards 按 st 里启用的入站重建转发规则。
func syncForwards(ctx context.Context, fwd forwarder, st inbound.Store) error {
	all, err := st.List(ctx)
	if err != nil {
		return fmt.Errorf("list inbounds: %w", err)
	}
	return fwd.Sync(ctx, forwardRules(all))
}

func forwardRules(all []inbound.Inbound) []portfwd.Rule {
	var rules []portfwd.Rule
	for _, in := range all {
		if r := in.Options.PortRanges(); in.Enabled && len(r) > 0 {
			rules = append(rules, portfwd.Rule{Ports: r, To: in.Port})
		}
	}
	return rules
}

// restoreForwards 面板启动时按数据库重建转发（重启后内核里的规则可能没了，也可能是别的版本留下的）。失败只记日志：
// 面板与没用到端口跳跃的入站不该因此起不来。
func restoreForwards(ctx context.Context, db *store.DB, fwd forwarder, log *slog.Logger) {
	if err := syncForwards(ctx, fwd, store.NewInbounds(db)); err != nil {
		log.Warn("restore port hopping rules", "err", err)
	}
}

// applier 是"把事务里的数据库状态应用到 sing-box"的能力，*core.Manager 满足它；certLink 的测试换成假的。
type applier interface {
	Apply(ctx context.Context, q store.Querier) error
}

// applyTo 返回把事务 q 里的数据库状态应用到 sing-box 的函数，入站、用户的写操作与证书联动共用。
func applyTo(mgr applier, q store.Querier) func(context.Context) error {
	return func(ctx context.Context) error {
		err := mgr.Apply(ctx, q)
		if errors.Is(err, core.ErrNotInstalled) {
			// 没装核心也允许管理入站和用户：数据库是真相来源，装好核心启动时会按它生成配置。
			// 代价是没有 sing-box check 可用，配置问题要等到核心装好之后才暴露。
			return nil
		}
		return err
	}
}

// reserved 是面板自己占用的端口（面板监听端口、核心统计接口的本机端口），入站不能使用。
// portLocked 表示面板端口由 -listen / PANEL_LISTEN 指定：这时设置里保存的端口不会生效，不必为它留着。
func newInboundService(db *store.DB, mgr *core.Manager, fwd forwarder, reserved []int, portLocked bool) (*inbound.Service, error) {
	cfg := inbound.Config{
		Store:    store.NewInbounds(db),
		Tx:       inboundTx{db: db, core: mgr, fwd: fwd},
		Reserved: reserved,
	}
	if !portLocked {
		cfg.PendingPorts = func(ctx context.Context) ([]int, error) { return savedPanelPort(ctx, db) }
	}
	svc, err := inbound.NewService(cfg)
	if err != nil {
		return nil, fmt.Errorf("inbound service: %w", err)
	}
	return svc, nil
}

// listenPort 取监听地址里的端口。
func listenPort(addr string) (int, error) {
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return 0, fmt.Errorf("listen address %q: %w", addr, err)
	}
	port, err := strconv.Atoi(p)
	if err != nil {
		return 0, fmt.Errorf("listen address %q: %w", addr, err)
	}
	return port, nil
}

// savedPanelPort 是设置里保存的面板端口。改面板端口要重启才生效，这期间它不在启动时的 reserved 里，
// 却已经是面板下次要监听的端口，入站不能占它（否则重启后面板起不来）。
func savedPanelPort(ctx context.Context, db *store.DB) ([]int, error) {
	v, err := settings.Load(ctx, store.NewSettings(db))
	if err != nil {
		return nil, err
	}
	return []int{v.Port}, nil
}
