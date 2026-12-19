package core

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/route"
	"github.com/KnifelfStudio/cantabox/internal/rules"
	"github.com/KnifelfStudio/cantabox/internal/store"
)

func TestDNSKindsCoverTypes(t *testing.T) {
	for _, typ := range route.DNSTypes() {
		if _, ok := dnsKinds[typ]; !ok {
			t.Errorf("DNS server type %q has no dnsKinds entry", typ)
		}
	}
	if len(dnsKinds) != len(route.DNSTypes()) {
		t.Errorf("dnsKinds has %d entries, route lists %d types", len(dnsKinds), len(route.DNSTypes()))
	}
}

func seedDNSServers(t *testing.T, db *store.DB, list []route.DNSServer) {
	t.Helper()
	for _, s := range list {
		if err := route.NormalizeDNSServer(&s); err != nil {
			t.Fatalf("%s: %v", s.Tag, err)
		}
		s.CreatedAt = time.Unix(1, 0)
		if _, err := store.NewDNS(db).CreateServer(context.Background(), s); err != nil {
			t.Fatal(err)
		}
	}
}

func seedDNSRules(t *testing.T, db *store.DB, list []route.DNSRule) {
	t.Helper()
	for _, r := range list {
		enabled := r.Enabled
		if err := route.NormalizeDNSRule(&r); err != nil {
			t.Fatalf("%+v: %v", r, err)
		}
		r.Enabled, r.CreatedAt = enabled, time.Unix(1, 0)
		if _, err := store.NewDNS(db).CreateRule(context.Background(), r); err != nil {
			t.Fatal(err)
		}
	}
}

func setDNS(t *testing.T, db *store.DB, v route.DNSSettings) {
	t.Helper()
	if err := route.NormalizeDNSSettings(&v); err != nil {
		t.Fatal(err)
	}
	if err := store.NewDNS(db).SetSettings(context.Background(), v); err != nil {
		t.Fatal(err)
	}
}

func dnsTo(server string, m route.Match) route.DNSRule {
	return route.DNSRule{Enabled: true, Action: route.ActionRoute, Server: server, Match: m}
}

// dnsServers 覆盖四种类型与 detour、domain_resolver、SNI、路径。
var dnsServers = []route.DNSServer{
	{Tag: "cf", Type: route.DNSHTTPS, Options: route.DNSOptions{Server: "1.1.1.1"}},
	{Tag: "google", Type: route.DNSTLS, Options: route.DNSOptions{Server: "8.8.8.8", ServerName: "dns.google"}},
	{Tag: "doh-name", Type: route.DNSHTTPS, Options: route.DNSOptions{Server: "dns.example.com", Port: 8443, Path: "/q", DomainResolver: "cf", Detour: "socks-auth"}},
	{Tag: "plain", Type: route.DNSUDP, Options: route.DNSOptions{Server: "9.9.9.9", Detour: "out-v4"}},
	{Tag: "tcp", Type: route.DNSTCP, Options: route.DNSOptions{Server: "2001:4860:4860::8888", Port: 5353}},
}

type builtDoc struct {
	DNS       map[string]any   `json:"dns"`
	Route     map[string]any   `json:"route"`
	Outbounds []map[string]any `json:"outbounds"`
}

func buildDoc(t *testing.T, b Builder, db *store.DB) builtDoc {
	t.Helper()
	out, err := b.Build(context.Background(), db, Features{})
	if err != nil {
		t.Fatal(err)
	}
	var doc builtDoc
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestBuilderDNS(t *testing.T) {
	local := map[string]any{"type": "local", "tag": "local"}
	sniff := map[string]any{"action": "sniff"}
	hijack := map[string]any{"protocol": list("dns"), "action": "hijack-dns"}
	resolve := map[string]any{"action": "resolve"}
	tests := []struct {
		name     string
		servers  []route.DNSServer
		rules    []route.DNSRule
		settings *route.DNSSettings
		have     []string // 已下载的规则集
		dns      map[string]any
		route    map[string]any
		resolver string // 直连出站的 domain_resolver
	}{
		{name: "every server type", servers: dnsServers,
			dns: map[string]any{"final": "local", "servers": list(local,
				map[string]any{"type": "https", "tag": "cf", "server": "1.1.1.1", "server_port": 443.0, "path": "/dns-query"},
				map[string]any{"type": "tls", "tag": "google", "server": "8.8.8.8", "server_port": 853.0, "tls": map[string]any{"enabled": true, "server_name": "dns.google"}},
				map[string]any{"type": "https", "tag": "doh-name", "server": "dns.example.com", "server_port": 8443.0, "path": "/q", "domain_resolver": "cf", "detour": "socks-auth"},
				map[string]any{"type": "udp", "tag": "plain", "server": "9.9.9.9", "server_port": 53.0, "detour": "out-v4"},
				map[string]any{"type": "tcp", "tag": "tcp", "server": "2001:4860:4860::8888", "server_port": 5353.0})},
			route: map[string]any{"final": "direct", "default_domain_resolver": "local"}},
		// 兜底不是 local：直连出站经 domain_resolver 用它解析目标，没有规则就不插 resolve（代理出站照旧拿到域名）。
		{name: "final and strategy", servers: dnsServers[:1], settings: &route.DNSSettings{Final: "cf", Strategy: "prefer_ipv4"},
			dns: map[string]any{"final": "cf", "strategy": "prefer_ipv4", "servers": list(local,
				map[string]any{"type": "https", "tag": "cf", "server": "1.1.1.1", "server_port": 443.0, "path": "/dns-query"})},
			route: map[string]any{"final": "direct", "default_domain_resolver": "local"}, resolver: "cf"},
		// DNS 规则：域名类与查询类型、规则集，拒绝；停用的不输出；resolve 放在最前面，规则才管得到客户端的连接。
		{name: "rules", servers: dnsServers[:2], have: []string{"loyalsoldier-google"},
			rules: []route.DNSRule{
				dnsTo("google", route.Match{Domain: []string{"a.com"}, DomainSuffix: []string{"b.com"}, DomainKeyword: []string{"ads"}, QueryType: []string{"A", "AAAA"}}),
				{Action: route.ActionReject, Match: route.Match{Domain: []string{"off.com"}}}, // 停用
				dnsTo("cf", route.Match{GeoSite: []string{"google"}}),
				{Enabled: true, Action: route.ActionReject, Match: route.Match{QueryType: []string{"HTTPS"}}},
			},
			dns: map[string]any{"final": "local", "servers": list(local,
				map[string]any{"type": "https", "tag": "cf", "server": "1.1.1.1", "server_port": 443.0, "path": "/dns-query"},
				map[string]any{"type": "tls", "tag": "google", "server": "8.8.8.8", "server_port": 853.0, "tls": map[string]any{"enabled": true, "server_name": "dns.google"}}),
				"rules": list(
					map[string]any{"domain": list("a.com"), "domain_suffix": list("b.com"), "domain_keyword": list("ads"), "query_type": list("A", "AAAA"), "action": "route", "server": "google"},
					map[string]any{"rule_set": list("loyalsoldier-google"), "action": "route", "server": "cf"},
					map[string]any{"query_type": list("HTTPS"), "action": "reject"})},
			route: map[string]any{"final": "direct", "default_domain_resolver": "local", "rules": list(resolve),
				"rule_set": list(map[string]any{"type": "local", "tag": "loyalsoldier-google", "format": "binary", "path": "<cache>/loyalsoldier-google.srs"})}},
		// 规则集没下载到的 DNS 规则整条略去；剩下没有规则时也就不插 resolve。
		{name: "rule set missing", servers: dnsServers[:1],
			rules: []route.DNSRule{dnsTo("cf", route.Match{GeoSite: []string{"gfw"}, Domain: []string{"a.com"}})},
			dns: map[string]any{"final": "local", "servers": list(local,
				map[string]any{"type": "https", "tag": "cf", "server": "1.1.1.1", "server_port": 443.0, "path": "/dns-query"})},
			route: map[string]any{"final": "direct", "default_domain_resolver": "local"}},
		// 接管与 FakeIP：sniff 在前、hijack-dns 紧随；fakeip 服务器排在最后。
		{name: "hijack and fakeip", rules: []route.DNSRule{dnsTo("fakeip", route.Match{DomainSuffix: []string{"example.org"}})},
			settings: &route.DNSSettings{HijackDNS: true, FakeIP: route.FakeIP{Enabled: true}},
			dns: map[string]any{"final": "local", "servers": list(local,
				map[string]any{"type": "fakeip", "tag": "fakeip", "inet4_range": "198.18.0.0/15", "inet6_range": "fc00::/18"}),
				"rules": list(map[string]any{"domain_suffix": list("example.org"), "action": "route", "server": "fakeip"})},
			route: map[string]any{"final": "direct", "default_domain_resolver": "local", "rules": list(sniff, hijack, resolve)}},
		{name: "hijack alone", settings: &route.DNSSettings{HijackDNS: true},
			dns:   map[string]any{"final": "local", "servers": list(local)},
			route: map[string]any{"final": "direct", "default_domain_resolver": "local", "rules": list(sniff, hijack)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := newBuilderDB(t)
			seedOutbounds(t, db, allOutbounds)
			seedDNSServers(t, db, tt.servers)
			if tt.settings != nil {
				setDNS(t, db, *tt.settings)
			}
			seedDNSRules(t, db, tt.rules)
			cache := ruleSetCache(t, tt.have...)
			doc := buildDoc(t, Builder{ruleSets: cache}, db)
			for _, c := range []struct {
				what      string
				got, want map[string]any
			}{{"dns", doc.DNS, tt.dns}, {"route", doc.Route, replacePaths(tt.route, cache.Dir).(map[string]any)}} {
				if !reflect.DeepEqual(c.got, c.want) {
					g, _ := json.MarshalIndent(c.got, "", "  ")
					w, _ := json.MarshalIndent(c.want, "", "  ")
					t.Errorf("%s =\n%s\nwant\n%s", c.what, g, w)
				}
			}
			for _, o := range doc.Outbounds {
				got, _ := o["domain_resolver"].(string)
				want := ""
				if o["type"] == "direct" {
					want = tt.resolver
				}
				if got != want {
					t.Errorf("outbound %v: domain_resolver = %q, want %q", o["tag"], got, want)
				}
			}
		})
	}
}

// DNS 规则与路由规则引用同一个规则集时，rule_set 里只有一份；路由规则的 resolve 让位给 DNS 规则的（只有一条，在最前面）。
func TestBuilderDNSWithRouteRules(t *testing.T) {
	db := newBuilderDB(t)
	seedOutbounds(t, db, allOutbounds)
	seedRules(t, db, []route.Rule{via("socks-auth", route.Match{GeoSite: []string{"google"}}), reject(route.Match{IPCIDR: []string{"10.0.0.0/8"}})})
	seedDNSRules(t, db, []route.DNSRule{{Enabled: true, Action: route.ActionReject, Match: route.Match{GeoSite: []string{"google", "reject"}}}})
	cache := ruleSetCache(t, "loyalsoldier-google", "loyalsoldier-reject")
	got := buildDoc(t, Builder{ruleSets: cache}, db).Route
	want := replacePaths(map[string]any{"final": "direct", "default_domain_resolver": "local", "rules": list(
		map[string]any{"action": "sniff"}, map[string]any{"action": "resolve"},
		map[string]any{"rule_set": list("loyalsoldier-google"), "action": "route", "outbound": "socks-auth"},
		map[string]any{"ip_cidr": list("10.0.0.0/8"), "action": "reject"}),
		"rule_set": list(
			map[string]any{"type": "local", "tag": "loyalsoldier-google", "format": "binary", "path": "<cache>/loyalsoldier-google.srs"},
			map[string]any{"type": "local", "tag": "loyalsoldier-reject", "format": "binary", "path": "<cache>/loyalsoldier-reject.srs"})}, cache.Dir)
	if !reflect.DeepEqual(got, want) {
		g, _ := json.MarshalIndent(got, "", "  ")
		t.Errorf("route =\n%s", g)
	}
}

// 没有 DNS 服务器、能输出的 DNS 规则，设置也是缺省（含存过一份缺省值）时没有 dns 一节，配置与 5.3 之前逐字节相同。
func TestBuilderWithoutDNSIsUnchanged(t *testing.T) {
	ctx := context.Background()
	fresh := newBuilderDB(t)
	seedOutbounds(t, fresh, allOutbounds)
	want, err := Builder{}.Build(ctx, fresh, Features{})
	if err != nil {
		t.Fatal(err)
	}
	for name, seed := range map[string]func(*store.DB){
		"default settings saved": func(db *store.DB) { setDNS(t, db, route.DefaultDNSSettings()) },
		"FakeIP ranges changed but it is off": func(db *store.DB) {
			setDNS(t, db, route.DNSSettings{FakeIP: route.FakeIP{Inet4Range: "100.64.0.0/10"}})
		},
		"disabled DNS rules": func(db *store.DB) {
			seedDNSRules(t, db, []route.DNSRule{{Action: route.ActionReject, Match: route.Match{Domain: []string{"a.com"}}}})
		},
		"DNS rules waiting for rule sets": func(db *store.DB) {
			seedDNSRules(t, db, []route.DNSRule{{Enabled: true, Action: route.ActionReject, Match: route.Match{GeoSite: []string{"apple"}}}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			db := newBuilderDB(t)
			seedOutbounds(t, db, allOutbounds)
			seed(db)
			got, err := Builder{ruleSets: ruleSetCache(t)}.Build(ctx, db, Features{})
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("config changed:\n%s\nwant\n%s", got, want)
			}
		})
	}
}

func TestBuilderDNSRuleSetMissingLogsOnce(t *testing.T) {
	db := newBuilderDB(t)
	seedDNSRules(t, db, []route.DNSRule{{Name: "ads", Enabled: true, Action: route.ActionReject, Match: route.Match{GeoSite: []string{"reject"}}}})
	var logs bytes.Buffer
	cache := ruleSetCache(t)
	b := NewBuilder(slog.New(slog.NewTextHandler(&logs, nil)), cache, nil)
	for range 3 {
		if got := buildDoc(t, b, db).DNS; got != nil {
			t.Fatalf("dns = %v, want none", got)
		}
	}
	if n := strings.Count(logs.String(), "left out"); n != 1 || !strings.Contains(logs.String(), `dns_rule="DNS rule 1 (\"ads\")"`) {
		t.Errorf("warned %d times:\n%s", n, logs.String())
	}
	if err := os.WriteFile(cache.Path(rules.Set{Kind: rules.Loyalsoldier, Name: "reject"}, rules.SRS), []byte("SRS"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := buildDoc(t, b, db).DNS; got == nil || !strings.Contains(logs.String(), "back in the sing-box config") {
		t.Errorf("dns = %v, logs:\n%s", got, logs.String())
	}
}

// 全部服务器类型、规则条件、FakeIP 与接管、兜底与策略一起交给真实的 sing-box check，且不许有弃用警告；
// 推荐默认值另跑一遍。check 不查 detour、domain_resolver、兜底与规则指向的服务器是否存在（实测 1.14.4），那些由 route 拦住。
func TestBuilderDNSPassesRealSingBoxCheck(t *testing.T) {
	bin := realSingBox(t)
	ctx := context.Background()
	cache := rules.Cache{Dir: t.TempDir()}
	src := filepath.Join(t.TempDir(), "src.json")
	if err := os.WriteFile(src, []byte(`{"version":3,"rules":[{"domain_suffix":["openai.com"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := exec.Command(bin, "rule-set", "compile", "--output", filepath.Join(cache.Dir, "loyalsoldier-google.srs"), src).CombinedOutput(); err != nil {
		t.Fatalf("compile: %v\n%s", err, b)
	}
	full := func(db *store.DB) {
		seedDNSServers(t, db, dnsServers)
		setDNS(t, db, route.DNSSettings{Final: "google", Strategy: "ipv4_only", HijackDNS: true, FakeIP: route.FakeIP{Enabled: true}})
		seedDNSRules(t, db, []route.DNSRule{
			dnsTo("fakeip", route.Match{DomainSuffix: []string{"example.org"}, QueryType: []string{"A", "AAAA"}}),
			dnsTo("doh-name", route.Match{GeoSite: []string{"google"}, Domain: []string{"a.com"}, DomainKeyword: []string{"claude"}}),
			{Enabled: true, Action: route.ActionReject, Match: route.Match{QueryType: route.QueryTypes}},
		})
		seedRules(t, db, []route.Rule{via("socks-auth", route.Match{GeoSite: []string{"google"}}), reject(route.Match{IPCIDR: []string{"10.0.0.0/8"}})})
	}
	preset := func(db *store.DB) {
		svc := newDNSService(t, db)
		if err := svc.ApplyPreset(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for name, seed := range map[string]func(*store.DB){"everything": full, "recommended defaults": preset} {
		t.Run(name, func(t *testing.T) {
			db := newBuilderDB(t)
			seedOutbounds(t, db, allOutbounds)
			seed(db)
			out, err := Builder{ruleSets: cache}.Build(ctx, db, Features{})
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Contains(out, []byte(`"dns"`)) {
				t.Fatalf("no dns section:\n%s", out)
			}
			path := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(path, out, 0o600); err != nil {
				t.Fatal(err)
			}
			b, err := exec.Command(bin, "check", "-c", path, "--disable-color").CombinedOutput()
			if err != nil {
				t.Fatalf("sing-box check rejected the config: %v\n%s\n%s", err, b, out)
			}
			if len(b) != 0 {
				t.Errorf("sing-box check printed warnings:\n%s", b)
			}
		})
	}
}

// newDNSService 是只写库、不碰核心的 DNSService（推荐默认值走的是真实的服务代码）。
func newDNSService(t *testing.T, db *store.DB) *route.DNSService {
	t.Helper()
	cfg := route.Config{Store: store.NewOutbounds(db), Tx: dbTx{db}}
	rs, err := route.NewRuleService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := route.NewDNSService(cfg, rs)
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

type dbTx struct{ db *store.DB }

func (d dbTx) InTx(ctx context.Context, fn func(route.Store, func(context.Context) error) error) error {
	return d.db.WithTx(ctx, func(q store.Querier) error {
		return fn(store.NewOutbounds(q), func(context.Context) error { return nil })
	})
}
