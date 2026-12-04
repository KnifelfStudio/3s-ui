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

	"github.com/knifelf/3s-ui/internal/route"
	"github.com/knifelf/3s-ui/internal/rules"
	"github.com/knifelf/3s-ui/internal/store"
)

// 每个匹配条件都要有 sing-box 的写法，反之亦然：加条件要两边一起加。
// 路由规则与 DNS 规则的条件合起来，每个都要有 ruleMatchers 的写法，且没有多余的。
func TestRuleMatchersCoverConditions(t *testing.T) {
	ids := map[string]bool{}
	for _, id := range append(route.ConditionIDs(), route.DNSConditionIDs()...) {
		ids[id] = true
		if _, ok := ruleMatchers[id]; !ok {
			t.Errorf("condition %q has no ruleMatchers entry", id)
		}
	}
	if len(ruleMatchers) != len(ids) {
		t.Errorf("ruleMatchers has %d entries, route lists %d conditions", len(ruleMatchers), len(ids))
	}
}

// seedRules 规范化后按顺序写进库，就像经 route.RuleService 创建的那样；enabled 为 false 的写成停用。
func seedRules(t *testing.T, db *store.DB, list []route.Rule) {
	t.Helper()
	for _, r := range list {
		enabled := r.Enabled
		if err := route.NormalizeRule(&r); err != nil {
			t.Fatalf("%+v: %v", r, err)
		}
		r.Enabled, r.CreatedAt = enabled, time.Unix(1, 0)
		if _, err := store.NewRouteRules(db).Create(context.Background(), r); err != nil {
			t.Fatal(err)
		}
	}
}

// ruleSetCache 建一个缓存目录，names 是要"已下载"的规则集（loyalsoldier-apple 这样的标签），内容只要存在即可（Builder 只看文件在不在）。
func ruleSetCache(t *testing.T, tags ...string) rules.Cache {
	t.Helper()
	dir := t.TempDir()
	for _, tag := range tags {
		if err := os.WriteFile(filepath.Join(dir, tag+".srs"), []byte("SRS"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return rules.Cache{Dir: dir}
}

func on(r route.Rule) route.Rule { r.Enabled = true; return r }

func via(out string, m route.Match) route.Rule {
	return on(route.Rule{Action: route.ActionRoute, Outbound: out, Match: m})
}

func reject(m route.Match) route.Rule { return on(route.Rule{Action: route.ActionReject, Match: m}) }

func buildRoute(t *testing.T, b Builder, db *store.DB) (map[string]any, []byte) {
	t.Helper()
	out, err := b.Build(context.Background(), db, Features{})
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Route map[string]any `json:"route"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Route, out
}

// 数字经 JSON 解码是 float64，列表是 []any。
func list(v ...any) []any { return v }

func TestBuilderRoutes(t *testing.T) {
	sniff := map[string]any{"action": "sniff"}
	resolve := map[string]any{"action": "resolve"}
	tests := []struct {
		name  string
		rules []route.Rule
		final string   // 空即没设置
		have  []string // 已下载的规则集
		want  map[string]any
	}{
		{"final alone", nil, "up", nil, map[string]any{"final": "up"}},
		{"domain conditions need sniffing", []route.Rule{via("up", route.Match{DomainSuffix: []string{"openai.com"}, Domain: []string{"a.com"}, DomainKeyword: []string{"ads"}})}, "", nil,
			map[string]any{"final": "direct", "rules": list(sniff,
				map[string]any{"domain": list("a.com"), "domain_suffix": list("openai.com"), "domain_keyword": list("ads"), "action": "route", "outbound": "up"})}},
		{"protocol needs sniffing", []route.Rule{reject(route.Match{Protocol: []string{"bittorrent"}})}, "", nil,
			map[string]any{"final": "direct", "rules": list(sniff, map[string]any{"protocol": list("bittorrent"), "action": "reject"})}},
		{"destination ip needs resolving, not sniffing", []route.Rule{reject(route.Match{IPCIDR: []string{"10.0.0.0/8"}})}, "", nil,
			map[string]any{"final": "direct", "rules": list(resolve, map[string]any{"ip_cidr": list("10.0.0.0/8"), "action": "reject"})}},
		{"port, inbound and source need neither", []route.Rule{via("direct", route.Match{Port: []string{"443", "1000-2000"}, Inbound: []int64{3, 1}, SourceIPCIDR: []string{"192.0.2.0/24"}})}, "", nil,
			map[string]any{"final": "direct", "rules": list(
				map[string]any{"port": list(443.0), "port_range": list("1000:2000"), "inbound": list("in-3", "in-1"), "source_ip_cidr": list("192.0.2.0/24"), "action": "route", "outbound": "direct"})}},
		// 用户条件是 auth_user，值是入站认证出的用户名（用户的名称）；它不需要嗅探，也不需要解析（5.5）。
		{"users become auth_user", []route.Rule{via("up", route.Match{Users: []int64{2, 1}})}, "", nil,
			map[string]any{"final": "direct", "rules": list(map[string]any{"auth_user": list("bob", "alice"), "action": "route", "outbound": "up"})}},
		{"users together with other conditions", []route.Rule{
			via("up", route.Match{Users: []int64{1}, DomainSuffix: []string{"openai.com"}, Port: []string{"443"}, Inbound: []int64{3}}),
			reject(route.Match{Users: []int64{7}, IPCIDR: []string{"10.0.0.0/8"}}),
		}, "", nil,
			map[string]any{"final": "direct", "rules": list(sniff,
				map[string]any{"domain_suffix": list("openai.com"), "port": list(443.0), "auth_user": list("alice"), "inbound": list("in-3"), "action": "route", "outbound": "up"},
				resolve,
				map[string]any{"ip_cidr": list("10.0.0.0/8"), "auth_user": list("张 三"), "action": "reject"})}},
		{"only ranges", []route.Rule{reject(route.Match{Port: []string{"6881-6889"}})}, "", nil,
			map[string]any{"final": "direct", "rules": list(map[string]any{"port_range": list("6881:6889"), "action": "reject"})}},
		// 顺序严格按面板；resolve 在第一条 IP 规则前面，之前的域名规则不用等解析；停用的规则不输出。
		{"order with sniff and resolve inserted", []route.Rule{
			via("up", route.Match{DomainSuffix: []string{"a.com"}}),
			reject(route.Match{Port: []string{"25"}}),
			{Action: route.ActionReject, Match: route.Match{IPCIDR: []string{"1.1.1.1/32"}}}, // 停用
			via("direct", route.Match{IPCIDR: []string{"10.0.0.0/8"}}),
			reject(route.Match{IPCIDR: []string{"172.16.0.0/12"}}),
			via("up", route.Match{Domain: []string{"b.com"}}),
		}, "up", nil,
			map[string]any{"final": "up", "rules": list(sniff,
				map[string]any{"domain_suffix": list("a.com"), "action": "route", "outbound": "up"},
				map[string]any{"port": list(25.0), "action": "reject"},
				resolve,
				map[string]any{"ip_cidr": list("10.0.0.0/8"), "action": "route", "outbound": "direct"},
				map[string]any{"ip_cidr": list("172.16.0.0/12"), "action": "reject"},
				map[string]any{"domain": list("b.com"), "action": "route", "outbound": "up"})}},
		// geosite 与 geoip 都是 local 规则集，指向缓存里的 srs；配置里的 rule_set 按第一次出现的顺序、不重复。
		{"rule sets", []route.Rule{
			via("up", route.Match{GeoSite: []string{"google"}, DomainSuffix: []string{"x.ai"}}),
			reject(route.Match{GeoIP: []string{"private"}, GeoSite: []string{"reject", "google"}}),
		}, "", []string{"loyalsoldier-google", "loyalsoldier-reject", "geoip-private"},
			map[string]any{"final": "direct", "rules": list(sniff,
				map[string]any{"domain_suffix": list("x.ai"), "rule_set": list("loyalsoldier-google"), "action": "route", "outbound": "up"},
				resolve,
				map[string]any{"rule_set": list("loyalsoldier-reject", "loyalsoldier-google", "geoip-private"), "action": "reject"}),
				"rule_set": list(
					map[string]any{"type": "local", "tag": "loyalsoldier-google", "format": "binary", "path": "<cache>/loyalsoldier-google.srs"},
					map[string]any{"type": "local", "tag": "loyalsoldier-reject", "format": "binary", "path": "<cache>/loyalsoldier-reject.srs"},
					map[string]any{"type": "local", "tag": "geoip-private", "format": "binary", "path": "<cache>/geoip-private.srs"})}},
		// 规则集还没下载到：整条规则不输出（连同它的其他条件），其余规则照常；也不为它插入 resolve。
		{"rule set not downloaded yet", []route.Rule{
			reject(route.Match{GeoIP: []string{"cn"}, Port: []string{"80"}}),
			via("up", route.Match{GeoSite: []string{"google"}}),
		}, "", []string{"loyalsoldier-google"},
			map[string]any{"final": "direct", "rules": list(sniff, map[string]any{"rule_set": list("loyalsoldier-google"), "action": "route", "outbound": "up"}),
				"rule_set": list(map[string]any{"type": "local", "tag": "loyalsoldier-google", "format": "binary", "path": "<cache>/loyalsoldier-google.srs"})}},
		{"every rule left out, final changed", []route.Rule{reject(route.Match{GeoIP: []string{"cn"}})}, "up", nil, map[string]any{"final": "up"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := newBuilderDB(t)
			seedOutbounds(t, db, []route.Outbound{{Tag: "up", Type: route.SOCKS, Options: route.Options{Server: "a.com", Port: 1}}})
			if _, err := db.ExecContext(context.Background(), `INSERT INTO users (id, name, sub_token, created_at)
				VALUES (1, 'alice', 't1', 0), (2, 'bob', 't2', 0), (7, '张 三', 't7', 0)`); err != nil {
				t.Fatal(err)
			}
			seedRules(t, db, tt.rules)
			if tt.final != "" {
				if err := store.NewRouteRules(db).SetFinal(context.Background(), tt.final); err != nil {
					t.Fatal(err)
				}
			}
			cache := ruleSetCache(t, tt.have...)
			got, out := buildRoute(t, Builder{ruleSets: cache}, db)
			want := replacePaths(tt.want, cache.Dir)
			if !reflect.DeepEqual(got, want) {
				g, _ := json.MarshalIndent(got, "", "  ")
				w, _ := json.MarshalIndent(want, "", "  ")
				t.Errorf("route =\n%s\nwant\n%s", g, w)
			}
			again, _ := Builder{ruleSets: cache}.Build(context.Background(), db, Features{})
			if !bytes.Equal(again, out) {
				t.Error("Build is not deterministic")
			}
		})
	}
}

func replacePaths(v any, dir string) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, e := range x {
			out[k] = replacePaths(e, dir)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = replacePaths(e, dir)
		}
		return out
	case string:
		return strings.Replace(x, "<cache>", dir, 1)
	}
	return v
}

// 自定义规则排在面板规则之前（优先级最高），与面板规则同一套 sniff/resolve 与规则集处理。
func TestBuilderCustomRulesComeFirst(t *testing.T) {
	db := newBuilderDB(t)
	seedOutbounds(t, db, allOutbounds)
	seedRules(t, db, []route.Rule{via("direct", route.Match{DomainSuffix: []string{"a.com"}})})
	if err := store.NewRouteRules(db).SetCustomRules(context.Background(), "DOMAIN-SUFFIX,a.com,REJECT\nGEOSITE,apple,DIRECT"); err != nil {
		t.Fatal(err)
	}
	got, _ := buildRoute(t, Builder{ruleSets: ruleSetCache(t)}, db) // apple 没下载：那一行跳过
	want := list(map[string]any{"action": "sniff"},
		map[string]any{"domain_suffix": list("a.com"), "action": "reject"},
		map[string]any{"domain_suffix": list("a.com"), "action": "route", "outbound": "direct"})
	if !reflect.DeepEqual(got["rules"], want) {
		t.Errorf("rules = %v\nwant %v", got["rules"], want)
	}
}

// 没有（启用的、能输出的）规则且兜底是 direct 时没有 route 一节，配置与 5.2 之前逐字节相同。
func TestBuilderWithoutRoutesIsUnchanged(t *testing.T) {
	ctx := context.Background()
	fresh := newBuilderDB(t)
	seedOutbounds(t, fresh, allOutbounds)
	want, err := Builder{}.Build(ctx, fresh, Features{})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(want, []byte(`"route"`)) {
		t.Fatalf("a config without rules has a route section:\n%s", want)
	}
	for name, seed := range map[string]func(*store.DB){
		"disabled rules": func(db *store.DB) {
			seedRules(t, db, []route.Rule{{Action: route.ActionReject, Match: route.Match{Port: []string{"25"}}}})
		},
		"rules waiting for rule sets": func(db *store.DB) { seedRules(t, db, []route.Rule{reject(route.Match{GeoSite: []string{"apple"}})}) },
		"final set back to direct": func(db *store.DB) {
			if err := store.NewRouteRules(db).SetFinal(ctx, route.BuiltinDirect); err != nil {
				t.Fatal(err)
			}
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

// 规则集没下载到的规则只警告一次；下载到之后（rules.Updater 通知 app 重新 Apply 的情形）回到配置里并记一条。
func TestBuilderRuleSetMissingLogsOnce(t *testing.T) {
	db := newBuilderDB(t)
	seedRules(t, db, []route.Rule{on(route.Rule{Name: "cn", Action: route.ActionReject, Match: route.Match{GeoIP: []string{"cn"}}})})
	var logs bytes.Buffer
	cache := ruleSetCache(t)
	b := NewBuilder(slog.New(slog.NewTextHandler(&logs, nil)), cache, nil)
	for range 3 {
		if got, _ := buildRoute(t, b, db); got != nil {
			t.Fatalf("route = %v, want none", got)
		}
	}
	if n := strings.Count(logs.String(), "left out"); n != 1 || !strings.Contains(logs.String(), "geoip-cn has not been downloaded") || !strings.Contains(logs.String(), `route_rule="route rule 1 (\"cn\")"`) {
		t.Errorf("warned %d times:\n%s", n, logs.String())
	}
	if err := os.WriteFile(cache.Path(rules.Set{Kind: rules.GeoIP, Name: "cn"}, rules.SRS), []byte("SRS"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, _ := buildRoute(t, b, db); got == nil || !strings.Contains(logs.String(), "back in the sing-box config") {
		t.Errorf("route = %v, logs:\n%s", got, logs.String())
	}
}

// 各种条件组合与规则集一起交给真实的 sing-box check。注意 check 不查规则引用的出站与入站是否存在（实测 1.14.4），
// 那些由 route 在写入前拦住；这里看的是字段名、取值与 local 规则集的写法 sing-box 认不认，以及没有弃用警告。
func TestBuilderRoutesPassRealSingBoxCheck(t *testing.T) {
	bin := realSingBox(t)
	ctx := context.Background()
	cache := rules.Cache{Dir: t.TempDir()}
	src := filepath.Join(t.TempDir(), "src.json")
	for tag, body := range map[string]string{
		"loyalsoldier-google": `{"version":3,"rules":[{"domain_suffix":["openai.com"]}]}`,
		"loyalsoldier-reject": `{"version":3,"rules":[{"domain_keyword":["ads"]}]}`,
		"geoip-private":       `{"version":3,"rules":[{"ip_cidr":["10.0.0.0/8","fc00::/7"]}]}`,
		"geoip-telegram":      `{"version":3,"rules":[{"ip_cidr":["91.108.4.0/22"]}]}`,
	} {
		if err := os.WriteFile(src, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if b, err := exec.Command(bin, "rule-set", "compile", "--output", filepath.Join(cache.Dir, tag+".srs"), src).CombinedOutput(); err != nil {
			t.Fatalf("compile %s: %v\n%s", tag, err, b)
		}
	}
	db := newBuilderDB(t)
	seedOutbounds(t, db, allOutbounds)
	seedRules(t, db, []route.Rule{
		reject(route.Match{GeoIP: []string{"private"}, IPCIDR: []string{"127.0.0.0/8", "::1/128"}}),
		reject(route.Match{Protocol: route.Protocols}),
		via("socks-auth", route.Match{GeoSite: []string{"google", "reject"}, DomainSuffix: []string{"x.ai"}, Domain: []string{"a.com"}, DomainKeyword: []string{"claude"}}),
		via("auto", route.Match{GeoIP: []string{"telegram"}, Port: []string{"443", "8000-9000"}, SourceIPCIDR: []string{"192.0.2.0/24", "2001:db8::/32"}, Inbound: []int64{1}}),
		via("direct", route.Match{Port: []string{"22"}}),
		// 用户 42 不存在（相当于停用或被暂停、不在入站里的用户）：auth_user 只是按名字查表，check 与启动都不核对它（5.5）。
		via("socks-auth", route.Match{Users: []int64{1, 42}, DomainSuffix: []string{"y.ai"}, Inbound: []int64{1}}),
		reject(route.Match{GeoSite: []string{"tld-not-cn"}}),
	})
	if err := store.NewRouteRules(db).SetFinal(ctx, "pick"); err != nil {
		t.Fatal(err)
	}
	out, err := Builder{ruleSets: cache}.Build(ctx, db, Features{})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, out, 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := exec.Command(bin, "check", "-c", path, "--disable-color").CombinedOutput()
	if err != nil {
		t.Fatalf("sing-box check rejected the config: %v\n%s\n%s", err, b, out)
	}
	if len(b) != 0 { // 弃用警告（如缺少 default_domain_resolver）也算失败：将来的版本会把它们变成错误
		t.Errorf("sing-box check printed warnings:\n%s", b)
	}
}
