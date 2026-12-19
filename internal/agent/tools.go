package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/cert"
	"github.com/KnifelfStudio/cantabox/internal/diag"
	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/logbuf"
	"github.com/KnifelfStudio/cantabox/internal/route"
	"github.com/KnifelfStudio/cantabox/internal/sysinfo"
)

// Panel 是工具能看到的面板现状，全部只读，由 app 实现。这里交出来的是完整的领域对象：
// 哪些字段能给模型由本包决定（见下面各个 view 类型）。
type Panel interface {
	Diagnose(ctx context.Context, requestHost string) (diag.Report, error)
	Status(ctx context.Context) (ServerStatus, error)
	Inbounds(ctx context.Context) ([]inbound.Inbound, error)
	Routing(ctx context.Context) (Routing, error)
	// Logs 返回 source（core 或 panel）最近的至多 n 行、级别不低于 min 的日志。
	Logs(source string, n int, min logbuf.Level) []logbuf.Entry
	Private(ctx context.Context) (Private, error)
}

// CoreStatus 是 sing-box 的状态。
type CoreStatus struct {
	State, Version, LastError string
	Uptime                    time.Duration
	Restarts                  int
}

// ServerStatus 是核心、服务器资源与证书的现状。System 读不到时是 nil。
type ServerStatus struct {
	Core   CoreStatus
	System *sysinfo.Snapshot
	Certs  []cert.Cert
}

// Routing 是出站、路由规则与 DNS。
type Routing struct {
	Outbounds  []route.Outbound
	Rules      []route.Rule
	Final      string
	DNSServers []route.DNSServer
	DNSRules   []route.DNSRule
	DNS        route.DNSSettings
}

const (
	defaultLogLines = 100
	maxLogLines     = 200
	logLineRunes    = 500
	diagTimeout     = 45 * time.Second // 与体检端点一致
)

// 下面的 view 类型就是发给模型的允许清单：逐字段抄，领域类型里以后加的字段（含凭据）默认出不去。

type findingView struct {
	Check  string            `json:"check"`
	Status diag.Status       `json:"status"`
	Code   string            `json:"code"`
	Params map[string]string `json:"params,omitempty"`
	Link   string            `json:"link,omitempty"`
}

type subjectView struct {
	Kind     string        `json:"kind"`
	ID       int64         `json:"id,omitempty"`
	Name     string        `json:"name,omitempty"`
	Findings []findingView `json:"findings"`
}

type usageView struct {
	Used  uint64 `json:"used"`
	Total uint64 `json:"total"`
}

type coreView struct {
	State         string `json:"state"`
	Version       string `json:"version"`
	UptimeSeconds int    `json:"uptime_seconds"`
	Restarts      int    `json:"restarts"`
	LastError     string `json:"last_error,omitempty"`
}

type systemView struct {
	CPUPercent    float64          `json:"cpu_percent"`
	Memory        usageView        `json:"memory"`
	Disk          usageView        `json:"disk"`
	UptimeSeconds int              `json:"uptime_seconds"`
	Unavailable   []sysinfo.Metric `json:"unavailable,omitempty"` // 这些项读不出来，数字不能当真
}

type certView struct {
	ID        int64          `json:"id"`
	Domain    string         `json:"domain"`
	Names     []string       `json:"names,omitempty"`
	Source    cert.Source    `json:"source"`
	Challenge cert.Challenge `json:"challenge,omitempty"`
	Status    cert.Status    `json:"status"`
	NotAfter  string         `json:"not_after,omitempty"`
	LastError string         `json:"last_error,omitempty"`
}

type inboundView struct {
	ID          int64                 `json:"id"`
	Name        string                `json:"name"`
	Protocol    inbound.Protocol      `json:"protocol"`
	Port        int                   `json:"port"`
	Enabled     bool                  `json:"enabled"`
	NodeAddress string                `json:"node_address,omitempty"`
	Transport   inbound.TransportType `json:"transport,omitempty"`
	TLSMode     inbound.TLSMode       `json:"tls_mode"`
	SNI         string                `json:"sni,omitempty"`
	CertID      int64                 `json:"cert_id,omitempty"`
}

type matchView struct {
	Domain        []string `json:"domain,omitempty"`
	DomainSuffix  []string `json:"domain_suffix,omitempty"`
	DomainKeyword []string `json:"domain_keyword,omitempty"`
	GeoSite       []string `json:"geosite,omitempty"`
	IPCIDR        []string `json:"ip_cidr,omitempty"`
	GeoIP         []string `json:"geoip,omitempty"`
	Port          []string `json:"port,omitempty"`
	SourceIPCIDR  []string `json:"source_ip_cidr,omitempty"`
	Inbound       []int64  `json:"inbound,omitempty"`
	Protocol      []string `json:"protocol,omitempty"`
	Users         []int64  `json:"users,omitempty"`
	QueryType     []string `json:"query_type,omitempty"`
}

func viewMatch(m route.Match) matchView {
	return matchView{Domain: m.Domain, DomainSuffix: m.DomainSuffix, DomainKeyword: m.DomainKeyword, GeoSite: m.GeoSite,
		IPCIDR: m.IPCIDR, GeoIP: m.GeoIP, Port: m.Port, SourceIPCIDR: m.SourceIPCIDR, Inbound: m.Inbound, Protocol: m.Protocol,
		Users: m.Users, QueryType: m.QueryType}
}

type outboundView struct {
	Tag  string     `json:"tag"`
	Type route.Type `json:"type"`
}

type ruleView struct {
	Name     string       `json:"name,omitempty"`
	Enabled  bool         `json:"enabled"`
	Match    matchView    `json:"match"`
	Action   route.Action `json:"action"`
	Outbound string       `json:"outbound,omitempty"`
	Server   string       `json:"server,omitempty"` // DNS 规则的去向
}

type dnsServerView struct {
	Tag    string        `json:"tag"`
	Type   route.DNSType `json:"type"`
	Server string        `json:"server"`
	Port   int           `json:"port,omitempty"`
	Detour string        `json:"detour,omitempty"`
}

type dnsView struct {
	Servers       []dnsServerView `json:"servers"`
	Rules         []ruleView      `json:"rules"`
	Final         string          `json:"final"`
	Strategy      string          `json:"strategy,omitempty"`
	HijackDNS     bool            `json:"hijack_dns"`
	FakeIPEnabled bool            `json:"fakeip_enabled"`
}

type routingView struct {
	Outbounds []outboundView `json:"outbounds"`
	Rules     []ruleView     `json:"rules"`
	Final     string         `json:"final"`
	DNS       dnsView        `json:"dns"`
}

// toolset 是一次对话里的工具：打码器整段对话共用一个，同一个地址前后是同一个占位符。
type toolset struct {
	panel       Panel
	requestHost string
	r           *redactor
	remember    func(ctx context.Context, entry string) (string, error) // nil：记忆关着
}

func newToolset(panel Panel, requestHost string) *toolset {
	return &toolset{panel: panel, requestHost: requestHost}
}

// redact 打码一段文字。读不出打码要认得的东西时返回错误：宁可不给，也不原样发出去。
func (t *toolset) redact(ctx context.Context, s string) (string, error) {
	if s == "" {
		return "", nil
	}
	if t.r == nil {
		p, err := t.panel.Private(ctx)
		if err != nil {
			return "", fmt.Errorf("prepare redaction: %w", err)
		}
		t.r = newRedactor(p)
	}
	return t.r.redact(s), nil
}

// object 是工具参数的 JSON Schema。
func object(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func tool(name, description string, parameters map[string]any) map[string]any {
	return map[string]any{"type": "function", "function": map[string]any{"name": name, "description": description, "parameters": parameters}}
}

// defs 是告诉模型的工具清单。
func (t *toolset) defs() []any {
	defs := []any{
		tool("diagnose", "运行体检：检查面板与各启用入站的解析、证书、Cloudflare 套壳、端口监听与实际连通。可能要几十秒。",
			object(map[string]any{"subject": map[string]any{"type": "string", "description": `只看一个对象："panel" 或入站 id；不填看全部`}})),
		tool("status", "sing-box 核心的状态与版本、服务器资源、证书列表。", object(map[string]any{})),
		tool("inbounds", "全部入站：协议、端口、传输、TLS 模式、节点地址、启用状态。", object(map[string]any{})),
		tool("routing", "出站、路由规则、兜底出站与 DNS 设置。", object(map[string]any{})),
		tool("logs", "最近的日志行（已打码）。", object(map[string]any{
			"source": map[string]any{"type": "string", "enum": []string{"core", "panel"}, "description": "core 是 sing-box，panel 是面板"},
			"level":  map[string]any{"type": "string", "enum": []string{"debug", "info", "warn", "error"}, "description": "只要不低于它的行"},
			"lines":  map[string]any{"type": "integer", "description": "行数，缺省 100，至多 200"},
		}, "source")),
	}
	if t.remember != nil {
		defs = append(defs, tool("remember", "记下一条以后的对话用得上的事（会长期保存）。", object(map[string]any{
			"text": map[string]any{"type": "string", "description": "一件事，不超过 200 字"},
		}, "text")))
	}
	return defs
}

// run 执行一个工具，返回发给模型的文字。
func (t *toolset) run(ctx context.Context, name, args string) (string, error) {
	var a struct {
		Subject json.RawMessage `json:"subject"` // 有的模型给字符串，有的给数字
		Source  string          `json:"source"`
		Level   string          `json:"level"`
		Lines   int             `json:"lines"`
		Text    string          `json:"text"`
	}
	if strings.TrimSpace(args) != "" {
		if err := json.Unmarshal([]byte(args), &a); err != nil {
			return "", fmt.Errorf("arguments are not a valid JSON object: %w", err)
		}
	}
	switch name {
	case "diagnose":
		return t.diagnose(ctx, strings.Trim(string(a.Subject), `"`))
	case "status":
		return t.status(ctx)
	case "inbounds":
		return t.inbounds(ctx)
	case "routing":
		return t.routing(ctx)
	case "logs":
		return t.logs(ctx, a.Source, a.Level, a.Lines)
	case "remember":
		if t.remember != nil {
			return t.remember(ctx, a.Text) // 返回记下的原文，页面照它显示"已记住"和撤销
		}
	}
	return "", fmt.Errorf("unknown tool %q", name)
}

func encode(v any) (string, error) {
	b, err := json.Marshal(v)
	return string(b), err
}

func linkText(l *diag.Link) string {
	switch {
	case l == nil:
		return ""
	case l.Target != "edit-inbound":
		return "panel:" + l.Target
	case l.Tab == "":
		return fmt.Sprintf("panel:%s/%d", l.Target, l.ID)
	}
	return fmt.Sprintf("panel:%s/%d/%s", l.Target, l.ID, l.Tab)
}

// diagnose 总是跑完整次体检再挑。
// ponytail: 指定对象时多跑了别的对象；入站很多时再给 diag.Service 加按对象运行。
func (t *toolset) diagnose(ctx context.Context, subject string) (string, error) {
	if subject == "null" {
		subject = ""
	}
	ctx, cancel := context.WithTimeout(ctx, diagTimeout)
	defer cancel()
	rep, err := t.panel.Diagnose(ctx, t.requestHost)
	if err != nil {
		return "", err
	}
	out := []subjectView{}
	for _, s := range rep.Subjects {
		if subject != "" && subject != s.Kind && !(s.Kind == "inbound" && subject == strconv.FormatInt(s.ID, 10)) {
			continue
		}
		v := subjectView{Kind: s.Kind, ID: s.ID, Name: s.Name, Findings: []findingView{}}
		for _, f := range s.Findings {
			params := map[string]string{}
			for k, val := range f.Params {
				// 其余参数是管理员自己的域名、端口和天数；错误原文来自网络与核心，可能带着别的东西。
				if k == "error" {
					if val, err = t.redact(ctx, val); err != nil {
						return "", err
					}
				}
				params[k] = val
			}
			v.Findings = append(v.Findings, findingView{Check: f.Check, Status: f.Status, Code: f.Code, Params: params, Link: linkText(f.Link)})
		}
		out = append(out, v)
	}
	if subject != "" && len(out) == 0 {
		return "", errors.New("no such subject: use \"panel\" or the id of an enabled inbound")
	}
	return encode(map[string]any{"subjects": out})
}

func (t *toolset) status(ctx context.Context) (string, error) {
	st, err := t.panel.Status(ctx)
	if err != nil {
		return "", err
	}
	core := coreView{State: st.Core.State, Version: st.Core.Version, UptimeSeconds: int(st.Core.Uptime.Seconds()), Restarts: st.Core.Restarts}
	if core.LastError, err = t.redact(ctx, st.Core.LastError); err != nil {
		return "", err
	}
	var system *systemView
	if s := st.System; s != nil {
		system = &systemView{CPUPercent: s.CPUPercent, Memory: usageView(s.Memory), Disk: usageView(s.Disk),
			UptimeSeconds: int(s.Uptime.Seconds()), Unavailable: s.Unavailable}
	}
	certs := []certView{}
	for _, c := range st.Certs {
		v := certView{ID: c.ID, Domain: c.Domain, Names: c.Names, Source: c.Source, Challenge: c.Challenge, Status: c.Status}
		if !c.NotAfter.IsZero() {
			v.NotAfter = c.NotAfter.UTC().Format(time.RFC3339)
		}
		if v.LastError, err = t.redact(ctx, c.LastError); err != nil {
			return "", err
		}
		certs = append(certs, v)
	}
	return encode(map[string]any{"core": core, "system": system, "certs": certs})
}

func (t *toolset) inbounds(ctx context.Context) (string, error) {
	list, err := t.panel.Inbounds(ctx)
	if err != nil {
		return "", err
	}
	out := []inboundView{}
	for _, in := range list {
		out = append(out, inboundView{ID: in.ID, Name: in.Name, Protocol: in.Protocol, Port: in.Port, Enabled: in.Enabled,
			NodeAddress: in.NodeAddress, Transport: in.Transport.Type, TLSMode: in.TLS.Mode, SNI: in.TLS.ServerName, CertID: in.TLS.CertID})
	}
	return encode(out)
}

func (t *toolset) routing(ctx context.Context) (string, error) {
	r, err := t.panel.Routing(ctx)
	if err != nil {
		return "", err
	}
	v := routingView{Outbounds: []outboundView{}, Rules: []ruleView{}, Final: r.Final, DNS: dnsView{
		Servers: []dnsServerView{}, Rules: []ruleView{}, Final: r.DNS.Final, Strategy: r.DNS.Strategy,
		HijackDNS: r.DNS.HijackDNS, FakeIPEnabled: r.DNS.FakeIP.Enabled,
	}}
	for _, o := range r.Outbounds {
		v.Outbounds = append(v.Outbounds, outboundView{Tag: o.Tag, Type: o.Type})
	}
	for _, x := range r.Rules {
		v.Rules = append(v.Rules, ruleView{Name: x.Name, Enabled: x.Enabled, Match: viewMatch(x.Match), Action: x.Action, Outbound: x.Outbound})
	}
	for _, s := range r.DNSServers {
		v.DNS.Servers = append(v.DNS.Servers, dnsServerView{Tag: s.Tag, Type: s.Type, Server: s.Options.Server, Port: s.Options.Port, Detour: s.Options.Detour})
	}
	for _, x := range r.DNSRules {
		v.DNS.Rules = append(v.DNS.Rules, ruleView{Name: x.Name, Enabled: x.Enabled, Match: viewMatch(x.Match), Action: x.Action, Server: x.Server})
	}
	return encode(v)
}

func (t *toolset) logs(ctx context.Context, source, level string, n int) (string, error) {
	if source != "core" && source != "panel" {
		return "", errors.New("source must be core or panel")
	}
	lowest := logbuf.LevelTrace
	if level != "" {
		var err error
		if lowest, err = logbuf.ParseLevel(level); err != nil {
			return "", err
		}
	}
	if n <= 0 {
		n = defaultLogLines
	}
	var b strings.Builder
	for _, e := range t.panel.Logs(source, min(n, maxLogLines), lowest) {
		text, err := t.redact(ctx, e.Text)
		if err != nil {
			return "", err
		}
		// 先打码再截断：反过来的话，被切掉一半的凭据可能认不出来。
		if r := []rune(text); len(r) > logLineRunes {
			text = string(r[:logLineRunes])
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "%s %s %s", e.Time.Format(time.TimeOnly), e.Level, text)
	}
	if b.Len() == 0 {
		return "(no log lines)", nil
	}
	return b.String(), nil
}
