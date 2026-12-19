package subscription

import (
	"bytes"
	"context"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/rules"
	"github.com/KnifelfStudio/cantabox/internal/share"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

func parseClash(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var cfg map[string]any
	if err := yaml.Unmarshal(body, &cfg); err != nil {
		t.Fatalf("output is not YAML: %v\n%s", err, body)
	}
	return cfg
}

func parseYAML(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := yaml.Unmarshal([]byte(s), &m); err != nil {
		t.Fatalf("bad expectation %q: %v", s, err)
	}
	return m
}

// 每种协议（及其 TLS / 传输的组合）生成的 proxies 项逐字段对照；渲染结果再解析回来比较，同时证明 YAML 能往返。
func TestClashProxies(t *testing.T) {
	tcp := inbound.Transport{Type: inbound.TransportTCP}
	tests := []struct {
		name string
		node share.Node
		want string
	}{
		{
			"vless reality over tcp: vision flow, fingerprint and the reality keys",
			testNode(inbound.Inbound{Name: "r", Protocol: inbound.VLESS, TLS: testReality, Transport: tcp}, "node.example.com"),
			`{name: r, type: vless, server: node.example.com, port: 24001, udp: true, uuid: uuid-7, flow: xtls-rprx-vision,
			  tls: true, servername: www.microsoft.com, client-fingerprint: chrome,
			  reality-opts: {public-key: PUB-KEY, short-id: abcd1234}}`,
		},
		{
			"vless reality over grpc has no flow",
			testNode(inbound.Inbound{Name: "rg", Protocol: inbound.VLESS, TLS: testReality, Transport: inbound.Transport{Type: inbound.TransportGRPC, ServiceName: "svc"}}, "node.example.com"),
			`{name: rg, type: vless, server: node.example.com, port: 24001, udp: true, uuid: uuid-7,
			  tls: true, servername: www.microsoft.com, client-fingerprint: chrome,
			  reality-opts: {public-key: PUB-KEY, short-id: abcd1234},
			  network: grpc, grpc-opts: {grpc-service-name: svc}}`,
		},
		{
			"vless tls over ws with a Host header",
			testNode(inbound.Inbound{Name: "w", Protocol: inbound.VLESS, TLS: testCert, Transport: inbound.Transport{Type: inbound.TransportWS, Path: "/ws", Host: "cdn.example.com"}}, "node.example.com"),
			`{name: w, type: vless, server: node.example.com, port: 24001, udp: true, uuid: uuid-7,
			  tls: true, servername: node.example.com,
			  network: ws, ws-opts: {path: /ws, headers: {Host: cdn.example.com}}}`,
		},
		{
			"vless tls over httpupgrade is ws with the upgrade flag",
			testNode(inbound.Inbound{Name: "hu", Protocol: inbound.VLESS, TLS: testCert, Transport: inbound.Transport{Type: inbound.TransportHTTPUpgrade, Path: "/up", Host: "cdn.example.com"}}, "node.example.com"),
			`{name: hu, type: vless, server: node.example.com, port: 24001, udp: true, uuid: uuid-7,
			  tls: true, servername: node.example.com,
			  network: ws, ws-opts: {path: /up, headers: {Host: cdn.example.com}, v2ray-http-upgrade: true}}`,
		},
		{
			"vmess tls with multiplex writes smux",
			testNode(inbound.Inbound{Name: "vm", Protocol: inbound.VMess, TLS: testCert, Transport: tcp, Options: inbound.Options{Multiplex: true}}, "node.example.com"),
			`{name: vm, type: vmess, server: node.example.com, port: 24001, udp: true, uuid: uuid-7, alterId: 0, cipher: auto,
			  tls: true, servername: node.example.com, smux: {enabled: true, protocol: smux}}`,
		},
		{
			"trojan with multiplex padding",
			testNode(inbound.Inbound{Name: "tm", Protocol: inbound.Trojan, TLS: testCert, Transport: tcp, Options: inbound.Options{Multiplex: true, MultiplexPadding: true}}, "node.example.com"),
			`{name: tm, type: trojan, server: node.example.com, port: 24001, udp: true, password: pw-7, sni: node.example.com,
			  smux: {enabled: true, protocol: smux, padding: true}}`,
		},
		{
			"vless without tls",
			testNode(inbound.Inbound{Name: "p", Protocol: inbound.VLESS, TLS: inbound.TLS{Mode: inbound.TLSNone}, Transport: tcp}, "node.example.com"),
			`{name: p, type: vless, server: node.example.com, port: 24001, udp: true, uuid: uuid-7}`,
		},
		{
			"vmess tls over grpc: alterId 0 and cipher auto are written",
			testNode(inbound.Inbound{Name: "vg", Protocol: inbound.VMess, TLS: testCert, Transport: inbound.Transport{Type: inbound.TransportGRPC, ServiceName: "g"}}, "node.example.com"),
			`{name: vg, type: vmess, server: node.example.com, port: 24001, udp: true, uuid: uuid-7, alterId: 0, cipher: auto,
			  tls: true, servername: node.example.com, network: grpc, grpc-opts: {grpc-service-name: g}}`,
		},
		{
			"vmess plain over ws without a Host header",
			testNode(inbound.Inbound{Name: "vw", Protocol: inbound.VMess, TLS: inbound.TLS{Mode: inbound.TLSNone}, Transport: inbound.Transport{Type: inbound.TransportWS, Path: "/p"}}, "node.example.com"),
			`{name: vw, type: vmess, server: node.example.com, port: 24001, udp: true, uuid: uuid-7, alterId: 0, cipher: auto,
			  network: ws, ws-opts: {path: /p}}`,
		},
		{
			"trojan uses sni and, on an IP node, writes none",
			testNode(inbound.Inbound{Name: "t", Protocol: inbound.Trojan, TLS: testCert, Transport: tcp}, "203.0.113.5"),
			`{name: t, type: trojan, server: 203.0.113.5, port: 24001, udp: true, password: pw-7}`,
		},
		{
			"trojan over ws",
			testNode(inbound.Inbound{Name: "tw", Protocol: inbound.Trojan, TLS: testCert, Transport: inbound.Transport{Type: inbound.TransportWS, Path: "/t"}}, "node.example.com"),
			`{name: tw, type: trojan, server: node.example.com, port: 24001, udp: true, password: pw-7, sni: node.example.com,
			  network: ws, ws-opts: {path: /t}}`,
		},
		{
			"trojan with a configured sni and alpn",
			testNode(inbound.Inbound{Name: "t", Protocol: inbound.Trojan, TLS: tunedCert(func(t *inbound.TLS) {
				t.ServerName, t.ALPN = "front.example.com", []string{"h2", "http/1.1"}
			}), Transport: tcp}, "203.0.113.5"),
			`{name: t, type: trojan, server: 203.0.113.5, port: 24001, udp: true, password: pw-7, sni: front.example.com, alpn: [h2, http/1.1]}`,
		},
		{
			"vless tls capped at 1.2 has no vision flow",
			testNode(inbound.Inbound{Name: "v", Protocol: inbound.VLESS, TLS: tunedCert(func(t *inbound.TLS) { t.MaxVersion = "1.2" }), Transport: tcp}, "node.example.com"),
			`{name: v, type: vless, server: node.example.com, port: 24001, udp: true, uuid: uuid-7, tls: true, servername: node.example.com}`,
		},
		{
			"hysteria2 with salamander obfs",
			testNode(inbound.Inbound{Name: "h", Protocol: inbound.Hysteria2, TLS: testCert, Options: inbound.Options{ObfsPassword: "obfs-pw"}}, "node.example.com"),
			`{name: h, type: hysteria2, server: node.example.com, port: 24001, udp: true, password: pw-7, sni: node.example.com,
			  alpn: [h3], obfs: salamander, obfs-password: obfs-pw}`,
		},
		{
			"hysteria2 with port hopping",
			testNode(inbound.Inbound{Name: "hp", Protocol: inbound.Hysteria2, TLS: testCert, Options: inbound.Options{PortRange: "20000-30000,40000-40100"}}, "node.example.com"),
			`{name: hp, type: hysteria2, server: node.example.com, port: 24001, udp: true, password: pw-7, sni: node.example.com, alpn: [h3], ports: "20000-30000,40000-40100"}`,
		},
		{
			"hysteria2 without obfs",
			testNode(inbound.Inbound{Name: "h0", Protocol: inbound.Hysteria2, TLS: testCert}, "node.example.com"),
			`{name: h0, type: hysteria2, server: node.example.com, port: 24001, udp: true, password: pw-7, sni: node.example.com, alpn: [h3]}`,
		},
		{
			"tuic v5 with congestion control and 0-RTT",
			testNode(inbound.Inbound{Name: "tu", Protocol: inbound.TUIC, TLS: testCert, Options: inbound.Options{CongestionControl: "cubic", ZeroRTT: true}}, "node.example.com"),
			`{name: tu, type: tuic, server: node.example.com, port: 24001, udp: true, uuid: uuid-7, password: pw-7,
			  sni: node.example.com, alpn: [h3], congestion-controller: cubic, reduce-rtt: true}`,
		},
		{
			"tuic without 0-RTT",
			testNode(inbound.Inbound{Name: "tu0", Protocol: inbound.TUIC, TLS: testCert, Options: inbound.Options{CongestionControl: "bbr"}}, "node.example.com"),
			`{name: tu0, type: tuic, server: node.example.com, port: 24001, udp: true, uuid: uuid-7, password: pw-7,
			  sni: node.example.com, alpn: [h3], congestion-controller: bbr}`,
		},
		{
			"anytls",
			testNode(inbound.Inbound{Name: "a", Protocol: inbound.AnyTLS, TLS: testCert}, "node.example.com"),
			`{name: a, type: anytls, server: node.example.com, port: 24001, udp: true, password: pw-7, sni: node.example.com}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if reason := (clash{}).Unsupported(tt.node); reason != "" {
				t.Fatalf("unsupported: %s", reason)
			}
			body, err := clash{}.Render(Profile{Nodes: []share.Node{tt.node}})
			if err != nil {
				t.Fatal(err)
			}
			proxies := parseClash(t, body)["proxies"].([]any)
			want := parseYAML(t, tt.want)
			if len(proxies) != 1 || !reflect.DeepEqual(proxies[0], any(want)) {
				t.Errorf("proxies = %v\nwant [%v]", proxies, want)
			}
			// 证书一律校验：任何节点都不写 skip-cert-verify（见 singBoxTLS）。
			if strings.Contains(string(body), "skip-cert-verify") {
				t.Error("skip-cert-verify written")
			}
		})
	}
}

// 加协议时：要么在 clashProtocols 加一条，要么确认 mihomo 不支持（Naive；Snell 有但没有 userkey），后者要在这里写明。
func TestClashUnsupported(t *testing.T) {
	var unsupported []inbound.Protocol
	for _, p := range inbound.Protocols() {
		if _, ok := clashProtocols[p]; !ok {
			unsupported = append(unsupported, p)
		}
	}
	if !reflect.DeepEqual(unsupported, []inbound.Protocol{inbound.Naive, inbound.Snell}) {
		t.Errorf("protocols without a mihomo proxy type = %v, want naive and snell (no userkey)", unsupported)
	}

	tests := []struct {
		name string
		node share.Node
		skip bool
	}{
		{"naive", testNode(inbound.Inbound{Name: "n", Protocol: inbound.Naive, TLS: testCert}, "h.example.com"), true},
		{"snell", testNode(inbound.Inbound{Name: "n", Protocol: inbound.Snell}, "h.example.com"), true},
		{"trojan without tls: mihomo forces tls", testNode(inbound.Inbound{Name: "t", Protocol: inbound.Trojan, TLS: inbound.TLS{Mode: inbound.TLSNone}}, "h.example.com"), true},
		{"trojan with tls", testNode(inbound.Inbound{Name: "t", Protocol: inbound.Trojan, TLS: testCert}, "h.example.com"), false},
		{"vless", testNode(inbound.Inbound{Name: "v", Protocol: inbound.VLESS, TLS: testReality}, "h.example.com"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := (clash{}).Unsupported(tt.node) != ""; got != tt.skip {
				t.Errorf("skipped = %v, want %v", got, tt.skip)
			}
		})
	}
	if _, err := (clash{}).Render(Profile{Nodes: []share.Node{testNode(inbound.Inbound{Name: "n", Protocol: inbound.Naive}, "h")}}); err == nil {
		t.Error("render accepted a node it reports as unsupported")
	}
}

type group struct {
	Name    string
	Type    string
	Proxies []string
}

func groups(t *testing.T, cfg map[string]any) map[string]group {
	t.Helper()
	out := map[string]group{}
	for _, g := range cfg["proxy-groups"].([]any) {
		m := g.(map[string]any)
		var ps []string
		for _, p := range m["proxies"].([]any) {
			ps = append(ps, p.(string))
		}
		out[m["name"].(string)] = group{m["name"].(string), m["type"].(string), ps}
	}
	return out
}

// 策略组、节点名与规则骨架，以及没有节点时的配置。两个组：PROXY（select，首位是 AUTO，其后是节点）与 AUTO（url-test，成员是节点）；
// 这里没有缓存任何规则集，规则只剩表里不依赖规则集的几行。
func TestClashGroupsAndRules(t *testing.T) {
	tests := []struct {
		name      string
		nodes     []string // 入站名称
		selectors []string
		rules     []string
		count     int
	}{
		{
			name: "PROXY holds AUTO first and then the nodes", nodes: []string{"hk", "jp"},
			selectors: []string{"AUTO", "hk", "jp"},
			rules:     []string{"DOMAIN,clash.razord.top,DIRECT", "DOMAIN,yacd.haishan.me,DIRECT", "GEOIP,LAN,DIRECT", "GEOIP,CN,DIRECT", "MATCH,PROXY"}, count: 2,
		},
		{
			name: "a node named like a group or a built-in outbound is renamed", nodes: []string{"DIRECT", "PROXY", "GLOBAL", "DIRECT (2)"},
			selectors: []string{"AUTO", "DIRECT (2)", "PROXY (2)", "GLOBAL (2)", "DIRECT (2) (2)"},
			rules:     []string{"DOMAIN,clash.razord.top,DIRECT", "DOMAIN,yacd.haishan.me,DIRECT", "GEOIP,LAN,DIRECT", "GEOIP,CN,DIRECT", "MATCH,PROXY"}, count: 4,
		},
		{
			name:      "no nodes: an importable config that rejects everything instead of silently going direct",
			selectors: []string{"DIRECT"}, rules: []string{"GEOIP,LAN,DIRECT,no-resolve", "MATCH,REJECT"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var nodes []share.Node
			for _, name := range tt.nodes {
				nodes = append(nodes, testNode(inbound.Inbound{Name: name, Protocol: inbound.Trojan, TLS: testCert}, "node.example.com"))
			}
			body, err := clash{}.Render(Profile{Nodes: nodes, Table: rules.Table()})
			if err != nil {
				t.Fatal(err)
			}
			cfg := parseClash(t, body)
			g := groups(t, cfg)
			if !reflect.DeepEqual(g["PROXY"].Proxies, tt.selectors) || g["PROXY"].Type != "select" {
				t.Errorf("PROXY = %+v, want select of %v", g["PROXY"], tt.selectors)
			}
			if len(tt.nodes) > 0 {
				if a := g["AUTO"]; a.Type != "url-test" || len(a.Proxies) != tt.count {
					t.Errorf("AUTO = %+v, want url-test of the %d nodes", a, tt.count)
				}
				if len(g) != 2 {
					t.Errorf("proxy groups = %+v, want PROXY and AUTO", g)
				}
			} else if len(g) != 1 {
				t.Errorf("proxy groups = %+v, want PROXY only", g)
			}
			var rules []string
			for _, r := range cfg["rules"].([]any) {
				rules = append(rules, r.(string))
			}
			if !reflect.DeepEqual(rules, tt.rules) {
				t.Errorf("rules = %v, want %v", rules, tt.rules)
			}
			if got := len(cfg["proxies"].([]any)); got != tt.count {
				t.Errorf("%d proxies, want %d", got, tt.count)
			}
			// 每个策略组成员都必须是已有的节点、组或内置出站，否则 mihomo 拒绝加载整份配置。
			known := map[string]bool{"DIRECT": true}
			for _, p := range cfg["proxies"].([]any) {
				known[p.(map[string]any)["name"].(string)] = true
			}
			for name := range g {
				known[name] = true
			}
			for _, gr := range g {
				for _, m := range gr.Proxies {
					if !known[m] {
						t.Errorf("group %s references unknown %q", gr.Name, m)
					}
				}
			}
			if dns := cfg["dns"].(map[string]any); dns["enable"] != true || dns["nameserver"] == nil {
				t.Errorf("dns = %v", dns)
			}
		})
	}
}

// 验收：订阅里有 mihomo 不支持的协议时，其余节点照常渲染，跳过的那个只记一次日志、不让整份订阅失败。
func TestRenderClashSkipsUnsupportedNodes(t *testing.T) {
	st := newStore()
	st.inbounds = append(st.inbounds, inbound.Inbound{ID: 13, Name: "naive", Protocol: inbound.Naive, Port: 24004, Enabled: true,
		TLS: inbound.TLS{Mode: inbound.TLSCert}})
	st.bindings = append(st.bindings, user.Binding{UserID: 1, InboundID: 13, Credential: user.Credential{Password: "a-naive"}})
	var logs bytes.Buffer
	svc, err := NewService(Config{Store: st, Settings: fakeSettings{host: "node.example.com"}, RuleSets: rules.Cache{Dir: t.TempDir()},
		Log: slog.New(slog.NewTextHandler(&logs, nil))})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		got, err := svc.Render(context.Background(), Request{Token: "tok-alice", Format: string(formatClash)})
		if err != nil {
			t.Fatal(err)
		}
		if got.ContentType != "text/yaml; charset=utf-8" {
			t.Errorf("content type = %q", got.ContentType)
		}
		var names []string
		for _, p := range parseClash(t, got.Body)["proxies"].([]any) {
			names = append(names, p.(map[string]any)["name"].(string))
		}
		if !reflect.DeepEqual(names, []string{"hy2", "trojan"}) {
			t.Errorf("proxies = %v, want hy2 and trojan only", names)
		}
	}
	if n := strings.Count(logs.String(), "subscription node skipped"); n != 1 || !strings.Contains(logs.String(), "inbound=naive") {
		t.Errorf("skip logged %d times, want once for naive:\n%s", n, logs.String())
	}

	// 同一份数据用 sing-box 格式拉取：它支持 Naive，不跳过。
	got, err := svc.Render(context.Background(), Request{Token: "tok-alice", Format: "sing-box"})
	if err != nil {
		t.Fatal(err)
	}
	if n := len(nodeOutbounds(t, got.Body)); n != 3 {
		t.Errorf("sing-box nodes = %d, want 3", n)
	}
}

func clashRuleLines(t *testing.T, cfg map[string]any) []string {
	t.Helper()
	var out []string
	for _, r := range cfg["rules"].([]any) {
		out = append(out, r.(string))
	}
	return out
}

// tableProfile 是一个节点加分流表引用的、都已缓存了格式 f 的规则集（地址在 https://p.example.com/r/）的 Profile。
func tableProfile(f rules.Format) Profile {
	p := Profile{
		Nodes:    []share.Node{testNode(inbound.Inbound{Name: "hk", Protocol: inbound.Trojan, TLS: testCert}, "node.example.com")},
		RuleSets: map[rules.Set]string{},
		Table:    rules.Table(),
	}
	for _, s := range rules.TableSets() {
		p.RuleSets[s] = "https://p.example.com/r/" + s.File(f)
	}
	return p
}

// 规则集都已缓存：规则行与 Loyalsoldier README 的白名单一致，每个规则集一个 yaml 的 rule-provider。
func TestClashTable(t *testing.T) {
	body, err := clash{}.Render(tableProfile(rules.YAML))
	if err != nil {
		t.Fatal(err)
	}
	cfg := parseClash(t, body)
	want := []string{
		"RULE-SET,applications,DIRECT", "DOMAIN,clash.razord.top,DIRECT", "DOMAIN,yacd.haishan.me,DIRECT",
		"RULE-SET,private,DIRECT", "RULE-SET,reject,REJECT", "RULE-SET,icloud,DIRECT", "RULE-SET,apple,DIRECT",
		"RULE-SET,google,PROXY", "RULE-SET,proxy,PROXY", "RULE-SET,direct,DIRECT", "RULE-SET,lancidr,DIRECT", "RULE-SET,cncidr,DIRECT",
		"RULE-SET,telegramcidr,PROXY", "GEOIP,LAN,DIRECT", "GEOIP,CN,DIRECT", "MATCH,PROXY",
	}
	if got := clashRuleLines(t, cfg); !reflect.DeepEqual(got, want) {
		t.Errorf("rules = %q\nwant %q", got, want)
	}
	providers, _ := cfg["rule-providers"].(map[string]any)
	if len(providers) != 11 {
		t.Errorf("%d rule-providers, want 11", len(providers))
	}
	for _, s := range rules.TableSets() {
		behavior, _ := rules.LoyalsoldierBehavior(s.Name)
		wantP := map[string]any{"type": "http", "behavior": behavior, "format": "yaml", "interval": 86400, "url": "https://p.example.com/r/loyalsoldier-" + s.Name + ".yaml"}
		if !reflect.DeepEqual(providers[s.Name], wantP) {
			t.Errorf("provider %s = %v, want %v", s.Name, providers[s.Name], wantP)
		}
	}
	g := groups(t, cfg)
	if !reflect.DeepEqual(g["PROXY"].Proxies, []string{"AUTO", "hk"}) || g["PROXY"].Type != "select" || g["AUTO"].Type != "url-test" || !reflect.DeepEqual(g["AUTO"].Proxies, []string{"hk"}) {
		t.Errorf("proxy groups = %+v", g)
	}
}

// 自定义规则排在分流表之前，Clash 原样认得每种类型；no-resolve 只留在按 IP 匹配的行上。
func TestClashCustomRulesComeFirst(t *testing.T) {
	p := tableProfile(rules.YAML)
	var err error
	if p.Custom, err = rules.ParseCustom("DOMAIN-SUFFIX,knifelf.club,DIRECT\nGEOIP,cn,PROXY,no-resolve\nPROCESS-NAME,Telegram Desktop,REJECT"); err != nil {
		t.Fatal(err)
	}
	body, err := clash{}.Render(p)
	if err != nil {
		t.Fatal(err)
	}
	got := clashRuleLines(t, parseClash(t, body))
	want := []string{"DOMAIN-SUFFIX,knifelf.club,DIRECT", "GEOIP,cn,PROXY,no-resolve", "PROCESS-NAME,Telegram Desktop,REJECT", "RULE-SET,applications,DIRECT"}
	if !reflect.DeepEqual(got[:4], want) {
		t.Errorf("rules = %q\nwant prefix %q", got, want)
	}
}

// 规则集没缓存、或缓存了但没设面板对外地址（给不出地址）：省略对应的规则与 provider，订阅照常。
// 表末尾的 GEOIP 用 mihomo 内置数据，国内流量仍直连；缺的 google 就是少了一条代理规则。
func TestClashTableMissingSets(t *testing.T) {
	noSets := tableProfile(rules.YAML)
	noSets.RuleSets = nil
	noAddress := tableProfile(rules.YAML)
	for s := range noAddress.RuleSets {
		noAddress.RuleSets[s] = ""
	}
	noGoogle := tableProfile(rules.YAML)
	delete(noGoogle.RuleSets, rules.Set{Kind: rules.Loyalsoldier, Name: "google"})

	bare := []string{"DOMAIN,clash.razord.top,DIRECT", "DOMAIN,yacd.haishan.me,DIRECT", "GEOIP,LAN,DIRECT", "GEOIP,CN,DIRECT", "MATCH,PROXY"}
	tests := []struct {
		name          string
		p             Profile
		wantProviders int
		missing       string // 不该出现的规则行
	}{
		{"nothing cached", noSets, 0, "RULE-SET"},
		{"cached but no public URL", noAddress, 0, "RULE-SET"},
		{"without google", noGoogle, 10, "RULE-SET,google"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body, err := clash{}.Render(tt.p)
			if err != nil {
				t.Fatal(err)
			}
			cfg := parseClash(t, body)
			got := clashRuleLines(t, cfg)
			for _, l := range got {
				if strings.HasPrefix(l, tt.missing) {
					t.Errorf("rule %q should have been left out: %q", l, got)
				}
			}
			if tt.wantProviders == 0 && !reflect.DeepEqual(got, bare) {
				t.Errorf("rules = %q, want %q", got, bare)
			}
			providers, _ := cfg["rule-providers"].(map[string]any)
			if len(providers) != tt.wantProviders {
				t.Errorf("%d providers, want %d: %v", len(providers), tt.wantProviders, providers)
			}
		})
	}
}

// 没有节点时订阅仍是"拒绝一切"，分流表不参与。
func TestClashNoNodesRejectsEverything(t *testing.T) {
	p := tableProfile(rules.YAML)
	p.Nodes = nil
	body, err := clash{}.Render(p)
	if err != nil {
		t.Fatal(err)
	}
	cfg := parseClash(t, body)
	if got, want := clashRuleLines(t, cfg), []string{"GEOIP,LAN,DIRECT,no-resolve", "MATCH,REJECT"}; !reflect.DeepEqual(got, want) {
		t.Errorf("rules = %q, want %q", got, want)
	}
	if g := groups(t, cfg); len(g) != 1 || !reflect.DeepEqual(g["PROXY"].Proxies, []string{"DIRECT"}) || cfg["rule-providers"] != nil {
		t.Errorf("groups = %+v, providers = %v", g, cfg["rule-providers"])
	}
}
