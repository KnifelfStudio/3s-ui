package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/cert"
	"github.com/KnifelfStudio/cantabox/internal/inbound"
)

var _ inbound.Store = (*Inbounds)(nil)

// Inbounds 是 inbounds 表的 repository，实现 inbound.Store。
type Inbounds struct {
	q Querier
}

func NewInbounds(q Querier) *Inbounds { return &Inbounds{q: q} }

const inboundColumns = "id, name, protocol, port, enabled, node_address, listener, tls, transport, options, created_at"

func scanInbound(row interface{ Scan(...any) error }) (inbound.Inbound, error) {
	var (
		in                         inbound.Inbound
		enabled, created           int64
		listenerJSON, tlsJSON      string
		transportJSON, optionsJSON string
	)
	if err := row.Scan(&in.ID, &in.Name, &in.Protocol, &in.Port, &enabled, &in.NodeAddress, &listenerJSON, &tlsJSON, &transportJSON, &optionsJSON, &created); err != nil {
		return inbound.Inbound{}, err
	}
	in.Enabled = enabled == 1
	in.CreatedAt = time.Unix(created, 0).UTC()
	for _, c := range []struct {
		raw string
		dst any
	}{{listenerJSON, &in.Listener}, {tlsJSON, &in.TLS}, {transportJSON, &in.Transport}, {optionsJSON, &in.Options}} {
		if err := json.Unmarshal([]byte(c.raw), c.dst); err != nil {
			return inbound.Inbound{}, fmt.Errorf("inbound %d: decode json column: %w", in.ID, err)
		}
	}
	return in, nil
}

// inboundJSON 是入站里存成 JSON 的四列。
type inboundJSON struct{ listener, tls, transport, options string }

// encodeInbound 把 listener / tls / transport / options 序列化成要写入的四列。
func encodeInbound(in inbound.Inbound) (inboundJSON, error) {
	var out inboundJSON
	for _, c := range []struct {
		src any
		dst *string
	}{{in.Listener, &out.listener}, {in.TLS, &out.tls}, {in.Transport, &out.transport}, {in.Options, &out.options}} {
		b, err := json.Marshal(c.src)
		if err != nil {
			return inboundJSON{}, err
		}
		*c.dst = string(b)
	}
	return out, nil
}

// List 按 id 升序（即创建顺序）返回所有入站，包括已停用的。
func (s *Inbounds) List(ctx context.Context) ([]inbound.Inbound, error) {
	rows, err := s.q.QueryContext(ctx, "SELECT "+inboundColumns+" FROM inbounds ORDER BY id")
	if err != nil {
		return nil, fmt.Errorf("list inbounds: %w", err)
	}
	defer rows.Close()
	var out []inbound.Inbound
	for rows.Next() {
		in, err := scanInbound(rows)
		if err != nil {
			return nil, fmt.Errorf("scan inbound: %w", err)
		}
		out = append(out, in)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list inbounds: %w", err)
	}
	return out, nil
}

// Get 返回指定入站；不存在时返回 inbound.ErrNotFound。
func (s *Inbounds) Get(ctx context.Context, id int64) (inbound.Inbound, error) {
	in, err := scanInbound(s.q.QueryRowContext(ctx, "SELECT "+inboundColumns+" FROM inbounds WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return inbound.Inbound{}, inbound.ErrNotFound
	}
	if err != nil {
		return inbound.Inbound{}, fmt.Errorf("get inbound: %w", err)
	}
	return in, nil
}

// Create 写入 in（忽略其 ID），返回带上自增 ID 的入站。
func (s *Inbounds) Create(ctx context.Context, in inbound.Inbound) (inbound.Inbound, error) {
	j, err := encodeInbound(in)
	if err != nil {
		return inbound.Inbound{}, fmt.Errorf("encode inbound: %w", err)
	}
	res, err := s.q.ExecContext(ctx,
		"INSERT INTO inbounds (name, protocol, port, enabled, node_address, listener, tls, transport, options, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		in.Name, in.Protocol, in.Port, in.Enabled, in.NodeAddress, j.listener, j.tls, j.transport, j.options, in.CreatedAt.Unix())
	if err != nil {
		return inbound.Inbound{}, fmt.Errorf("create inbound: %w", err)
	}
	if in.ID, err = res.LastInsertId(); err != nil {
		return inbound.Inbound{}, fmt.Errorf("create inbound: %w", err)
	}
	return in, nil
}

// Update 覆盖 in.ID 对应入站的可变字段（协议与创建时间不变）；不存在时返回 inbound.ErrNotFound。
func (s *Inbounds) Update(ctx context.Context, in inbound.Inbound) error {
	j, err := encodeInbound(in)
	if err != nil {
		return fmt.Errorf("encode inbound: %w", err)
	}
	res, err := s.q.ExecContext(ctx,
		"UPDATE inbounds SET name = ?, port = ?, enabled = ?, node_address = ?, listener = ?, tls = ?, transport = ?, options = ? WHERE id = ?",
		in.Name, in.Port, in.Enabled, in.NodeAddress, j.listener, j.tls, j.transport, j.options, in.ID)
	if err != nil {
		return fmt.Errorf("update inbound: %w", err)
	}
	return expectOneRow(res, "update inbound", inbound.ErrNotFound)
}

// Delete 删除入站；不存在时返回 inbound.ErrNotFound。
func (s *Inbounds) Delete(ctx context.Context, id int64) error {
	res, err := s.q.ExecContext(ctx, "DELETE FROM inbounds WHERE id = ?", id)
	if err != nil {
		return fmt.Errorf("delete inbound: %w", err)
	}
	return expectOneRow(res, "delete inbound", inbound.ErrNotFound)
}

// Cert 返回入站可以引用的面板证书 id（certs 表）；不存在时 ok 为 false。
// 入站的校验与 core.Builder 都经它判断证书能不能用，"已签发"的含义因此只有这一处。
func (s *Inbounds) Cert(ctx context.Context, id int64) (inbound.PanelCert, bool, error) {
	var (
		c      inbound.PanelCert
		status string
	)
	err := s.q.QueryRowContext(ctx, "SELECT domain, status, cert_file, key_file FROM certs WHERE id = ?", id).Scan(&c.Domain, &status, &c.CertFile, &c.KeyFile)
	if errors.Is(err, sql.ErrNoRows) {
		return inbound.PanelCert{}, false, nil
	}
	if err != nil {
		return inbound.PanelCert{}, false, fmt.Errorf("get cert %d: %w", id, err)
	}
	c.Issued = cert.Status(status) == cert.StatusIssued && c.CertFile != "" && c.KeyFile != ""
	return c, true, nil
}

// expectOneRow 在 UPDATE/DELETE 没有命中任何行时返回 notFound（该资源的"不存在"错误）。
func expectOneRow(res sql.Result, op string, notFound error) error {
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	if n == 0 {
		return notFound
	}
	return nil
}
