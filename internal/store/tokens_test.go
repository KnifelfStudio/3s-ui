package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/auth"
)

func seedTokens(t *testing.T, tokens *Tokens, n int) {
	t.Helper()
	for i := range n {
		hash := string(rune('a' + i))
		if _, err := tokens.Create(context.Background(), hash, auth.APIToken{Hint: "1234", CreatedAt: time.Unix(1_700_000_000, 0)}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTokensDeleteAll(t *testing.T) {
	ctx := context.Background()
	tokens := NewTokens(newTestDB(t))

	if n, err := tokens.DeleteAll(ctx); err != nil || n != 0 {
		t.Fatalf("DeleteAll on an empty table = %d, %v; want 0, nil", n, err)
	}
	seedTokens(t, tokens, 3)
	if n, err := tokens.DeleteAll(ctx); err != nil || n != 3 {
		t.Fatalf("DeleteAll = %d, %v; want 3, nil", n, err)
	}
	if list, err := tokens.List(ctx); err != nil || len(list) != 0 {
		t.Errorf("List after DeleteAll = %v, %v; want empty", list, err)
	}
	if _, ok, err := tokens.GetByHash(ctx, "a"); err != nil || ok {
		t.Errorf("GetByHash after DeleteAll = %v, %v; want not found", ok, err)
	}
}

// AuthTx 交给 fn 的令牌仓库和另外两个在同一个事务里：fn 失败，令牌的删除跟着回滚；fn 成功才真正生效。
func TestAuthTxCoversTokens(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	tokens := NewTokens(db)
	seedTokens(t, tokens, 2)
	tx := NewAuthTx(db)

	boom := errors.New("boom")
	err := tx.InTx(ctx, func(_ auth.AdminStore, _ auth.SessionStore, tk auth.TokenStore) error {
		if n, err := tk.DeleteAll(ctx); err != nil || n != 2 {
			t.Fatalf("DeleteAll in tx = %d, %v; want 2, nil", n, err)
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("InTx = %v, want the callback's error", err)
	}
	if list, _ := tokens.List(ctx); len(list) != 2 {
		t.Fatalf("tokens after a rolled-back transaction = %d, want 2", len(list))
	}

	err = tx.InTx(ctx, func(_ auth.AdminStore, _ auth.SessionStore, tk auth.TokenStore) error {
		_, err := tk.DeleteAll(ctx)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if list, _ := tokens.List(ctx); len(list) != 0 {
		t.Errorf("tokens after a committed transaction = %d, want 0", len(list))
	}
}
