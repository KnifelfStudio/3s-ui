package route

import (
	"reflect"
	"strings"
	"testing"
)

func TestNormalizeDNSServer(t *testing.T) {
	srv := func(typ DNSType, o DNSOptions) DNSServer { return DNSServer{Tag: "up", Type: typ, Options: o} }
	tests := []struct {
		name string
		in   DNSServer
		want DNSOptions // 规范化之后的参数
		err  string     // 非空：错误里要有这段
	}{
		{"https defaults", srv(DNSHTTPS, DNSOptions{Server: " 1.1.1.1 "}), DNSOptions{Server: "1.1.1.1", Port: 443, Path: "/dns-query"}, ""},
		{"tls defaults", srv(DNSTLS, DNSOptions{Server: "8.8.8.8"}), DNSOptions{Server: "8.8.8.8", Port: 853}, ""},
		{"udp drops fields it does not have", srv(DNSUDP, DNSOptions{Server: "9.9.9.9", Path: "/x", ServerName: "a.com"}), DNSOptions{Server: "9.9.9.9", Port: 53}, ""},
		{"tcp custom port", srv(DNSTCP, DNSOptions{Server: "2001:DB8::1", Port: 5353}), DNSOptions{Server: "2001:db8::1", Port: 5353}, ""},
		{"hostname needs a resolver", srv(DNSHTTPS, DNSOptions{Server: "Dns.Example.com", DomainResolver: "local", Path: "/q", ServerName: "x.example.com"}),
			DNSOptions{Server: "dns.example.com", Port: 443, Path: "/q", ServerName: "x.example.com", DomainResolver: "local"}, ""},
		{"an IP server drops the resolver", srv(DNSTLS, DNSOptions{Server: "1.1.1.1", DomainResolver: "local", Detour: "up2"}), DNSOptions{Server: "1.1.1.1", Port: 853, Detour: "up2"}, ""},

		{"unknown type", srv("quic", DNSOptions{Server: "1.1.1.1"}), DNSOptions{}, "type"},
		{"local is built in", DNSServer{Tag: "local", Type: DNSUDP, Options: DNSOptions{Server: "1.1.1.1"}}, DNSOptions{}, "tag"},
		{"fakeip is built in", DNSServer{Tag: "fakeip", Type: DNSUDP, Options: DNSOptions{Server: "1.1.1.1"}}, DNSOptions{}, "tag"},
		{"bad tag", DNSServer{Tag: "Bad Tag", Type: DNSUDP, Options: DNSOptions{Server: "1.1.1.1"}}, DNSOptions{}, "tag"},
		{"missing server", srv(DNSUDP, DNSOptions{}), DNSOptions{}, "server"},
		{"url as server", srv(DNSHTTPS, DNSOptions{Server: "https://1.1.1.1/dns-query"}), DNSOptions{}, "server"},
		{"hostname without resolver", srv(DNSTLS, DNSOptions{Server: "dns.google"}), DNSOptions{}, "domain resolver"},
		{"resolver cannot be fakeip", srv(DNSTLS, DNSOptions{Server: "dns.google", DomainResolver: "fakeip"}), DNSOptions{}, "domain resolver"},
		{"detour to the built-in direct", srv(DNSUDP, DNSOptions{Server: "1.1.1.1", Detour: "direct"}), DNSOptions{}, "detour"},
		{"bad path", srv(DNSHTTPS, DNSOptions{Server: "1.1.1.1", Path: "dns query"}), DNSOptions{}, "path"},
		{"sni must be a hostname", srv(DNSTLS, DNSOptions{Server: "1.1.1.1", ServerName: "1.1.1.1"}), DNSOptions{}, "server name"},
		{"port out of range", srv(DNSUDP, DNSOptions{Server: "1.1.1.1", Port: 70000}), DNSOptions{}, "port"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.in
			err := NormalizeDNSServer(&got)
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Fatalf("err = %v, want it to mention %q", err, tt.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got.Options, tt.want) {
				t.Errorf("options = %+v, want %+v", got.Options, tt.want)
			}
			again := got
			if err := NormalizeDNSServer(&again); err != nil || !reflect.DeepEqual(again, got) {
				t.Errorf("not idempotent: %+v, %v", again, err)
			}
		})
	}
}

func TestNormalizeDNSRule(t *testing.T) {
	to := func(m Match) DNSRule { return DNSRule{Action: ActionRoute, Server: "cf", Match: m} }
	tests := []struct {
		name string
		in   DNSRule
		want DNSRule
		err  string
	}{
		{"query types are uppercased", to(Match{DomainSuffix: []string{".Netflix.com"}, QueryType: []string{"aaaa", " A "}}),
			to(Match{DomainSuffix: []string{"netflix.com"}, QueryType: []string{"AAAA", "A"}}), ""},
		{"query type alone is a condition", DNSRule{Action: ActionReject, Server: "cf", Match: Match{QueryType: []string{"HTTPS"}}},
			DNSRule{Action: ActionReject, Match: Match{QueryType: []string{"HTTPS"}}}, ""},
		{"geosite", to(Match{GeoSite: []string{"Google"}}), to(Match{GeoSite: []string{"google"}}), ""},
		// 路由规则才有的条件在 DNS 规则里被清掉：只剩它们时等于没有条件。
		{"route-only conditions are dropped", to(Match{Domain: []string{"a.com"}, Port: []string{"53"}, IPCIDR: []string{"10.0.0.0/8"}, Inbound: []int64{1}, Users: []int64{1}}),
			to(Match{Domain: []string{"a.com"}}), ""},

		{"only route conditions", to(Match{GeoIP: []string{"cn"}}), DNSRule{}, "at least one condition"},
		{"no condition", to(Match{}), DNSRule{}, "at least one condition"},
		{"unknown query type", to(Match{QueryType: []string{"ANY"}}), DNSRule{}, "query type"},
		{"route without server", DNSRule{Action: ActionRoute, Match: Match{Domain: []string{"a.com"}}}, DNSRule{}, "server"},
		{"unknown action", DNSRule{Action: "hijack-dns", Match: Match{Domain: []string{"a.com"}}}, DNSRule{}, "action"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.in
			err := NormalizeDNSRule(&got)
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Fatalf("err = %v, want it to mention %q", err, tt.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestNormalizeDNSSettings(t *testing.T) {
	def := DefaultDNSSettings()
	tests := []struct {
		name string
		in   DNSSettings
		want DNSSettings
		err  string
	}{
		{"empty is the default", DNSSettings{}, def, ""},
		{"ranges in canonical form", DNSSettings{Final: "cf", Strategy: "ipv4_only", HijackDNS: true, FakeIP: FakeIP{Enabled: true, Inet4Range: "100.64.1.2/10", Inet6Range: "FC00::1/18"}},
			DNSSettings{Final: "cf", Strategy: "ipv4_only", HijackDNS: true, FakeIP: FakeIP{Enabled: true, Inet4Range: "100.64.0.0/10", Inet6Range: "fc00::/18"}}, ""},

		{"final cannot be fakeip", DNSSettings{Final: "fakeip"}, DNSSettings{}, "FakeIP"},
		{"bad final", DNSSettings{Final: "Bad Tag"}, DNSSettings{}, "final"},
		{"unknown strategy", DNSSettings{Strategy: "ipv4"}, DNSSettings{}, "strategy"},
		{"fakeip needs hijacking", DNSSettings{FakeIP: FakeIP{Enabled: true}}, DNSSettings{}, "hijack"},
		{"v6 range in the v4 slot", DNSSettings{FakeIP: FakeIP{Inet4Range: "fc00::/18"}}, DNSSettings{}, "inet4_range"},
		{"range too small", DNSSettings{FakeIP: FakeIP{Inet4Range: "198.18.0.0/30"}}, DNSSettings{}, "inet4_range"},
		{"loopback range", DNSSettings{FakeIP: FakeIP{Inet4Range: "127.0.0.0/8"}}, DNSSettings{}, "loopback"},
		{"not a range", DNSSettings{FakeIP: FakeIP{Inet6Range: "nope"}}, DNSSettings{}, "inet6_range"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.in
			err := NormalizeDNSSettings(&got)
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Fatalf("err = %v, want it to mention %q", err, tt.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

// 推荐默认值本身要能通过规范化（ApplyPreset 另有测试走完整流程）。
func TestDNSPresetIsValid(t *testing.T) {
	for _, s := range presetServers {
		if err := NormalizeDNSServer(&s); err != nil {
			t.Errorf("%s: %v", s.Tag, err)
		}
	}
	v := presetSettings()
	if err := NormalizeDNSSettings(&v); err != nil {
		t.Error(err)
	}
}
