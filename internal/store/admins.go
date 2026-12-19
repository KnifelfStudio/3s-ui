package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/KnifelfStudio/cantabox/internal/auth"
)

var _ auth.AdminStore = (*Admins)(nil)

// mustChangeKey 是"必须先改掉默认凭据"在 settings 里的键，存在即为真。
const mustChangeKey = "auth.must_change_credentials"

// Admins 是 admin 表（唯一管理员）的 repository，实现 auth.AdminStore。
type Admins struct {
	q Querier
}

func NewAdmins(q Querier) *Admins { return &Admins{q: q} }

func (a *Admins) Get(ctx context.Context) (auth.Admin, bool, error) {
	var admin auth.Admin
	var totpEnabled int
	err := a.q.QueryRowContext(ctx,
		"SELECT username, password_hash, totp_secret, totp_enabled, totp_last_step FROM admin WHERE id = 1").
		Scan(&admin.Username, &admin.PasswordHash, &admin.TOTP.Secret, &totpEnabled, &admin.TOTP.LastStep)
	if errors.Is(err, sql.ErrNoRows) {
		return auth.Admin{}, false, nil
	}
	if err != nil {
		return auth.Admin{}, false, fmt.Errorf("get admin: %w", err)
	}
	admin.TOTP.Enabled = totpEnabled == 1
	var n int
	if err := a.q.QueryRowContext(ctx, "SELECT COUNT(*) FROM settings WHERE key = ?", mustChangeKey).Scan(&n); err != nil {
		return auth.Admin{}, false, fmt.Errorf("get admin: %w", err)
	}
	admin.MustChange = n == 1
	return admin, true, nil
}

// Save 创建或覆盖唯一的管理员的用户名和密码哈希；不碰两步验证状态（那是 SetTOTP 的事），
// 这样改密码时读到的旧快照不会把刚开启的两步验证写回去。
func (a *Admins) Save(ctx context.Context, admin auth.Admin) error {
	_, err := a.q.ExecContext(ctx,
		`INSERT INTO admin (id, username, password_hash) VALUES (1, ?, ?)
		 ON CONFLICT (id) DO UPDATE SET username = excluded.username, password_hash = excluded.password_hash`,
		admin.Username, admin.PasswordHash)
	if err != nil {
		return fmt.Errorf("save admin: %w", err)
	}
	return nil
}

// SetTOTP 整体替换两步验证状态（开启、确认、停用都走这里）。管理员尚不存在时什么也不做。
func (a *Admins) SetTOTP(ctx context.Context, t auth.TOTP) error {
	enabled := 0
	if t.Enabled {
		enabled = 1
	}
	_, err := a.q.ExecContext(ctx,
		"UPDATE admin SET totp_secret = ?, totp_enabled = ?, totp_last_step = ? WHERE id = 1",
		t.Secret, enabled, t.LastStep)
	if err != nil {
		return fmt.Errorf("set totp: %w", err)
	}
	return nil
}

// ClaimTOTPStep 把 step 记为已使用的时间步：只有它比库里记录的更大时才成功。
// 比较与写入是同一条 UPDATE，两个并发请求拿着同一个验证码，只有一个能成功。
func (a *Admins) ClaimTOTPStep(ctx context.Context, step int64) (bool, error) {
	res, err := a.q.ExecContext(ctx,
		"UPDATE admin SET totp_last_step = ? WHERE id = 1 AND totp_last_step < ?", step, step)
	if err != nil {
		return false, fmt.Errorf("claim totp step: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("claim totp step: %w", err)
	}
	return n == 1, nil
}

// SetMustChange 写入或删除 mustChangeKey。
func (a *Admins) SetMustChange(ctx context.Context, must bool) error {
	var err error
	if must {
		_, err = a.q.ExecContext(ctx, "INSERT INTO settings (key, value) VALUES (?, '1') ON CONFLICT (key) DO UPDATE SET value = '1'", mustChangeKey)
	} else {
		_, err = a.q.ExecContext(ctx, "DELETE FROM settings WHERE key = ?", mustChangeKey)
	}
	if err != nil {
		return fmt.Errorf("set must-change: %w", err)
	}
	return nil
}
