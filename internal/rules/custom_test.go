package rules

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseCustom(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want []Entry
		err  string // 非空：错误里要有这段
	}{
		{"empty", "  \n# only a comment\n", nil, ""},
		{"types, policies and yaml list items", strings.Join([]string{
			"DOMAIN-SUFFIX,Knifelf.club,DIRECT",
			"- domain,a.com,proxy",
			"",
			"  - IP-CIDR,10.1.2.3/8,REJECT,no-resolve",
			"GEOIP,CN,DIRECT,no-resolve",
			"GEOSITE,Category-Ads-All,REJECT-DROP",
			"DST-PORT, 443 ,PROXY",
			"DST-PORT,6881-6889,REJECT",
			"PROCESS-NAME,Telegram Desktop,PROXY",
			"DOMAIN-KEYWORD,ads,REJECT,no-resolve", // no-resolve 对域名类没有意义，丢掉
		}, "\n"), []Entry{
			{Type: "DOMAIN-SUFFIX", Value: "knifelf.club", Target: Direct},
			{Type: "DOMAIN", Value: "a.com", Target: Proxy},
			{Type: "IP-CIDR", Value: "10.0.0.0/8", Target: Reject, NoResolve: true},
			{Type: "GEOIP", Value: "cn", Target: Direct, NoResolve: true},
			{Type: "GEOSITE", Value: "category-ads-all", Target: Reject},
			{Type: "DST-PORT", Value: "443", Target: Proxy},
			{Type: "DST-PORT", Value: "6881-6889", Target: Reject},
			{Type: "PROCESS-NAME", Value: "Telegram Desktop", Target: Proxy},
			{Type: "DOMAIN-KEYWORD", Value: "ads", Target: Reject},
		}, ""},
		{"not three fields", "a.com", nil, "line 1"},
		{"match is not allowed", "MATCH,DIRECT", nil, "line 1"},
		{"unknown type", "DOMAIN,a.com,DIRECT\nRULE-SET,x,DIRECT", nil, `line 2: unsupported rule type "RULE-SET"`},
		{"bad value", "IP-CIDR,not-an-ip,DIRECT", nil, "line 1"},
		{"bad port", "DST-PORT,2000-1000,DIRECT", nil, "line 1"},
		{"bad option", "IP-CIDR,10.0.0.0/8,DIRECT,src", nil, "line 1"},
		{"server outbound is not a policy", "DOMAIN,a.com,warp", nil, `policy "warp"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseCustom(tt.in)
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
		})
	}
}
