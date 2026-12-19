package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/user"
)

var _ user.Store = (*Users)(nil)

// Users 是 users 与 user_inbounds 两张表的 repository，实现 user.Store。
type Users struct {
	q Querier
}

func NewUsers(q Querier) *Users { return &Users{q: q} }

const userColumns = "id, name, enabled, quota_bytes, expires_at, reset_day, sub_token, created_at, suspended"

func scanUser(row interface{ Scan(...any) error }) (user.User, error) {
	var (
		u                user.User
		enabled, created int64
		expires          sql.NullInt64
		suspended        string
	)
	if err := row.Scan(&u.ID, &u.Name, &enabled, &u.QuotaBytes, &expires, &u.ResetDay, &u.SubToken, &created, &suspended); err != nil {
		return user.User{}, err
	}
	u.Enabled = enabled == 1
	u.Suspended = user.Suspension(suspended)
	u.CreatedAt = time.Unix(created, 0).UTC()
	if expires.Valid {
		t := time.Unix(expires.Int64, 0).UTC()
		u.ExpiresAt = &t
	}
	u.InboundIDs = []int64{} // 没有绑定时也要序列化成 []，不是 null
	return u, nil
}

func nullableUnix(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.Unix()
}

// List 按 id 升序返回所有用户（含停用的），InboundIDs 已填。
func (s *Users) List(ctx context.Context) ([]user.User, error) {
	rows, err := s.q.QueryContext(ctx, "SELECT "+userColumns+" FROM users ORDER BY id")
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	var out []user.User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan user: %w", err)
		}
		out = append(out, u)
	}
	err = rows.Err()
	rows.Close() // 先关掉再发下一条查询：事务里同一时刻只能有一条活动的查询
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}

	byUser := make(map[int64]*user.User, len(out))
	for i := range out {
		byUser[out[i].ID] = &out[i]
	}
	brows, err := s.q.QueryContext(ctx, "SELECT user_id, inbound_id FROM user_inbounds ORDER BY user_id, inbound_id")
	if err != nil {
		return nil, fmt.Errorf("list user bindings: %w", err)
	}
	defer brows.Close()
	for brows.Next() {
		var userID, inboundID int64
		if err := brows.Scan(&userID, &inboundID); err != nil {
			return nil, fmt.Errorf("scan user binding: %w", err)
		}
		if u := byUser[userID]; u != nil {
			u.InboundIDs = append(u.InboundIDs, inboundID)
		}
	}
	if err := brows.Err(); err != nil {
		return nil, fmt.Errorf("list user bindings: %w", err)
	}
	return out, nil
}

// Get 返回指定用户；不存在时返回 user.ErrNotFound。
func (s *Users) Get(ctx context.Context, id int64) (user.User, error) {
	u, err := scanUser(s.q.QueryRowContext(ctx, "SELECT "+userColumns+" FROM users WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return user.User{}, user.ErrNotFound
	}
	if err != nil {
		return user.User{}, fmt.Errorf("get user: %w", err)
	}
	rows, err := s.q.QueryContext(ctx, "SELECT inbound_id FROM user_inbounds WHERE user_id = ? ORDER BY inbound_id", id)
	if err != nil {
		return user.User{}, fmt.Errorf("get user bindings: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var inboundID int64
		if err := rows.Scan(&inboundID); err != nil {
			return user.User{}, fmt.Errorf("scan user binding: %w", err)
		}
		u.InboundIDs = append(u.InboundIDs, inboundID)
	}
	if err := rows.Err(); err != nil {
		return user.User{}, fmt.Errorf("get user bindings: %w", err)
	}
	return u, nil
}

// ByToken 返回订阅令牌为 token 的用户，InboundIDs 不填（订阅从绑定表取节点）；没有时返回 user.ErrNotFound。
// 走 sub_token 的唯一索引。
func (s *Users) ByToken(ctx context.Context, token string) (user.User, error) {
	u, err := scanUser(s.q.QueryRowContext(ctx, "SELECT "+userColumns+" FROM users WHERE sub_token = ?", token))
	if errors.Is(err, sql.ErrNoRows) {
		return user.User{}, user.ErrNotFound
	}
	if err != nil {
		return user.User{}, fmt.Errorf("get user by subscription token: %w", err) // 不带令牌本身：错误会进日志
	}
	return u, nil
}

// SetSubToken 换掉用户的订阅令牌，旧令牌随即查不到。不存在时返回 user.ErrNotFound。
func (s *Users) SetSubToken(ctx context.Context, id int64, token string) error {
	res, err := s.q.ExecContext(ctx, "UPDATE users SET sub_token = ? WHERE id = ?", token, id)
	if err != nil {
		return fmt.Errorf("set subscription token: %w", err)
	}
	return userRowExpected(res, "set subscription token")
}

// Create 写入 u（忽略其 ID 与 InboundIDs），返回带上自增 ID 的用户。
func (s *Users) Create(ctx context.Context, u user.User) (user.User, error) {
	res, err := s.q.ExecContext(ctx,
		"INSERT INTO users (name, enabled, quota_bytes, expires_at, reset_day, sub_token, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)",
		u.Name, u.Enabled, u.QuotaBytes, nullableUnix(u.ExpiresAt), u.ResetDay, u.SubToken, u.CreatedAt.Unix())
	if err != nil {
		return user.User{}, fmt.Errorf("create user: %w", err)
	}
	if u.ID, err = res.LastInsertId(); err != nil {
		return user.User{}, fmt.Errorf("create user: %w", err)
	}
	u.InboundIDs = []int64{}
	return u, nil
}

// Update 覆盖 u.ID 对应用户的名称、启用状态、配额、到期与重置日（订阅令牌和创建时间不变）；不存在时返回 user.ErrNotFound。
func (s *Users) Update(ctx context.Context, u user.User) error {
	res, err := s.q.ExecContext(ctx,
		"UPDATE users SET name = ?, enabled = ?, quota_bytes = ?, expires_at = ?, reset_day = ? WHERE id = ?",
		u.Name, u.Enabled, u.QuotaBytes, nullableUnix(u.ExpiresAt), u.ResetDay, u.ID)
	if err != nil {
		return fmt.Errorf("update user: %w", err)
	}
	return userRowExpected(res, "update user")
}

// SetSuspended 记录配额判定算出的暂停原因（user.NotSuspended 表示恢复）。不存在时返回 user.ErrNotFound。
func (s *Users) SetSuspended(ctx context.Context, id int64, reason user.Suspension) error {
	res, err := s.q.ExecContext(ctx, "UPDATE users SET suspended = ? WHERE id = ?", string(reason), id)
	if err != nil {
		return fmt.Errorf("suspend user: %w", err)
	}
	return userRowExpected(res, "suspend user")
}

// Delete 删除用户；绑定由外键级联删除。不存在时返回 user.ErrNotFound。
func (s *Users) Delete(ctx context.Context, id int64) error {
	res, err := s.q.ExecContext(ctx, "DELETE FROM users WHERE id = ?", id)
	if err != nil {
		return fmt.Errorf("delete user: %w", err)
	}
	return userRowExpected(res, "delete user")
}

func userRowExpected(res sql.Result, op string) error {
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	if n == 0 {
		return user.ErrNotFound
	}
	return nil
}

// Bind 记录用户在入站下的凭据。已绑定时报错：覆盖凭据会悄悄让客户端失效，要换凭据应当先 Unbind。
func (s *Users) Bind(ctx context.Context, userID, inboundID int64, c user.Credential) error {
	if _, err := s.q.ExecContext(ctx,
		"INSERT INTO user_inbounds (user_id, inbound_id, uuid, password) VALUES (?, ?, ?, ?)",
		userID, inboundID, c.UUID, c.Password); err != nil {
		return fmt.Errorf("bind user %d to inbound %d: %w", userID, inboundID, err)
	}
	return nil
}

// Unbind 解除绑定并删除凭据；本来就没有绑定也不报错。
func (s *Users) Unbind(ctx context.Context, userID, inboundID int64) error {
	if _, err := s.q.ExecContext(ctx, "DELETE FROM user_inbounds WHERE user_id = ? AND inbound_id = ?", userID, inboundID); err != nil {
		return fmt.Errorf("unbind user %d from inbound %d: %w", userID, inboundID, err)
	}
	return nil
}

// ActiveBindings 返回所有应当写进 sing-box 配置的绑定：管理员启用、且没有被配额判定暂停（超额、到期）的用户的那些，
// 按入站 id、再按用户 id 排序（顺序固定，相同的数据库状态才会生成逐字节相同的配置）。
func (s *Users) ActiveBindings(ctx context.Context) ([]user.Binding, error) {
	return s.bindings(ctx, "WHERE u.enabled = 1 AND u.suspended = ''")
}

// Names 返回所有用户的 id → 名称（名称也是 sing-box 里的用户名）。
func (s *Users) Names(ctx context.Context) (map[int64]string, error) {
	rows, err := s.q.QueryContext(ctx, "SELECT id, name FROM users")
	if err != nil {
		return nil, fmt.Errorf("list user names: %w", err)
	}
	defer rows.Close()
	out := map[int64]string{}
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, fmt.Errorf("scan user name: %w", err)
		}
		out[id] = name
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list user names: %w", err)
	}
	return out, nil
}

// Bindings 返回所有绑定（含停用、被暂停用户的），分享链接用：管理员要能把凭据发给暂时不可用的用户。
// 顺序同 ActiveBindings。
func (s *Users) Bindings(ctx context.Context) ([]user.Binding, error) {
	return s.bindings(ctx, "")
}

func (s *Users) bindings(ctx context.Context, where string) ([]user.Binding, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT ui.user_id, u.name, ui.inbound_id, ui.uuid, ui.password
		FROM user_inbounds ui JOIN users u ON u.id = ui.user_id `+where+` ORDER BY ui.inbound_id, ui.user_id`)
	if err != nil {
		return nil, fmt.Errorf("list bindings: %w", err)
	}
	defer rows.Close()
	var out []user.Binding
	for rows.Next() {
		var b user.Binding
		if err := rows.Scan(&b.UserID, &b.UserName, &b.InboundID, &b.UUID, &b.Password); err != nil {
			return nil, fmt.Errorf("scan binding: %w", err)
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list bindings: %w", err)
	}
	return out, nil
}
