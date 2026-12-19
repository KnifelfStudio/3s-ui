package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/auth"
)

var _ auth.SessionStore = (*Sessions)(nil)

// Sessions 是 sessions 表的 repository，实现 auth.SessionStore。时间以 Unix 秒存储。
type Sessions struct {
	q Querier
}

func NewSessions(q Querier) *Sessions { return &Sessions{q: q} }

func (s *Sessions) Create(ctx context.Context, sess auth.Session) error {
	_, err := s.q.ExecContext(ctx,
		"INSERT INTO sessions (id_hash, created_at, expires_at) VALUES (?, ?, ?)",
		sess.IDHash, sess.CreatedAt.Unix(), sess.ExpiresAt.Unix())
	if err != nil {
		return fmt.Errorf("create session: %w", err)
	}
	return nil
}

func (s *Sessions) Get(ctx context.Context, idHash string) (auth.Session, bool, error) {
	var created, expires int64
	err := s.q.QueryRowContext(ctx, "SELECT created_at, expires_at FROM sessions WHERE id_hash = ?", idHash).
		Scan(&created, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return auth.Session{}, false, nil
	}
	if err != nil {
		return auth.Session{}, false, fmt.Errorf("get session: %w", err)
	}
	return auth.Session{IDHash: idHash, CreatedAt: time.Unix(created, 0), ExpiresAt: time.Unix(expires, 0)}, true, nil
}

func (s *Sessions) Extend(ctx context.Context, idHash string, expiresAt time.Time) error {
	_, err := s.q.ExecContext(ctx, "UPDATE sessions SET expires_at = ? WHERE id_hash = ?", expiresAt.Unix(), idHash)
	if err != nil {
		return fmt.Errorf("extend session: %w", err)
	}
	return nil
}

func (s *Sessions) Delete(ctx context.Context, idHash string) error {
	return s.exec(ctx, "delete session", "DELETE FROM sessions WHERE id_hash = ?", idHash)
}

// DeleteExcept 删除除 keepIDHash 以外的所有会话；keepIDHash 为空则全部删除（没有行的 id_hash 为空）。
func (s *Sessions) DeleteExcept(ctx context.Context, keepIDHash string) error {
	return s.exec(ctx, "delete sessions", "DELETE FROM sessions WHERE id_hash <> ?", keepIDHash)
}

func (s *Sessions) DeleteExpired(ctx context.Context, now time.Time) error {
	return s.exec(ctx, "delete expired sessions", "DELETE FROM sessions WHERE expires_at <= ?", now.Unix())
}

func (s *Sessions) exec(ctx context.Context, what, query string, args ...any) error {
	if _, err := s.q.ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}
