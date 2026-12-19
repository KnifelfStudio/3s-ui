package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/auth"
)

var _ auth.TokenStore = (*Tokens)(nil)

// Tokens 是 api_tokens 表的 repository，实现 auth.TokenStore。时间以 Unix 秒存储，last_used_at 为 NULL 表示从未使用。
type Tokens struct {
	q Querier
}

func NewTokens(q Querier) *Tokens { return &Tokens{q: q} }

func (t *Tokens) Create(ctx context.Context, tokenHash string, tok auth.APIToken) (int64, error) {
	res, err := t.q.ExecContext(ctx,
		"INSERT INTO api_tokens (token_hash, hint, note, created_at) VALUES (?, ?, ?, ?)",
		tokenHash, tok.Hint, tok.Note, tok.CreatedAt.Unix())
	if err != nil {
		return 0, fmt.Errorf("create api token: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("create api token: %w", err)
	}
	return id, nil
}

const tokenColumns = "id, hint, note, created_at, last_used_at"

func scanToken(row interface{ Scan(...any) error }) (auth.APIToken, error) {
	var (
		tok     auth.APIToken
		created int64
		used    sql.NullInt64
	)
	if err := row.Scan(&tok.ID, &tok.Hint, &tok.Note, &created, &used); err != nil {
		return auth.APIToken{}, err
	}
	tok.CreatedAt = time.Unix(created, 0)
	if used.Valid {
		tok.LastUsedAt = time.Unix(used.Int64, 0)
	}
	return tok, nil
}

func (t *Tokens) GetByHash(ctx context.Context, tokenHash string) (auth.APIToken, bool, error) {
	tok, err := scanToken(t.q.QueryRowContext(ctx, "SELECT "+tokenColumns+" FROM api_tokens WHERE token_hash = ?", tokenHash))
	if errors.Is(err, sql.ErrNoRows) {
		return auth.APIToken{}, false, nil
	}
	if err != nil {
		return auth.APIToken{}, false, fmt.Errorf("get api token: %w", err)
	}
	return tok, true, nil
}

// List 按创建时间从新到旧返回所有令牌（不含任何可用于鉴权的内容）。
func (t *Tokens) List(ctx context.Context) ([]auth.APIToken, error) {
	rows, err := t.q.QueryContext(ctx, "SELECT "+tokenColumns+" FROM api_tokens ORDER BY id DESC")
	if err != nil {
		return nil, fmt.Errorf("list api tokens: %w", err)
	}
	defer rows.Close()
	var out []auth.APIToken
	for rows.Next() {
		tok, err := scanToken(rows)
		if err != nil {
			return nil, fmt.Errorf("scan api token: %w", err)
		}
		out = append(out, tok)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list api tokens: %w", err)
	}
	return out, nil
}

// Delete 删除令牌；id 不存在时返回 false。
func (t *Tokens) Delete(ctx context.Context, id int64) (bool, error) {
	res, err := t.q.ExecContext(ctx, "DELETE FROM api_tokens WHERE id = ?", id)
	if err != nil {
		return false, fmt.Errorf("delete api token: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("delete api token: %w", err)
	}
	return n == 1, nil
}

func (t *Tokens) Touch(ctx context.Context, id int64, at time.Time) error {
	if _, err := t.q.ExecContext(ctx, "UPDATE api_tokens SET last_used_at = ? WHERE id = ?", at.Unix(), id); err != nil {
		return fmt.Errorf("touch api token: %w", err)
	}
	return nil
}

// DeleteAll 删除所有令牌，返回删除的个数。
func (t *Tokens) DeleteAll(ctx context.Context) (int, error) {
	res, err := t.q.ExecContext(ctx, "DELETE FROM api_tokens")
	if err != nil {
		return 0, fmt.Errorf("delete all api tokens: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("delete all api tokens: %w", err)
	}
	return int(n), nil
}
