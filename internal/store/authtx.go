package store

import (
	"context"

	"github.com/KnifelfStudio/cantabox/internal/auth"
)

var _ auth.TxRunner = (*AuthTx)(nil)

// AuthTx 实现 auth.TxRunner：在 WithTx 的同一个事务里构造 admin、sessions 与 api_tokens 三个 repository。
type AuthTx struct {
	db *DB
}

func NewAuthTx(db *DB) *AuthTx { return &AuthTx{db: db} }

func (t *AuthTx) InTx(ctx context.Context, fn func(auth.AdminStore, auth.SessionStore, auth.TokenStore) error) error {
	return t.db.WithTx(ctx, func(q Querier) error {
		return fn(NewAdmins(q), NewSessions(q), NewTokens(q))
	})
}
