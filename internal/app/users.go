package app

import (
	"context"
	"fmt"

	"github.com/KnifelfStudio/cantabox/internal/core"
	"github.com/KnifelfStudio/cantabox/internal/store"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

// userTx 与 inboundTx 同理：用户的启停和绑定会改变配置里的用户列表，所以改库与应用配置在同一个事务里。
type userTx struct {
	db   *store.DB
	core *core.Manager
}

func (t userTx) InTx(ctx context.Context, fn func(user.Tx, func(context.Context) error) error) error {
	return t.db.WithTx(ctx, func(q store.Querier) error {
		return fn(user.Tx{Users: store.NewUsers(q), Inbounds: store.NewInbounds(q), Usage: store.NewUsage(q)}, applyTo(t.core, q))
	})
}

// onSuspend 收到配额判定自动改变的暂停状态（告警用），可以为 nil。
func newUserService(db *store.DB, mgr *core.Manager, onSuspend func([]user.SuspensionChange)) (*user.Service, error) {
	svc, err := user.NewService(user.Config{Store: store.NewUsers(db), Usage: store.NewUsage(db), Tx: userTx{db: db, core: mgr}, OnSuspend: onSuspend})
	if err != nil {
		return nil, fmt.Errorf("user service: %w", err)
	}
	return svc, nil
}
