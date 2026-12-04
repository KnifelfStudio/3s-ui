package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"

	"github.com/knifelf/3s-ui/internal/core"
	"github.com/knifelf/3s-ui/internal/inbound"
	"github.com/knifelf/3s-ui/internal/store"
)

// inboundTx 把入站 service 的"事务"接到真实的数据库和 sing-box 上：
// 在同一个 SQLite 事务里改库，再用同一个事务让 core.Manager 生成配置并应用。
// 与 userTx 一起，是同时认识 store 与 core 的地方（inbound、user 包两者都不依赖）。
type inboundTx struct {
	db   *store.DB
	core *core.Manager
}

func (t inboundTx) InTx(ctx context.Context, fn func(inbound.Store, func(context.Context) error) error) error {
	return t.db.WithTx(ctx, func(q store.Querier) error {
		return fn(store.NewInbounds(q), applyTo(t.core, q))
	})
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
func newInboundService(db *store.DB, mgr *core.Manager, reserved []int) (*inbound.Service, error) {
	svc, err := inbound.NewService(inbound.Config{
		Store:    store.NewInbounds(db),
		Tx:       inboundTx{db: db, core: mgr},
		Reserved: reserved,
	})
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
