package route

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/rules"
)

// 每个条件 id 都必须是 Match 的 json 键：前端按 id 读写规则的字段。路由规则与 DNS 规则合起来要覆盖 Match 的全部字段。
func TestConditionsMatchFields(t *testing.T) {
	keys := map[string]bool{}
	typ := reflect.TypeFor[Match]()
	for i := range typ.NumField() {
		keys[strings.Split(typ.Field(i).Tag.Get("json"), ",")[0]] = true
	}
	all := map[string]bool{}
	for _, c := range append(slices.Clone(conditions), dnsConditions...) {
		if !keys[c.ID] && !all[c.ID] {
			t.Errorf("condition %q is not a json key of Match", c.ID)
		}
		all[c.ID] = true
		delete(keys, c.ID)
	}
	if len(keys) != 0 {
		t.Errorf("Match fields without a condition: %v", keys)
	}
}

func TestNormalizeRule(t *testing.T) {
	route := func(m Match) Rule { return Rule{Action: ActionRoute, Outbound: "up", Match: m} }
	tests := []struct {
		name string
		in   Rule
		want Rule   // 规范化之后
		err  string // 非空：错误里要有这段
	}{
		{"domains are lowercased and suffix dots dropped", route(Match{Domain: []string{" Example.COM "}, DomainSuffix: []string{".Google.com"}, DomainKeyword: []string{"Ads"}}),
			route(Match{Domain: []string{"example.com"}, DomainSuffix: []string{"google.com"}, DomainKeyword: []string{"ads"}}), ""},
		{"cidr in canonical form, single address becomes a /32", route(Match{IPCIDR: []string{"10.1.2.3/8", "2001:DB8::1"}, SourceIPCIDR: []string{"192.168.1.7"}}),
			route(Match{IPCIDR: []string{"10.0.0.0/8", "2001:db8::1/128"}, SourceIPCIDR: []string{"192.168.1.7/32"}}), ""},
		{"rule set names", route(Match{GeoSite: []string{"Google"}, GeoIP: []string{"cn"}}),
			route(Match{GeoSite: []string{"google"}, GeoIP: []string{"cn"}}), ""},
		{"ports and ranges", route(Match{Port: []string{"443", "1000-2000", "3000:4000", "53-53"}}),
			route(Match{Port: []string{"443", "1000-2000", "3000-4000", "53"}}), ""},
		{"protocols", route(Match{Protocol: []string{"TLS", " quic"}}), route(Match{Protocol: []string{"tls", "quic"}}), ""},
		{"inbound alone is a condition", route(Match{Inbound: []int64{3}}), route(Match{Inbound: []int64{3}}), ""},
		{"users alone are a condition", route(Match{Users: []int64{2, 1}}), route(Match{Users: []int64{2, 1}}), ""},
		{"users with other conditions", route(Match{Users: []int64{1}, DomainSuffix: []string{"OpenAI.com"}, Inbound: []int64{3}}),
			route(Match{Users: []int64{1}, DomainSuffix: []string{"openai.com"}, Inbound: []int64{3}}), ""},
		{"empty lists are dropped", route(Match{Domain: []string{}, Inbound: []int64{}, Users: []int64{}, Port: []string{"80"}}), route(Match{Port: []string{"80"}}), ""},
		{"only empty users", route(Match{Users: []int64{}}), Rule{}, "at least one condition"},
		{"bad user id", route(Match{Users: []int64{1, -2}}), Rule{}, "users -2"},
		{"too many users", route(Match{Users: slices.Repeat([]int64{1}, maxRuleValues+1)}), Rule{}, "at most"},
		{"reject clears the outbound", Rule{Action: ActionReject, Outbound: "up", Match: Match{GeoIP: []string{"private"}}},
			Rule{Action: ActionReject, Match: Match{GeoIP: []string{"private"}}}, ""},
		{"name is trimmed", Rule{Name: "  屏蔽广告 ", Action: ActionReject, Match: Match{GeoSite: []string{"reject"}}},
			Rule{Name: "屏蔽广告", Action: ActionReject, Match: Match{GeoSite: []string{"reject"}}}, ""},

		{"no condition", route(Match{}), Rule{}, "at least one condition"},
		{"only empty lists", route(Match{Domain: []string{}}), Rule{}, "at least one condition"},
		{"unknown action", Rule{Action: "hijack-dns", Match: Match{Port: []string{"53"}}}, Rule{}, "action must be"},
		{"missing action", Rule{Outbound: "up", Match: Match{Port: []string{"53"}}}, Rule{}, "action must be"},
		{"route without outbound", Rule{Action: ActionRoute, Match: Match{Port: []string{"53"}}}, Rule{}, "outbound tag"},
		{"bad outbound tag", Rule{Action: ActionRoute, Outbound: "Bad Tag", Match: Match{Port: []string{"53"}}}, Rule{}, "outbound tag"},
		{"comma in a domain", route(Match{Domain: []string{"a.com,b.com"}}), Rule{}, "domain"},
		{"bad cidr", route(Match{IPCIDR: []string{"10.0.0.0/33"}}), Rule{}, "ip_cidr"},
		{"bad source cidr", route(Match{SourceIPCIDR: []string{"nope"}}), Rule{}, "source_ip_cidr"},
		{"path in a rule set name", route(Match{GeoSite: []string{"../cn"}}), Rule{}, "geosite"},
		{"a geosite name upstream does not have", route(Match{GeoSite: []string{"openai"}}), Rule{}, "domain rule set"},
		{"a network set is not a geosite", route(Match{GeoSite: []string{"cncidr"}}), Rule{}, "domain rule set"},
		{"dot in a rule set name", route(Match{GeoIP: []string{"cn.srs"}}), Rule{}, "geoip"},
		{"port 0", route(Match{Port: []string{"0"}}), Rule{}, "port"},
		{"port too large", route(Match{Port: []string{"65536"}}), Rule{}, "port"},
		{"reversed range", route(Match{Port: []string{"2000-1000"}}), Rule{}, "low to high"},
		{"open range", route(Match{Port: []string{"1000-"}}), Rule{}, "port"},
		{"leading zero", route(Match{Port: []string{"0443"}}), Rule{}, "port"},
		{"unknown protocol", route(Match{Protocol: []string{"ftp"}}), Rule{}, "protocol"},
		{"bad inbound id", route(Match{Inbound: []int64{0}}), Rule{}, "inbound"},
		{"control character in the name", Rule{Name: "a\nb", Action: ActionReject, Match: Match{Port: []string{"1"}}}, Rule{}, "name"},
		{"name too long", Rule{Name: strings.Repeat("长", 65), Action: ActionReject, Match: Match{Port: []string{"1"}}}, Rule{}, "name"},
		{"too many values", route(Match{Port: slices.Repeat([]string{"1"}, maxRuleValues+1)}), Rule{}, "at most"},
		{"too many rule sets", route(Match{GeoIP: manySets(maxRuleSets + 1)}), Rule{}, "rule sets"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.in
			err := NormalizeRule(&got)
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Fatalf("err = %v, want it to contain %q", err, tt.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got  %+v\nwant %+v", got, tt.want)
			}
			// 幂等：规范化过的规则再规范化一次不变（编辑表单原样回传时）。
			again := got
			again.Match = cloneMatch(got.Match)
			if err := NormalizeRule(&again); err != nil || !reflect.DeepEqual(again, got) {
				t.Errorf("not idempotent: %+v, %v", again, err)
			}
		})
	}
}

func manySets(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = "set" + string(rune('a'+i))
	}
	return out
}

func cloneMatch(m Match) Match {
	var out Match
	b, _ := json.Marshal(m)
	_ = json.Unmarshal(b, &out)
	return out
}

func TestRuleSets(t *testing.T) {
	r := Rule{Match: Match{GeoSite: []string{"apple", "google", "apple"}, GeoIP: []string{"cn"}}}
	want := []rules.Set{{Kind: rules.Loyalsoldier, Name: "apple"}, {Kind: rules.Loyalsoldier, Name: "google"}, {Kind: rules.GeoIP, Name: "cn"}}
	if got := r.Sets(); !slices.Equal(got, want) {
		t.Errorf("Sets = %v, want %v", got, want)
	}
	if got := (Rule{Match: Match{Domain: []string{"a.com"}}}).Sets(); got != nil {
		t.Errorf("Sets of a rule without rule sets = %v", got)
	}
}

func TestRuleLabel(t *testing.T) {
	if got := (Rule{}).Label(0); got != "route rule 1" {
		t.Errorf("Label = %q", got)
	}
	if got := (Rule{Name: "ads"}).Label(2); got != `route rule 3 ("ads")` {
		t.Errorf("Label = %q", got)
	}
}
