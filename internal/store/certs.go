package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/knifelf/3s-ui/internal/cert"
)

var _ cert.Store = (*Certs)(nil)

// Certs 是 certs 表的 repository，实现 cert.Store；ACME 设置存在 settings 表的 cert.SettingKey 里（一个 JSON）。
type Certs struct {
	q Querier
}

func NewCerts(q Querier) *Certs { return &Certs{q: q} }

const certColumns = "id, domain, source, names, challenge, dns_provider, status, not_after, cert_file, key_file, last_result, last_error, last_result_at, created_at"

// unixTime 把 0 读成零值时间：表里 0 表示"没有"。
func unixTime(sec int64) time.Time {
	if sec == 0 {
		return time.Time{}
	}
	return time.Unix(sec, 0).UTC()
}

func unixSeconds(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func scanCert(row interface{ Scan(...any) error }) (cert.Cert, error) {
	var (
		c                                        cert.Cert
		source, names, challenge, status, result string
		notAfter, lastResultAt, createdAt        int64
	)
	if err := row.Scan(&c.ID, &c.Domain, &source, &names, &challenge, &c.Provider, &status, &notAfter, &c.CertFile, &c.KeyFile, &result, &c.LastError, &lastResultAt, &createdAt); err != nil {
		return cert.Cert{}, err
	}
	c.Source, c.Names = cert.Source(source), strings.Fields(names)
	c.Challenge, c.Status, c.LastResult = cert.Challenge(challenge), cert.Status(status), cert.Result(result)
	c.NotAfter, c.LastResultAt, c.CreatedAt = unixTime(notAfter), unixTime(lastResultAt), unixTime(createdAt)
	if c.Source == cert.SourceCustom {
		// 上传的证书没有验证方式；列里是 schema.sql 的缺省值，读出时清空，不让它冒充 http-01。
		c.Challenge, c.Provider = "", ""
	}
	return c, nil
}

// List 按 id 升序返回全部证书。
func (s *Certs) List(ctx context.Context) ([]cert.Cert, error) {
	rows, err := s.q.QueryContext(ctx, "SELECT "+certColumns+" FROM certs ORDER BY id")
	if err != nil {
		return nil, fmt.Errorf("list certs: %w", err)
	}
	defer rows.Close()
	var out []cert.Cert
	for rows.Next() {
		c, err := scanCert(rows)
		if err != nil {
			return nil, fmt.Errorf("scan cert: %w", err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list certs: %w", err)
	}
	return out, nil
}

func (s *Certs) one(ctx context.Context, where string, arg any) (cert.Cert, error) {
	c, err := scanCert(s.q.QueryRowContext(ctx, "SELECT "+certColumns+" FROM certs WHERE "+where+" = ?", arg))
	if errors.Is(err, sql.ErrNoRows) {
		return cert.Cert{}, cert.ErrNotFound
	}
	if err != nil {
		return cert.Cert{}, fmt.Errorf("get cert: %w", err)
	}
	return c, nil
}

// Get 返回指定证书；不存在时返回 cert.ErrNotFound。
func (s *Certs) Get(ctx context.Context, id int64) (cert.Cert, error) { return s.one(ctx, "id", id) }

// ByDomain 按域名取证书；不存在时返回 cert.ErrNotFound。
func (s *Certs) ByDomain(ctx context.Context, domain string) (cert.Cert, error) {
	return s.one(ctx, "domain", domain)
}

// namesColumn 是 Names 在库里的写法；没给就是 domain 一个。
func namesColumn(c cert.Cert) string { return cmp.Or(strings.Join(c.Names, " "), c.Domain) }

// Create 写入 c（忽略其 ID），返回带上自增 ID 的证书（Source、Names 是写进库里的值）。
// Source 缺省 acme；custom 证书没有验证方式，challenge 列写缺省值（读出时清空，见 scanCert）。
func (s *Certs) Create(ctx context.Context, c cert.Cert) (cert.Cert, error) {
	c.Source = cmp.Or(c.Source, cert.SourceACME)
	c.Names = strings.Fields(namesColumn(c))
	challenge := c.Challenge
	if c.Source == cert.SourceCustom {
		challenge = cert.ChallengeHTTP01
	}
	res, err := s.q.ExecContext(ctx,
		`INSERT INTO certs (domain, source, names, challenge, dns_provider, status, not_after, cert_file, key_file, last_result, last_error, last_result_at, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.Domain, c.Source, namesColumn(c), challenge, c.Provider, c.Status, unixSeconds(c.NotAfter), c.CertFile, c.KeyFile, c.LastResult, c.LastError, unixSeconds(c.LastResultAt), unixSeconds(c.CreatedAt))
	if err != nil {
		return cert.Cert{}, fmt.Errorf("create cert: %w", err)
	}
	if c.ID, err = res.LastInsertId(); err != nil {
		return cert.Cert{}, fmt.Errorf("create cert: %w", err)
	}
	return c, nil
}

// UpdateState 覆盖 c.ID 对应证书的状态、覆盖的域名、文件、到期时间与最近一次结果（不动域名、来源与创建时间）；
// 不存在时返回 cert.ErrNotFound。
func (s *Certs) UpdateState(ctx context.Context, c cert.Cert) error {
	res, err := s.q.ExecContext(ctx,
		`UPDATE certs SET status = ?, names = ?, not_after = ?, cert_file = ?, key_file = ?, last_result = ?, last_error = ?, last_result_at = ? WHERE id = ?`,
		c.Status, namesColumn(c), unixSeconds(c.NotAfter), c.CertFile, c.KeyFile, c.LastResult, c.LastError, unixSeconds(c.LastResultAt), c.ID)
	return certAffected(res, err, "update cert")
}

// Delete 删除证书记录；不存在时返回 cert.ErrNotFound。
func (s *Certs) Delete(ctx context.Context, id int64) error {
	res, err := s.q.ExecContext(ctx, "DELETE FROM certs WHERE id = ?", id)
	return certAffected(res, err, "delete cert")
}

func certAffected(res sql.Result, err error, op string) error {
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	if n == 0 {
		return cert.ErrNotFound
	}
	return nil
}

// InboundsUsing 返回引用证书 id 的入站名称（含停用的），按 id 排序。入站的 TLS 是一列 JSON，
// 按惯例不在 SQL 里查它的内部字段，所以读出全部入站再筛：入站至多几十个。
func (s *Certs) InboundsUsing(ctx context.Context, id int64) ([]string, error) {
	all, err := NewInbounds(s.q).List(ctx)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, in := range all {
		if in.TLS.CertID == id {
			names = append(names, in.Name)
		}
	}
	return names, nil
}

// PanelUses 报告面板自身的 HTTPS 是否选用了证书 id。
func (s *Certs) PanelUses(ctx context.Context, id int64) (bool, error) {
	cur, err := NewPanelHTTPS(s.q).CertID(ctx)
	return err == nil && cur == id, err
}

// Settings 读 ACME 设置；没保存过时 ok 为 false。
func (s *Certs) Settings(ctx context.Context) (cert.Settings, bool, error) {
	raw, err := NewSettings(s.q).Get(ctx, cert.SettingKey)
	if errors.Is(err, ErrNotFound) {
		return cert.Settings{}, false, nil
	}
	if err != nil {
		return cert.Settings{}, false, err
	}
	var v cert.Settings
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return cert.Settings{}, false, fmt.Errorf("setting %q: %w", cert.SettingKey, err)
	}
	return v, true, nil
}

// SaveSettings 整体写入 ACME 设置。
func (s *Certs) SaveSettings(ctx context.Context, v cert.Settings) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("encode cert settings: %w", err)
	}
	return NewSettings(s.q).Set(ctx, cert.SettingKey, string(raw))
}

// DNSCredentials 读提供商 id 已加密的凭据（settings 表里 base64 的一个值）；没保存过时 ok 为 false。
func (s *Certs) DNSCredentials(ctx context.Context, id string) ([]byte, bool, error) {
	raw, err := NewSettings(s.q).Get(ctx, cert.DNSCredentialKey(id))
	if errors.Is(err, ErrNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	sealed, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return nil, false, fmt.Errorf("setting %q: %w", cert.DNSCredentialKey(id), err)
	}
	return sealed, true, nil
}

// SaveDNSCredentials 整体写入提供商 id 已加密的凭据。
func (s *Certs) SaveDNSCredentials(ctx context.Context, id string, sealed []byte) error {
	return NewSettings(s.q).Set(ctx, cert.DNSCredentialKey(id), base64.StdEncoding.EncodeToString(sealed))
}

// DeleteDNSCredentials 清除提供商 id 的凭据；本来就没有也不是错误。
func (s *Certs) DeleteDNSCredentials(ctx context.Context, id string) error {
	if _, err := s.q.ExecContext(ctx, "DELETE FROM settings WHERE key = ?", cert.DNSCredentialKey(id)); err != nil {
		return fmt.Errorf("delete %s credentials: %w", id, err)
	}
	return nil
}
