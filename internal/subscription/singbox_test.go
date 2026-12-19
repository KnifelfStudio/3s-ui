package subscription

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/rules"
	"github.com/KnifelfStudio/cantabox/internal/share"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

func parseConfig(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var cfg map[string]any
	if err := json.Unmarshal(body, &cfg); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, body)
	}
	return cfg
}

// outbound 按标签找出站，没有时为 nil。
func outbound(cfg map[string]any, tag string) map[string]any {
	for _, o := range cfg["outbounds"].([]any) {
		if m := o.(map[string]any); m["tag"] == tag {
			return m
		}
	}
	return nil
}

// nodeOutbounds 返回配置里的节点出站（去掉策略组与直连），顺序不变。
func nodeOutbounds(t *testing.T, body []byte) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, o := range parseConfig(t, body)["outbounds"].([]any) {
		m := o.(map[string]any)
		if !slices.Contains([]any{"selector", "urltest", "direct"}, m["type"]) {
			out = append(out, m)
		}
	}
	return out
}

func testNode(in inbound.Inbound, host string) share.Node {
	in.Port = 24001
	return share.Node{Inbound: in, Host: host, Account: share.Account{Name: "user-7", Credential: user.Credential{UUID: "uuid-7", Password: "pw-7"}}}
}

var (
	testReality = inbound.TLS{Mode: inbound.TLSReality, Reality: &inbound.Reality{
		HandshakeServer: "www.microsoft.com", HandshakePort: 443, ShortID: "abcd1234", PrivateKey: "PRIV-KEY", PublicKey: "PUB-KEY",
	}}
	testCert = inbound.TLS{Mode: inbound.TLSCert, CertificatePath: "/c", KeyPath: "/k"}
)

// 每种协议（及其 TLS / 传输的组合）生成的出站逐字段对照。
func TestSingBoxOutbounds(t *testing.T) {
	tcp := inbound.Transport{Type: inbound.TransportTCP}
	tests := []struct {
		name string
		node share.Node
		want string
	}{
		{
			"vless reality over tcp: vision flow, utls and the reality public key",
			testNode(inbound.Inbound{Name: "r", Protocol: inbound.VLESS, TLS: testReality, Transport: tcp}, "node.example.com"),
			`{"type":"vless","tag":"r","server":"node.example.com","server_port":24001,"uuid":"uuid-7","flow":"xtls-rprx-vision",
			  "tls":{"enabled":true,"server_name":"www.microsoft.com","utls":{"enabled":true,"fingerprint":"chrome"},
			         "reality":{"enabled":true,"public_key":"PUB-KEY","short_id":"abcd1234"}}}`,
		},
		{
			"vless reality over grpc has no flow",
			testNode(inbound.Inbound{Name: "rg", Protocol: inbound.VLESS, TLS: testReality, Transport: inbound.Transport{Type: inbound.TransportGRPC, ServiceName: "svc"}}, "node.example.com"),
			`{"type":"vless","tag":"rg","server":"node.example.com","server_port":24001,"uuid":"uuid-7",
			  "tls":{"enabled":true,"server_name":"www.microsoft.com","utls":{"enabled":true,"fingerprint":"chrome"},
			         "reality":{"enabled":true,"public_key":"PUB-KEY","short_id":"abcd1234"}},
			  "transport":{"type":"grpc","service_name":"svc"}}`,
		},
		{
			"vless tls over websocket with a host header",
			testNode(inbound.Inbound{Name: "w", Protocol: inbound.VLESS, TLS: testCert, Transport: inbound.Transport{Type: inbound.TransportWS, Path: "/ray", Host: "cdn.example.com"}}, "node.example.com"),
			`{"type":"vless","tag":"w","server":"node.example.com","server_port":24001,"uuid":"uuid-7",
			  "tls":{"enabled":true,"server_name":"node.example.com"},
			  "transport":{"type":"ws","path":"/ray","headers":{"Host":"cdn.example.com"}}}`,
		},
		{
			"vless tls over httpupgrade keeps the host in its own field",
			testNode(inbound.Inbound{Name: "hu", Protocol: inbound.VLESS, TLS: testCert, Transport: inbound.Transport{Type: inbound.TransportHTTPUpgrade, Path: "/up", Host: "cdn.example.com"}}, "node.example.com"),
			`{"type":"vless","tag":"hu","server":"node.example.com","server_port":24001,"uuid":"uuid-7",
			  "tls":{"enabled":true,"server_name":"node.example.com"},
			  "transport":{"type":"httpupgrade","path":"/up","host":"cdn.example.com"}}`,
		},
		{
			"vmess over plain httpupgrade without a host",
			testNode(inbound.Inbound{Name: "vh", Protocol: inbound.VMess, TLS: inbound.TLS{Mode: inbound.TLSNone}, Transport: inbound.Transport{Type: inbound.TransportHTTPUpgrade, Path: "/up"}}, "node.example.com"),
			`{"type":"vmess","tag":"vh","server":"node.example.com","server_port":24001,"uuid":"uuid-7","transport":{"type":"httpupgrade","path":"/up"}}`,
		},
		{
			"vmess tls with multiplex asks the client to use smux",
			testNode(inbound.Inbound{Name: "vm", Protocol: inbound.VMess, TLS: testCert, Transport: tcp, Options: inbound.Options{Multiplex: true}}, "node.example.com"),
			`{"type":"vmess","tag":"vm","server":"node.example.com","server_port":24001,"uuid":"uuid-7",
			  "tls":{"enabled":true,"server_name":"node.example.com"},"multiplex":{"enabled":true,"protocol":"smux"}}`,
		},
		{
			"trojan with multiplex padding repeats the padding (the server rejects clients without it)",
			testNode(inbound.Inbound{Name: "tm", Protocol: inbound.Trojan, TLS: testCert, Transport: tcp, Options: inbound.Options{Multiplex: true, MultiplexPadding: true}}, "node.example.com"),
			`{"type":"trojan","tag":"tm","server":"node.example.com","server_port":24001,"password":"pw-7",
			  "tls":{"enabled":true,"server_name":"node.example.com"},"multiplex":{"enabled":true,"protocol":"smux","padding":true}}`,
		},
		{
			"vless reality tcp keeps Vision and gets no multiplex",
			testNode(inbound.Inbound{Name: "rv", Protocol: inbound.VLESS, TLS: testReality, Transport: tcp, Options: inbound.Options{Multiplex: true}}, "node.example.com"),
			`{"type":"vless","tag":"rv","server":"node.example.com","server_port":24001,"uuid":"uuid-7","flow":"xtls-rprx-vision",
			  "tls":{"enabled":true,"server_name":"www.microsoft.com","utls":{"enabled":true,"fingerprint":"chrome"},"reality":{"enabled":true,"public_key":"PUB-KEY","short_id":"abcd1234"}}}`,
		},
		{
			"vless without tls has neither tls nor flow",
			testNode(inbound.Inbound{Name: "plain", Protocol: inbound.VLESS, TLS: inbound.TLS{Mode: inbound.TLSNone}, Transport: tcp}, "203.0.113.9"),
			`{"type":"vless","tag":"plain","server":"203.0.113.9","server_port":24001,"uuid":"uuid-7"}`,
		},
		{
			"vmess tls over grpc",
			testNode(inbound.Inbound{Name: "vm", Protocol: inbound.VMess, TLS: testCert, Transport: inbound.Transport{Type: inbound.TransportGRPC, ServiceName: "svc"}}, "node.example.com"),
			`{"type":"vmess","tag":"vm","server":"node.example.com","server_port":24001,"uuid":"uuid-7",
			  "tls":{"enabled":true,"server_name":"node.example.com"},"transport":{"type":"grpc","service_name":"svc"}}`,
		},
		{
			"vmess over plain websocket",
			testNode(inbound.Inbound{Name: "vw", Protocol: inbound.VMess, TLS: inbound.TLS{Mode: inbound.TLSNone}, Transport: inbound.Transport{Type: inbound.TransportWS, Path: "/ws"}}, "node.example.com"),
			`{"type":"vmess","tag":"vw","server":"node.example.com","server_port":24001,"uuid":"uuid-7","transport":{"type":"ws","path":"/ws"}}`,
		},
		{
			"trojan on an IP node: no server_name, the client verifies against the IP",
			testNode(inbound.Inbound{Name: "t", Protocol: inbound.Trojan, TLS: testCert, Transport: tcp}, "203.0.113.9"),
			`{"type":"trojan","tag":"t","server":"203.0.113.9","server_port":24001,"password":"pw-7","tls":{"enabled":true}}`,
		},
		{
			"hysteria2 with salamander obfs",
			testNode(inbound.Inbound{Name: "h", Protocol: inbound.Hysteria2, TLS: testCert, Options: inbound.Options{ObfsPassword: "obfs-secret", Masquerade: &inbound.Masquerade{Type: "proxy", URL: "https://example.com"}}}, "node.example.com"),
			`{"type":"hysteria2","tag":"h","server":"node.example.com","server_port":24001,"password":"pw-7",
			  "obfs":{"type":"salamander","password":"obfs-secret"},"tls":{"enabled":true,"server_name":"node.example.com"}}`,
		},
		{
			"trojan with a configured sni and alpn",
			testNode(inbound.Inbound{Name: "t", Protocol: inbound.Trojan, TLS: tunedCert(func(t *inbound.TLS) {
				t.ServerName, t.ALPN = "front.example.com", []string{"h2", "http/1.1"}
			}), Transport: tcp}, "203.0.113.9"),
			`{"type":"trojan","tag":"t","server":"203.0.113.9","server_port":24001,"password":"pw-7",
			  "tls":{"enabled":true,"server_name":"front.example.com","alpn":["h2","http/1.1"]}}`,
		},
		{
			"hysteria2 with port hopping drops server_port",
			testNode(inbound.Inbound{Name: "hp", Protocol: inbound.Hysteria2, TLS: testCert, Options: inbound.Options{PortRange: "20000-30000,40000-40100"}}, "node.example.com"),
			`{"type":"hysteria2","tag":"hp","server":"node.example.com","server_ports":["20000:30000","40000:40100"],"password":"pw-7","tls":{"enabled":true,"server_name":"node.example.com"}}`,
		},
		{
			"hysteria2 without obfs",
			testNode(inbound.Inbound{Name: "h0", Protocol: inbound.Hysteria2, TLS: testCert}, "node.example.com"),
			`{"type":"hysteria2","tag":"h0","server":"node.example.com","server_port":24001,"password":"pw-7","tls":{"enabled":true,"server_name":"node.example.com"}}`,
		},
		{
			"tuic with the inbound's congestion control and 0-rtt",
			testNode(inbound.Inbound{Name: "tu", Protocol: inbound.TUIC, TLS: testCert, Options: inbound.Options{CongestionControl: "cubic", ZeroRTT: true}}, "node.example.com"),
			`{"type":"tuic","tag":"tu","server":"node.example.com","server_port":24001,"uuid":"uuid-7","password":"pw-7",
			  "congestion_control":"cubic","zero_rtt_handshake":true,"tls":{"enabled":true,"server_name":"node.example.com","alpn":["h3"]}}`,
		},
		{
			"anytls",
			testNode(inbound.Inbound{Name: "a", Protocol: inbound.AnyTLS, TLS: testCert}, "node.example.com"),
			`{"type":"anytls","tag":"a","server":"node.example.com","server_port":24001,"password":"pw-7","tls":{"enabled":true,"server_name":"node.example.com"}}`,
		},
		{
			"naive logs in with the proxy user name",
			testNode(inbound.Inbound{Name: "n", Protocol: inbound.Naive, TLS: testCert}, "node.example.com"),
			`{"type":"naive","tag":"n","server":"node.example.com","server_port":24001,"username":"user-7","password":"pw-7","tls":{"enabled":true,"server_name":"node.example.com"}}`,
		},
		{
			"snell v5 is dialed as version 4, with the user key",
			testNode(inbound.Inbound{Name: "s5", Protocol: inbound.Snell, Options: inbound.Options{SnellVersion: 5, PSK: "server-psk-123", ObfsMode: "none"}}, "node.example.com"),
			`{"type":"snell","tag":"s5","server":"node.example.com","server_port":24001,"version":4,"psk":"server-psk-123","userkey":"pw-7"}`,
		},
		{
			"snell v5 http obfs",
			testNode(inbound.Inbound{Name: "s5h", Protocol: inbound.Snell, Options: inbound.Options{SnellVersion: 5, PSK: "server-psk-123", ObfsMode: "http"}}, "node.example.com"),
			`{"type":"snell","tag":"s5h","server":"node.example.com","server_port":24001,"version":4,"psk":"server-psk-123","userkey":"pw-7","obfs_mode":"http"}`,
		},
		{
			"snell v6 with a non-default shaping mode",
			testNode(inbound.Inbound{Name: "s6", Protocol: inbound.Snell, Options: inbound.Options{SnellVersion: 6, PSK: "server-psk-123", Shaping: "unsafe-raw"}}, "node.example.com"),
			`{"type":"snell","tag":"s6","server":"node.example.com","server_port":24001,"version":6,"psk":"server-psk-123","userkey":"pw-7","mode":"unsafe-raw"}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body, err := singBox{}.Render(Profile{Nodes: []share.Node{tt.node}})
			if err != nil {
				t.Fatal(err)
			}
			var want map[string]any
			if err := json.Unmarshal([]byte(tt.want), &want); err != nil {
				t.Fatal(err)
			}
			got := nodeOutbounds(t, body)
			if len(got) != 1 || !reflect.DeepEqual(got[0], want) {
				b, _ := json.Marshal(got)
				t.Errorf("outbounds = %s\nwant [%s]", b, tt.want)
			}
		})
	}
}

// 加协议时 singBoxProtocols 必须一起加（与 share 的 linkers、core 的 inboundKinds 并列）。
func TestSingBoxCoversEveryProtocol(t *testing.T) {
	for _, p := range inbound.Protocols() {
		if _, ok := singBoxProtocols[p]; !ok {
			t.Errorf("no sing-box outbound for %s", p)
		}
	}
	if _, err := (singBox{}).Render(Profile{Nodes: []share.Node{{Inbound: inbound.Inbound{Name: "x", Protocol: "shadowsocks"}, Host: "h"}}}); err == nil {
		t.Error("an unknown protocol was rendered")
	}
}

// 策略组、节点名与没有节点时的配置。
func TestSingBoxGroups(t *testing.T) {
	tests := []struct {
		name      string
		nodes     []string // 入站名称
		selector  []any
		urltest   []any // nil 表示没有自动测速组
		lastRule  map[string]any
		wantNodes int
	}{
		{
			name: "nodes go into the selector behind auto, which tests them all", nodes: []string{"hk", "jp"},
			selector: []any{"auto", "hk", "jp"}, urltest: []any{"hk", "jp"},
			lastRule: map[string]any{"domain": []any{"yacd.haishan.me"}, "outbound": "direct"}, wantNodes: 2,
		},
		{
			name: "a node named like a built-in outbound is renamed", nodes: []string{"direct", "proxy", "direct (2)"},
			selector: []any{"auto", "direct (2)", "proxy (2)", "direct (2) (2)"}, urltest: []any{"direct (2)", "proxy (2)", "direct (2) (2)"},
			lastRule: map[string]any{"domain": []any{"yacd.haishan.me"}, "outbound": "direct"}, wantNodes: 3,
		},
		{
			name:     "no nodes: an importable config that rejects everything instead of silently going direct",
			selector: []any{"direct"}, lastRule: map[string]any{"action": "reject"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var nodes []share.Node
			for _, name := range tt.nodes {
				nodes = append(nodes, testNode(inbound.Inbound{Name: name, Protocol: inbound.Trojan, TLS: testCert}, "node.example.com"))
			}
			body, err := singBox{}.Render(Profile{Nodes: nodes, Table: rules.Table()})
			if err != nil {
				t.Fatal(err)
			}
			cfg := parseConfig(t, body)
			if got := outbound(cfg, "proxy")["outbounds"]; !reflect.DeepEqual(got, tt.selector) {
				t.Errorf("selector = %v, want %v", got, tt.selector)
			}
			auto := outbound(cfg, "auto")
			if (auto == nil) != (tt.urltest == nil) || (auto != nil && !reflect.DeepEqual(auto["outbounds"], tt.urltest)) {
				t.Errorf("urltest = %v, want members %v", auto, tt.urltest)
			}
			rules := cfg["route"].(map[string]any)["rules"].([]any)
			if got := rules[len(rules)-1]; !reflect.DeepEqual(got, tt.lastRule) {
				t.Errorf("last rule = %v, want %v", got, tt.lastRule)
			}
			if got := len(nodeOutbounds(t, body)); got != tt.wantNodes || outbound(cfg, "direct")["type"] != "direct" {
				t.Errorf("%d node outbounds (want %d), direct = %v", got, tt.wantNodes, outbound(cfg, "direct"))
			}
		})
	}
}

// realNodes 是每种协议、经 inbound.Normalize 补全（Reality 密钥是真的）的节点，用来给真实的 sing-box 校验。
func realNodes(t *testing.T) []share.Node {
	t.Helper()
	cert := inbound.TLS{Mode: inbound.TLSCert, CertificatePath: "/etc/ssl/node.pem", KeyPath: "/etc/ssl/node.key"}
	ins := []inbound.Inbound{
		{Name: "vless-reality", Protocol: inbound.VLESS},
		{Name: "vless-reality-grpc", Protocol: inbound.VLESS, Transport: inbound.Transport{Type: inbound.TransportGRPC}},
		{Name: "vless-ws", Protocol: inbound.VLESS, TLS: cert, Transport: inbound.Transport{Type: inbound.TransportWS, Host: "cdn.example.com"}},
		{Name: "vmess-grpc", Protocol: inbound.VMess, TLS: cert, Transport: inbound.Transport{Type: inbound.TransportGRPC}},
		{Name: "vmess", Protocol: inbound.VMess},
		{Name: "trojan", Protocol: inbound.Trojan, TLS: cert},
		{Name: "hysteria2", Protocol: inbound.Hysteria2, TLS: cert, Options: inbound.Options{ObfsPassword: "obfs"}},
		{Name: "tuic", Protocol: inbound.TUIC, TLS: cert, Options: inbound.Options{ZeroRTT: true}},
		{Name: "anytls", Protocol: inbound.AnyTLS, TLS: cert},
		{Name: "direct", Protocol: inbound.AnyTLS, TLS: cert}, // 与内置出站同名
		{Name: "naive", Protocol: inbound.Naive, TLS: cert},
		{Name: "snell", Protocol: inbound.Snell},
		{Name: "snell-http", Protocol: inbound.Snell, Options: inbound.Options{SnellVersion: 5, ObfsMode: "http"}},
		{Name: "snell-v6", Protocol: inbound.Snell, Options: inbound.Options{SnellVersion: 6, Shaping: "unshaped"}},
	}
	var nodes []share.Node
	for i, in := range ins {
		in.Port = 30000 + i
		if err := inbound.Normalize(&in); err != nil {
			t.Fatalf("%s: %v", in.Name, err)
		}
		c, err := user.NewCredential(in.Protocol)
		if err != nil {
			t.Fatal(err)
		}
		nodes = append(nodes, share.Node{Inbound: in, Host: "node.example.com", Account: share.Account{Name: "alice", Credential: c}})
	}
	return nodes
}

// 验收：渲染出的完整配置能通过真实 sing-box 的 check（.tools/sing-box/sing-box 不存在时跳过，见 make core），
// 包括每个预设模板与用到每种匹配的模板生成的规则、规则集、DNS 规则与 HTTP 客户端。
// 面板的核心不带 with_naive_outbound（Naive 出站要 cronet，服务端用不着），这时 Naive 节点单独校验：
// 它只应在初始化出站时因为没编译进来而失败，说明字段都通过了解析（sing-box 拒绝未知字段）。
func testCustomRules(t *testing.T) []rules.Entry {
	t.Helper()
	custom, err := rules.ParseCustom(strings.Join([]string{
		"DOMAIN-SUFFIX,knifelf.club,DIRECT", "DOMAIN-KEYWORD,ads,REJECT", "IP-CIDR6,2001:db8::/32,PROXY",
		"SRC-IP-CIDR,192.168.1.0/24,DIRECT", "DST-PORT,443,PROXY", "DST-PORT,6881-6889,REJECT",
		"PROCESS-NAME,Telegram Desktop,PROXY", "GEOIP,cn,DIRECT", "GEOSITE,google,PROXY",
	}, "\n"))
	if err != nil {
		t.Fatal(err)
	}
	return custom
}

// 自定义规则排在分流表之前；GEOIP、GEOSITE 没有内置数据，略过；域名类的另进 DNS 规则（直连用本地、代理用远端）。
func TestSingBoxCustomRules(t *testing.T) {
	p := tableProfile(rules.SRS)
	p.Custom = testCustomRules(t)
	body, err := singBox{}.Render(p)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		DNS   struct{ Rules []map[string]any }
		Route struct{ Rules []map[string]any }
	}
	if err := json.Unmarshal(body, &cfg); err != nil {
		t.Fatal(err)
	}
	want := []map[string]any{
		{"domain_suffix": []any{"knifelf.club"}, "outbound": "direct"},
		{"domain_keyword": []any{"ads"}, "action": "reject"},
		{"ip_cidr": []any{"2001:db8::/32"}, "outbound": "proxy"},
		{"source_ip_cidr": []any{"192.168.1.0/24"}, "outbound": "direct"},
		{"port": []any{443.0}, "outbound": "proxy"},
		{"port_range": []any{"6881:6889"}, "action": "reject"},
		{"process_name": []any{"Telegram Desktop"}, "outbound": "proxy"},
	}
	if got := cfg.Route.Rules[3 : 3+len(want)]; !reflect.DeepEqual(got, want) { // 前三条是 sniff、hijack-dns 与私有地址直连
		t.Errorf("route rules = %v\nwant %v", got, want)
	}
	if got := cfg.Route.Rules[3+len(want)]["rule_set"]; !reflect.DeepEqual(got, []any{"loyalsoldier-applications"}) {
		t.Errorf("the table does not follow the custom rules: %v", cfg.Route.Rules[3+len(want)])
	}
	if got := cfg.DNS.Rules[0]; !reflect.DeepEqual(got, map[string]any{"domain_suffix": []any{"knifelf.club"}, "server": "local"}) {
		t.Errorf("first DNS rule = %v", got)
	}
}

func TestSingBoxPassesRealSingBoxCheck(t *testing.T) {
	bin, err := filepath.Abs("../../.tools/sing-box/sing-box")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(bin); err != nil {
		t.Skipf("real sing-box not found at %s; skipping the test that runs it", bin)
	}
	version, err := exec.Command(bin, "version").Output()
	if err != nil {
		t.Fatal(err)
	}
	check := func(p Profile) (string, error) {
		body, err := singBox{}.Render(p)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, body, 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command(bin, "check", "-c", path, "--disable-color").CombinedOutput()
		return string(out), err
	}

	all := realNodes(t)
	hasNaive := strings.Contains(string(version), "with_naive_outbound")
	if !hasNaive {
		naive := slices.IndexFunc(all, func(n share.Node) bool { return n.Inbound.Protocol == inbound.Naive })
		out, err := check(Profile{Nodes: all[naive : naive+1]})
		if err == nil || !strings.Contains(out, "naive outbound is not included in this build") {
			t.Errorf("naive outbound: err = %v, want only the missing build tag\n%s", err, out)
		}
		all = slices.Delete(all, naive, naive+1)
	}
	withTable := tableProfile(rules.SRS)
	withTable.Nodes = all
	withTable.Custom = testCustomRules(t)
	cases := map[string]Profile{"every protocol": {Nodes: all}, "no nodes": {}, "the whole routing table with custom rules": withTable}
	for name, p := range cases {
		if out, err := check(p); err != nil || out != "" {
			t.Errorf("%s: sing-box check: %v\n%s", name, err, out)
		}
	}
	// 模板合并后的配置（加一个入站、一个 DNS 服务器、改日志级别）同样要被接受。
	body, err := singBox{}.Render(withTable)
	if err != nil {
		t.Fatal(err)
	}
	merged, err := applyTemplate(formatSingBox, `{"log":{"level":"warn"},"inbounds":[{"type":"mixed","tag":"mixed-in","listen":"127.0.0.1","listen_port":2080}],"dns":{"servers":[{"type":"udp","tag":"cf","server":"1.1.1.1"}]}}`, body)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "merged.json")
	if err := os.WriteFile(path, merged, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(bin, "check", "-c", path, "--disable-color").CombinedOutput(); err != nil || len(out) != 0 {
		t.Errorf("merged with a template: sing-box check: %v\n%s", err, out)
	}
}

// tunedCert 在 testCert 上叠加 SNI、ALPN 这类调节项（不改共用的 testCert）。
func tunedCert(mut func(*inbound.TLS)) inbound.TLS {
	t := testCert
	mut(&t)
	return t
}
