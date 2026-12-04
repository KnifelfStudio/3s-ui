package rules

import (
	"slices"
	"strings"
	"testing"
)

func TestPayloadItems(t *testing.T) {
	tests := []struct {
		name      string
		body      string
		classical bool
		want      []string
		wantErr   bool
	}{
		{"quoted and plain", "payload:\n  - '+.a.com'\n  - b.com\n\n  - '1.2.3.0/24'\n", false, []string{"+.a.com", "b.com", "1.2.3.0/24"}, false},
		{"no header", "  - 'a.com'\n", false, nil, true},
		{"empty list", "payload:\n", false, nil, true},
		{"not a list item", "payload:\n a.com\n", false, nil, true},
		{"bad character", "payload:\n  - 'a.com; rm'\n", false, nil, true},
		{"process name with space, classical", "payload:\n  - PROCESS-NAME,Surge 2\n", true, []string{"PROCESS-NAME,Surge 2"}, false},
		{"process name with space, not classical", "payload:\n  - PROCESS-NAME,Surge 2\n", false, nil, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := PayloadItems([]byte(tc.body), tc.classical)
			if (err != nil) != tc.wantErr || !slices.Equal(got, tc.want) {
				t.Errorf("= %q, %v; want %q, err %v", got, err, tc.want, tc.wantErr)
			}
		})
	}
}

func TestSingBoxSource(t *testing.T) {
	tests := []struct {
		name     string
		behavior string
		items    []string
		want     string
	}{
		{"domain forms", "domain", []string{"+.x.com", ".y.com", "z.com"},
			`{"version":1,"rules":[{"domain":["z.com"],"domain_suffix":["x.com","y.com"]}]}`},
		{"upper case is folded", "domain", []string{"+.AUSpolice.com"},
			`{"version":1,"rules":[{"domain_suffix":["auspolice.com"]}]}`},
		{"wildcard becomes regex", "domain", []string{"a.*.b.com"},
			`{"version":1,"rules":[{"domain_regex":["^a\\.[^.]+\\.b\\.com$"]}]}`},
		{"dedup keeps order", "domain", []string{"+.x.com", "+.y.com", "+.x.com"},
			`{"version":1,"rules":[{"domain_suffix":["x.com","y.com"]}]}`},
		{"dedup is per field", "domain", []string{"x.com", "+.x.com"},
			`{"version":1,"rules":[{"domain":["x.com"],"domain_suffix":["x.com"]}]}`},
		{"cidr", "ipcidr", []string{"10.0.0.0/8", "fc00::/7"},
			`{"version":1,"rules":[{"ip_cidr":["10.0.0.0/8","fc00::/7"]}]}`},
		{"process names", "classical", []string{"PROCESS-NAME,frpc", "PROCESS-NAME,Surge 2"},
			`{"version":1,"rules":[{"process_name":["frpc","Surge 2"]}]}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := SingBoxSource(tc.behavior, tc.items)
			if err != nil || strings.TrimSpace(string(got)) != tc.want {
				t.Errorf("= %s, %v; want %s", got, err, tc.want)
			}
		})
	}
	if _, err := SingBoxSource("ipcidr", []string{"not-a-cidr"}); err == nil {
		t.Error("bad CIDR accepted")
	}
	if _, err := SingBoxSource("classical", []string{"DOMAIN,x.com"}); err == nil {
		t.Error("classical rule other than PROCESS-NAME accepted")
	}
}
