package route

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseCustomRules(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want []Rule
		err  string // 非空：错误里要有这段
	}{
		{"empty", "  \n# only a comment\n", nil, ""},
		{"types, policies and yaml list items", strings.Join([]string{
			"DOMAIN-SUFFIX,Google.com,up",
			"- DOMAIN,a.com,DIRECT",
			"",
			"  - IP-CIDR,10.1.2.3/8,REJECT,no-resolve",
			"GEOIP,CN,direct",
			"dst-port, 443 ,REJECT-DROP",
			"SRC-IP-CIDR,192.0.2.1,up",
		}, "\n"), []Rule{
			{ID: -1, Name: "custom rule (line 1)", Enabled: true, Action: ActionRoute, Outbound: "up", Match: Match{DomainSuffix: []string{"google.com"}}},
			{ID: -2, Name: "custom rule (line 2)", Enabled: true, Action: ActionRoute, Outbound: BuiltinDirect, Match: Match{Domain: []string{"a.com"}}},
			{ID: -4, Name: "custom rule (line 4)", Enabled: true, Action: ActionReject, Match: Match{IPCIDR: []string{"10.0.0.0/8"}}},
			{ID: -5, Name: "custom rule (line 5)", Enabled: true, Action: ActionRoute, Outbound: BuiltinDirect, Match: Match{GeoIP: []string{"cn"}}},
			{ID: -6, Name: "custom rule (line 6)", Enabled: true, Action: ActionReject, Match: Match{Port: []string{"443"}}},
			{ID: -7, Name: "custom rule (line 7)", Enabled: true, Action: ActionRoute, Outbound: "up", Match: Match{SourceIPCIDR: []string{"192.0.2.1/32"}}},
		}, ""},
		{"unsupported type", "a.com\nPROCESS-NAME,curl,DIRECT", nil, "line 1"},
		{"match is not a rule", "MATCH,up", nil, "line 1"},
		{"unknown type", "DOMAIN,a.com,DIRECT\nPROCESS-NAME,curl,DIRECT", nil, `line 2: unsupported rule type "PROCESS-NAME"`},
		{"bad value", "IP-CIDR,not-an-ip,DIRECT", nil, "line 1"},
		{"bad option", "IP-CIDR,10.0.0.0/8,DIRECT,src", nil, "line 1"},
		{"bad policy", "DOMAIN,a.com,有 空格", nil, "line 1"},
		{"unknown geosite", "GEOSITE,nosuchset,DIRECT", nil, "line 1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseCustomRules(tt.in)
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
