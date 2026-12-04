package subscription

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/knifelf/3s-ui/internal/rules"
)

func routeRuleList(t *testing.T, cfg map[string]any) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, r := range cfg["route"].(map[string]any)["rules"].([]any) {
		out = append(out, r.(map[string]any))
	}
	return out
}

// sing-box：分流表的每个规则集是一条路由规则（顺序同表），定义是面板编译的远程 srs；
// 域名类的规则抄进 DNS 规则（直连用本地、代理用远端），网段与进程名的不进；GEOIP 行不写；兜底是 proxy。
func TestSingBoxTable(t *testing.T) {
	body, err := singBox{}.Render(tableProfile(rules.SRS))
	if err != nil {
		t.Fatal(err)
	}
	cfg := parseConfig(t, body)
	route := cfg["route"].(map[string]any)
	if route["final"] != "proxy" {
		t.Errorf("final = %v, want proxy", route["final"])
	}

	// 前三条是固定的（嗅探、劫持 DNS、私有地址直连），之后照表。
	want := []map[string]any{
		{"rule_set": []any{"loyalsoldier-applications"}, "outbound": "direct"},
		{"domain": []any{"clash.razord.top"}, "outbound": "direct"},
		{"domain": []any{"yacd.haishan.me"}, "outbound": "direct"},
		{"rule_set": []any{"loyalsoldier-private"}, "outbound": "direct"},
		{"rule_set": []any{"loyalsoldier-reject"}, "action": "reject"},
		{"rule_set": []any{"loyalsoldier-icloud"}, "outbound": "direct"},
		{"rule_set": []any{"loyalsoldier-apple"}, "outbound": "direct"},
		{"rule_set": []any{"loyalsoldier-google"}, "outbound": "proxy"},
		{"rule_set": []any{"loyalsoldier-proxy"}, "outbound": "proxy"},
		{"rule_set": []any{"loyalsoldier-direct"}, "outbound": "direct"},
		{"rule_set": []any{"loyalsoldier-lancidr"}, "outbound": "direct"},
		{"rule_set": []any{"loyalsoldier-cncidr"}, "outbound": "direct"},
		{"rule_set": []any{"loyalsoldier-telegramcidr"}, "outbound": "proxy"},
	}
	if got := routeRuleList(t, cfg); !reflect.DeepEqual(got[3:], want) {
		t.Errorf("route rules after the fixed ones = %v\nwant %v", got[3:], want)
	}

	defs, _ := route["rule_set"].([]any)
	if len(defs) != 11 {
		t.Fatalf("%d rule set definitions, want 11", len(defs))
	}
	if d := defs[5].(map[string]any); !reflect.DeepEqual(d, map[string]any{
		"type": "remote", "tag": "loyalsoldier-google", "format": "binary", "url": "https://p.example.com/r/loyalsoldier-google.srs"}) {
		t.Errorf("google definition = %v", d)
	}
	if cfg["http_clients"] == nil {
		t.Error("rule sets need an explicit http client")
	}

	// DNS：private、icloud、apple、direct 与两个面板域名走本地；google、proxy 走远端；
	// reject、网段类与进程名不进 DNS。
	var got []string
	for _, r := range cfg["dns"].(map[string]any)["rules"].([]any) {
		m := r.(map[string]any)
		key := "rule_set"
		if m["domain"] != nil {
			key = "domain"
		}
		got = append(got, m[key].([]any)[0].(string)+"→"+m["server"].(string))
	}
	wantDNS := []string{
		"clash.razord.top→local", "yacd.haishan.me→local", "loyalsoldier-private→local", "loyalsoldier-icloud→local",
		"loyalsoldier-apple→local", "loyalsoldier-google→remote", "loyalsoldier-proxy→remote", "loyalsoldier-direct→local",
	}
	if !reflect.DeepEqual(got, wantDNS) {
		t.Errorf("dns rules = %v\nwant %v", got, wantDNS)
	}
}

// 没缓存的规则集连同它的规则一起省略；一个都没有时不给 rule_set 与 http_clients，订阅仍然能用。
func TestSingBoxTableMissingSets(t *testing.T) {
	p := tableProfile(rules.SRS)
	delete(p.RuleSets, rules.Set{Kind: rules.Loyalsoldier, Name: "google"})
	body, err := singBox{}.Render(p)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "loyalsoldier-google") {
		t.Error("google is not cached but still referenced")
	}

	p.RuleSets = nil
	body, err = singBox{}.Render(p)
	if err != nil {
		t.Fatal(err)
	}
	cfg := parseConfig(t, body)
	if cfg["route"].(map[string]any)["rule_set"] != nil || cfg["http_clients"] != nil {
		t.Errorf("no cached rule sets, yet rule_set/http_clients are present")
	}
	if n := len(routeRuleList(t, cfg)); n != 5 { // 嗅探、劫持 DNS、私有地址，加两个面板域名
		t.Errorf("%d route rules, want 5", n)
	}
}

// 没设面板对外地址：给不出下载地址，同样省略。
func TestSingBoxTableNoAddress(t *testing.T) {
	body, err := singBox{}.Render(unaddressedProfile(tableProfile(rules.SRS).Nodes))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "loyalsoldier") {
		t.Errorf("rule sets without an address were written:\n%s", body)
	}
}

// 规则集下载端点：只给已知的 Loyalsoldier 规则集的两种文件；令牌无效、认不出的名字（含旧的 geosite、geoip、路径穿越）与没缓存的都是 ErrNotFound。
func TestServiceRuleSet(t *testing.T) {
	dir := t.TempDir()
	cache := rules.Cache{Dir: dir}
	for name, body := range map[string]string{
		"loyalsoldier-apple.srs": "SRS-apple", "loyalsoldier-apple.yaml": "payload:\n", "loyalsoldier-apple.list": "DOMAIN,a.example\n", // 旧的 Loon 列表
		"geosite-cn.srs": "SRS-old", "geoip-cn.srs": "SRS-geoip",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	svc, err := NewService(Config{Store: newStore(), Settings: fakeSettings{host: "n.example.com"}, RuleSets: cache})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for file, ct := range map[string]string{
		"loyalsoldier-apple.srs":  "application/octet-stream",
		"loyalsoldier-apple.yaml": "text/yaml; charset=utf-8",
	} {
		f, err := svc.RuleSet(ctx, "tok-alice", file)
		if err != nil || f.ContentType != ct {
			t.Errorf("%s: %v, content type %q, want %q", file, err, f.ContentType, ct)
		}
		if err == nil {
			f.Close()
		}
	}
	for _, c := range []struct{ token, file string }{
		{"tok-nobody", "loyalsoldier-apple.srs"},
		{"tok-alice", "loyalsoldier-google.srs"}, // 已知但没缓存
		{"tok-alice", "geosite-cn.srs"},          // 旧文件还留在缓存目录里也不再提供
		{"tok-alice", "geoip-cn.srs"},
		{"tok-alice", "loyalsoldier-apple.mrs"},
		{"tok-alice", "loyalsoldier-apple.list"}, // Loon 列表不再提供
		{"tok-alice", "loyalsoldier-../apple.srs"},
		{"tok-alice", ""},
	} {
		if f, err := svc.RuleSet(ctx, c.token, c.file); !errors.Is(err, ErrNotFound) {
			t.Errorf("RuleSet(%q, %q) = %v, want ErrNotFound", c.token, c.file, err)
			if err == nil {
				f.Close()
			}
		}
	}
}

// 规则集下载地址的前缀：设置了面板对外地址就用它，没设置时用客户端拉订阅的源；两者都没有才给空地址（渲染器省略这条规则）。
func TestRuleSetLinksBase(t *testing.T) {
	dir := t.TempDir()
	set := rules.TableSets()[0]
	if err := os.WriteFile(filepath.Join(dir, set.File(rules.SRS)), []byte("SRS"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ name, publicURL, origin, want string }{
		{"public URL wins", "https://panel.example.com", "http://1.2.3.4:9527", "https://panel.example.com/sub/t/rules/"},
		{"no public URL: request origin", "", "http://1.2.3.4:9527", "http://1.2.3.4:9527/sub/t/rules/"},
		{"neither", "", "", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			svc, err := NewService(Config{Store: newStore(), Settings: fakeSettings{publicURL: tt.publicURL}, RuleSets: rules.Cache{Dir: dir}})
			if err != nil {
				t.Fatal(err)
			}
			links, err := svc.ruleSetLinks(context.Background(), formatSingBox, rules.SRS, tt.origin, "/sub/t/rules/")
			if err != nil {
				t.Fatal(err)
			}
			want := tt.want
			if want != "" {
				want += set.File(rules.SRS)
			}
			if got, ok := links[set]; !ok || got != want {
				t.Errorf("link = %q (present %v), want %q", got, ok, want)
			}
		})
	}
}
