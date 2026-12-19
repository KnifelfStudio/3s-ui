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

var _ route.DNSStore = (*DNS)(nil)

// DNS 是 dns_servers、dns_rules 两张表与 DNS 设置的 repository，实现 route.DNSStore。
type DNS struct {
	q Querier
}

func NewDNS(q Querier) *DNS { return &DNS{q: q} }

// DNS 是同一个连接（事务）上的 DNS：出站的引用检查要看 DNS 服务器的 detour，见 route.Store。
func (s *Outbounds) DNS() route.DNSStore { return NewDNS(s.q) }

const dnsServerColumns = "id, tag, type, options, created_at"

func scanDNSServer(row interface{ Scan(...any) error }) (route.DNSServer, error) {
	var (
		v       route.DNSServer
		options string
		created int64
	)
	if err := row.Scan(&v.ID, &v.Tag, &v.Type, &options, &created); err != nil {
		return route.DNSServer{}, err
	}
	v.CreatedAt = time.Unix(created, 0).UTC()
	if err := json.Unmarshal([]byte(options), &v.Options); err != nil {
		return route.DNSServer{}, fmt.Errorf("DNS server %d: decode options: %w", v.ID, err)
	}
	return v, nil
}

// Servers 按 id 升序（即创建顺序）返回全部 DNS 服务器。
func (s *DNS) Servers(ctx context.Context) ([]route.DNSServer, error) {
	rows, err := s.q.QueryContext(ctx, "SELECT "+dnsServerColumns+" FROM dns_servers ORDER BY id")
	if err != nil {
		return nil, fmt.Errorf("list DNS servers: %w", err)
	}
	defer rows.Close()
	var out []route.DNSServer
	for rows.Next() {
		v, err := scanDNSServer(rows)
		if err != nil {
			return nil, fmt.Errorf("scan DNS server: %w", err)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list DNS servers: %w", err)
	}
	return out, nil
}

// Server 返回一个 DNS 服务器；不存在时返回 route.ErrDNSServerNotFound。
func (s *DNS) Server(ctx context.Context, id int64) (route.DNSServer, error) {
	v, err := scanDNSServer(s.q.QueryRowContext(ctx, "SELECT "+dnsServerColumns+" FROM dns_servers WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return route.DNSServer{}, route.ErrDNSServerNotFound
	}
	if err != nil {
		return route.DNSServer{}, fmt.Errorf("get DNS server: %w", err)
	}
	return v, nil
}

// CreateServer 写入 v（忽略其 ID），返回带上自增 ID 的服务器。
func (s *DNS) CreateServer(ctx context.Context, v route.DNSServer) (route.DNSServer, error) {
	options, err := json.Marshal(v.Options)
	if err != nil {
		return route.DNSServer{}, fmt.Errorf("encode DNS server: %w", err)
	}
	res, err := s.q.ExecContext(ctx, "INSERT INTO dns_servers (tag, type, options, created_at) VALUES (?, ?, ?, ?)",
		v.Tag, v.Type, string(options), v.CreatedAt.Unix())
	if err != nil {
		return route.DNSServer{}, fmt.Errorf("create DNS server: %w", err)
	}
	if v.ID, err = res.LastInsertId(); err != nil {
		return route.DNSServer{}, fmt.Errorf("create DNS server: %w", err)
	}
	return v, nil
}

// UpdateServer 覆盖 v.ID 对应服务器的 tag、类型与参数（创建时间不变）；不存在时返回 route.ErrDNSServerNotFound。
func (s *DNS) UpdateServer(ctx context.Context, v route.DNSServer) error {
	options, err := json.Marshal(v.Options)
	if err != nil {
		return fmt.Errorf("encode DNS server: %w", err)
	}
	res, err := s.q.ExecContext(ctx, "UPDATE dns_servers SET tag = ?, type = ?, options = ? WHERE id = ?", v.Tag, v.Type, string(options), v.ID)
	if err != nil {
		return fmt.Errorf("update DNS server: %w", err)
	}
	return expectOneRow(res, "update DNS server", route.ErrDNSServerNotFound)
}

// DeleteServer 删除服务器；不存在时返回 route.ErrDNSServerNotFound。
func (s *DNS) DeleteServer(ctx context.Context, id int64) error {
	res, err := s.q.ExecContext(ctx, "DELETE FROM dns_servers WHERE id = ?", id)
	if err != nil {
		return fmt.Errorf("delete DNS server: %w", err)
	}
	return expectOneRow(res, "delete DNS server", route.ErrDNSServerNotFound)
}

func (s *DNS) rules() ruleTable {
	return ruleTable{q: s.q, table: "dns_rules", target: "server", what: "DNS rule", notFound: route.ErrDNSRuleNotFound}
}

func toDNSRule(r ruleRow) route.DNSRule {
	return route.DNSRule{ID: r.ID, Name: r.Name, Enabled: r.Enabled, Match: r.Match, Action: r.Action, Server: r.Target, CreatedAt: r.CreatedAt}
}

func fromDNSRule(r route.DNSRule) ruleRow {
	return ruleRow{ID: r.ID, Name: r.Name, Enabled: r.Enabled, Match: r.Match, Action: r.Action, Target: r.Server, CreatedAt: r.CreatedAt}
}

// Rules 按顺序返回全部 DNS 规则。
func (s *DNS) Rules(ctx context.Context) ([]route.DNSRule, error) {
	rows, err := s.rules().list(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]route.DNSRule, 0, len(rows))
	for _, r := range rows {
		out = append(out, toDNSRule(r))
	}
	return out, nil
}

// Rule 返回一条 DNS 规则；不存在时返回 route.ErrDNSRuleNotFound。
func (s *DNS) Rule(ctx context.Context, id int64) (route.DNSRule, error) {
	r, err := s.rules().get(ctx, id)
	return toDNSRule(r), err
}

// CreateRule 把 r 写在最后（忽略其 ID）。
func (s *DNS) CreateRule(ctx context.Context, r route.DNSRule) (route.DNSRule, error) {
	id, err := s.rules().create(ctx, fromDNSRule(r))
	if err != nil {
		return route.DNSRule{}, err
	}
	r.ID = id
	return r, nil
}

func (s *DNS) UpdateRule(ctx context.Context, r route.DNSRule) error {
	return s.rules().update(ctx, fromDNSRule(r))
}

func (s *DNS) DeleteRule(ctx context.Context, id int64) error { return s.rules().delete(ctx, id) }

func (s *DNS) ReorderRules(ctx context.Context, ids []int64) error {
	return s.rules().reorder(ctx, ids)
}

// Settings 读 DNS 设置；没保存过是 route.DefaultDNSSettings。
func (s *DNS) Settings(ctx context.Context) (route.DNSSettings, error) {
	v := route.DefaultDNSSettings()
	if _, err := getJSON(ctx, s.q, route.SettingDNS, &v); err != nil {
		return route.DNSSettings{}, err
	}
	return v, nil
}

func (s *DNS) SetSettings(ctx context.Context, v route.DNSSettings) error {
	return setJSON(ctx, s.q, route.SettingDNS, v)
}
