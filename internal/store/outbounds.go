package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/route"
)

var _ route.Store = (*Outbounds)(nil)

// Outbounds 是 outbounds 表的 repository，实现 route.Store。
type Outbounds struct {
	q Querier
}

func NewOutbounds(q Querier) *Outbounds { return &Outbounds{q: q} }

const outboundColumns = "id, tag, type, options, sealed_key, created_at"

func scanOutbound(row interface{ Scan(...any) error }) (route.Outbound, error) {
	var (
		o       route.Outbound
		options string
		created int64
	)
	if err := row.Scan(&o.ID, &o.Tag, &o.Type, &options, &o.SealedKey, &created); err != nil {
		return route.Outbound{}, err
	}
	o.CreatedAt = time.Unix(created, 0).UTC()
	if err := json.Unmarshal([]byte(options), &o.Options); err != nil {
		return route.Outbound{}, fmt.Errorf("outbound %d: decode options: %w", o.ID, err)
	}
	return o, nil
}

// List 按 id 升序（即创建顺序）返回所有出站。
func (s *Outbounds) List(ctx context.Context) ([]route.Outbound, error) {
	rows, err := s.q.QueryContext(ctx, "SELECT "+outboundColumns+" FROM outbounds ORDER BY id")
	if err != nil {
		return nil, fmt.Errorf("list outbounds: %w", err)
	}
	defer rows.Close()
	var out []route.Outbound
	for rows.Next() {
		o, err := scanOutbound(rows)
		if err != nil {
			return nil, fmt.Errorf("scan outbound: %w", err)
		}
		out = append(out, o)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list outbounds: %w", err)
	}
	return out, nil
}

// Get 返回指定出站；不存在时返回 route.ErrNotFound。
func (s *Outbounds) Get(ctx context.Context, id int64) (route.Outbound, error) {
	o, err := scanOutbound(s.q.QueryRowContext(ctx, "SELECT "+outboundColumns+" FROM outbounds WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return route.Outbound{}, route.ErrNotFound
	}
	if err != nil {
		return route.Outbound{}, fmt.Errorf("get outbound: %w", err)
	}
	return o, nil
}

// encodeOptions 是 options 列的内容。明文私钥在这里被拒绝：它只该以 SealedKey（密文）落库，
// route.Service 漏了加密这一步也不会让私钥以明文躺进库里。
func encodeOptions(o route.Outbound) (string, error) {
	if o.Options.PrivateKey != "" {
		return "", errors.New("encode outbound: refusing to store a plaintext private key")
	}
	b, err := json.Marshal(o.Options)
	if err != nil {
		return "", fmt.Errorf("encode outbound: %w", err)
	}
	return string(b), nil
}

// Create 写入 o（忽略其 ID），返回带上自增 ID 的出站。
func (s *Outbounds) Create(ctx context.Context, o route.Outbound) (route.Outbound, error) {
	options, err := encodeOptions(o)
	if err != nil {
		return route.Outbound{}, err
	}
	res, err := s.q.ExecContext(ctx, "INSERT INTO outbounds (tag, type, options, sealed_key, created_at) VALUES (?, ?, ?, ?, ?)",
		o.Tag, o.Type, options, o.SealedKey, o.CreatedAt.Unix())
	if err != nil {
		return route.Outbound{}, fmt.Errorf("create outbound: %w", err)
	}
	if o.ID, err = res.LastInsertId(); err != nil {
		return route.Outbound{}, fmt.Errorf("create outbound: %w", err)
	}
	return o, nil
}

// Update 覆盖 o.ID 对应出站的 tag、类型、参数与私钥密文（创建时间不变）；不存在时返回 route.ErrNotFound。
func (s *Outbounds) Update(ctx context.Context, o route.Outbound) error {
	options, err := encodeOptions(o)
	if err != nil {
		return err
	}
	res, err := s.q.ExecContext(ctx, "UPDATE outbounds SET tag = ?, type = ?, options = ?, sealed_key = ? WHERE id = ?", o.Tag, o.Type, options, o.SealedKey, o.ID)
	if err != nil {
		return fmt.Errorf("update outbound: %w", err)
	}
	return expectOneRow(res, "update outbound", route.ErrNotFound)
}

// Delete 删除出站；不存在时返回 route.ErrNotFound。
func (s *Outbounds) Delete(ctx context.Context, id int64) error {
	res, err := s.q.ExecContext(ctx, "DELETE FROM outbounds WHERE id = ?", id)
	if err != nil {
		return fmt.Errorf("delete outbound: %w", err)
	}
	return expectOneRow(res, "delete outbound", route.ErrNotFound)
}
