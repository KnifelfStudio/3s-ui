package share

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

const (
	testUUID = "5f3c9f0e-8f6d-4c53-9d0a-1f2e3d4c5b6a"
	testPass = "p@ss/w:rd+1"
)

func reality() inbound.TLS {
	return inbound.TLS{Mode: inbound.TLSReality, Reality: &inbound.Reality{
		HandshakeServer: "www.microsoft.com", HandshakePort: 443, ShortID: "abcd1234", PublicKey: "PUB-KEY",
	}}
}

func cert() inbound.TLS {
	return inbound.TLS{Mode: inbound.TLSCert, CertificatePath: "/c", KeyPath: "/k"}
}

func tunedCert(mut func(*inbound.TLS)) inbound.TLS {
	t := cert()
	mut(&t)
	return t
}

func node(in inbound.Inbound, host string) Node {
	in.Port = 24443
	return Node{Inbound: in, Host: host, Account: Account{Name: "user-7", Credential: user.Credential{UUID: testUUID, Password: testPass}}}
}

// 非 vmess 的链接都是标准 URI：按 scheme、用户信息、主机、query、名称逐项核对，不依赖参数的拼接顺序。
func TestBuildURI(t *testing.T) {
	tests := []struct {
		name     string
		node     Node
		scheme   string
		userinfo string // 解码后的 user[:password]
		host     string // 含端口
		query    map[string]string
	}{
		{
			"vless reality, vision flow",
			node(inbound.Inbound{Name: "VLESS Reality", Protocol: inbound.VLESS, TLS: reality(), Transport: inbound.Transport{Type: inbound.TransportTCP}}, "node.example.com"),
			"vless", testUUID, "node.example.com:24443",
			map[string]string{"encryption": "none", "security": "reality", "sni": "www.microsoft.com", "fp": "chrome", "pbk": "PUB-KEY", "sid": "abcd1234", "flow": "xtls-rprx-vision", "type": "tcp", "headerType": "none"},
		},
		{
			"vless tls over ws, no flow",
			node(inbound.Inbound{Name: "ws", Protocol: inbound.VLESS, TLS: cert(), Transport: inbound.Transport{Type: inbound.TransportWS, Path: "/ray", Host: "cdn.example.com"}}, "node.example.com"),
			"vless", testUUID, "node.example.com:24443",
			map[string]string{"encryption": "none", "security": "tls", "sni": "node.example.com", "type": "ws", "path": "/ray", "host": "cdn.example.com"},
		},
		{
			"vless tls over httpupgrade",
			node(inbound.Inbound{Name: "hu", Protocol: inbound.VLESS, TLS: cert(), Transport: inbound.Transport{Type: inbound.TransportHTTPUpgrade, Path: "/up", Host: "cdn.example.com"}}, "node.example.com"),
			"vless", testUUID, "node.example.com:24443",
			map[string]string{"encryption": "none", "security": "tls", "sni": "node.example.com", "type": "httpupgrade", "path": "/up", "host": "cdn.example.com"},
		},
		{
			"vless tls over httpupgrade without a host writes none",
			node(inbound.Inbound{Name: "hu", Protocol: inbound.VLESS, TLS: cert(), Transport: inbound.Transport{Type: inbound.TransportHTTPUpgrade, Path: "/up"}}, "node.example.com"),
			"vless", testUUID, "node.example.com:24443",
			map[string]string{"encryption": "none", "security": "tls", "sni": "node.example.com", "type": "httpupgrade", "path": "/up"},
		},
		{
			"vless without tls over grpc, IP host has no sni",
			node(inbound.Inbound{Name: "g", Protocol: inbound.VLESS, TLS: inbound.TLS{Mode: inbound.TLSNone}, Transport: inbound.Transport{Type: inbound.TransportGRPC, ServiceName: "svc"}}, "203.0.113.9"),
			"vless", testUUID, "203.0.113.9:24443",
			map[string]string{"encryption": "none", "security": "none", "type": "grpc", "serviceName": "svc", "mode": "gun"},
		},
		{
			"vless tls ipv6 host is bracketed",
			node(inbound.Inbound{Name: "v6", Protocol: inbound.VLESS, TLS: cert(), Transport: inbound.Transport{Type: inbound.TransportTCP}}, "2001:db8::1"),
			"vless", testUUID, "[2001:db8::1]:24443",
			map[string]string{"encryption": "none", "security": "tls", "flow": "xtls-rprx-vision", "type": "tcp", "headerType": "none"},
		},
		{
			"trojan tls, password with reserved characters",
			node(inbound.Inbound{Name: "trojan", Protocol: inbound.Trojan, TLS: cert(), Transport: inbound.Transport{Type: inbound.TransportTCP}}, "node.example.com"),
			"trojan", testPass, "node.example.com:24443",
			map[string]string{"security": "tls", "sni": "node.example.com", "type": "tcp", "headerType": "none"},
		},
		{
			"trojan with a configured sni and alpn, on an IP node",
			node(inbound.Inbound{Name: "t", Protocol: inbound.Trojan, TLS: tunedCert(func(t *inbound.TLS) {
				t.ServerName, t.ALPN = "front.example.com", []string{"h2", "http/1.1"}
			}), Transport: inbound.Transport{Type: inbound.TransportTCP}}, "203.0.113.9"),
			"trojan", testPass, "203.0.113.9:24443",
			map[string]string{"security": "tls", "sni": "front.example.com", "alpn": "h2,http/1.1", "type": "tcp", "headerType": "none"},
		},
		{
			"vless tls capped at 1.2 has no vision flow",
			node(inbound.Inbound{Name: "v", Protocol: inbound.VLESS, TLS: tunedCert(func(t *inbound.TLS) { t.MaxVersion = "1.2" }), Transport: inbound.Transport{Type: inbound.TransportTCP}}, "node.example.com"),
			"vless", testUUID, "node.example.com:24443",
			map[string]string{"encryption": "none", "security": "tls", "sni": "node.example.com", "type": "tcp", "headerType": "none"},
		},
		{
			"tuic with a configured alpn",
			node(inbound.Inbound{Name: "tuic", Protocol: inbound.TUIC, TLS: tunedCert(func(t *inbound.TLS) { t.ALPN = []string{"h3", "h2"} }), Options: inbound.Options{CongestionControl: "bbr"}}, "node.example.com"),
			"tuic", testUUID + ":" + testPass, "node.example.com:24443",
			map[string]string{"sni": "node.example.com", "alpn": "h3,h2", "udp_relay_mode": "native", "congestion_control": "bbr"},
		},
		{
			"hysteria2 with salamander",
			node(inbound.Inbound{Name: "hy2", Protocol: inbound.Hysteria2, TLS: cert(), Options: inbound.Options{ObfsPassword: "obfs-secret"}}, "node.example.com"),
			"hysteria2", testPass, "node.example.com:24443",
			map[string]string{"sni": "node.example.com", "obfs": "salamander", "obfs-password": "obfs-secret"},
		},
		{
			"hysteria2 with port hopping",
			node(inbound.Inbound{Name: "hy2", Protocol: inbound.Hysteria2, TLS: cert(), Options: inbound.Options{PortRange: "20000-30000,40000-40100"}}, "node.example.com"),
			"hysteria2", testPass, "node.example.com:24443",
			map[string]string{"sni": "node.example.com", "mport": "20000-30000,40000-40100"},
		},
		{
			"hysteria2 without obfuscation",
			node(inbound.Inbound{Name: "hy2", Protocol: inbound.Hysteria2, TLS: cert()}, "node.example.com"),
			"hysteria2", testPass, "node.example.com:24443",
			map[string]string{"sni": "node.example.com"},
		},
		{
			"tuic carries uuid and password",
			node(inbound.Inbound{Name: "tuic", Protocol: inbound.TUIC, TLS: cert(), Options: inbound.Options{CongestionControl: "bbr"}}, "node.example.com"),
			"tuic", testUUID + ":" + testPass, "node.example.com:24443",
			map[string]string{"sni": "node.example.com", "alpn": "h3", "udp_relay_mode": "native", "congestion_control": "bbr"},
		},
		{
			"anytls",
			node(inbound.Inbound{Name: "anytls", Protocol: inbound.AnyTLS, TLS: cert()}, "node.example.com"),
			"anytls", testPass, "node.example.com:24443",
			map[string]string{"sni": "node.example.com"},
		},
		{
			"naive logs in with the proxy name, not a uuid",
			node(inbound.Inbound{Name: "naive", Protocol: inbound.Naive, TLS: cert()}, "node.example.com"),
			"naive+https", "user-7:" + testPass, "node.example.com:24443",
			map[string]string{},
		},
		{
			"snell v5 carries psk, userkey and the http obfs",
			node(inbound.Inbound{Name: "snell", Protocol: inbound.Snell, Options: inbound.Options{SnellVersion: 5, PSK: "server-psk-123", ObfsMode: "http"}}, "node.example.com"),
			"snell", "server-psk-123", "node.example.com:24443",
			map[string]string{"version": "5", "userkey": testPass, "obfs": "http"},
		},
		{
			"snell v6 carries the shaping mode unless it is the default",
			node(inbound.Inbound{Name: "snell6", Protocol: inbound.Snell, Options: inbound.Options{SnellVersion: 6, PSK: "server-psk-123", Shaping: "unshaped"}}, "node.example.com"),
			"snell", "server-psk-123", "node.example.com:24443",
			map[string]string{"version": "6", "userkey": testPass, "mode": "unshaped"},
		},
		{
			"snell v6 default shaping adds nothing",
			node(inbound.Inbound{Name: "snell6d", Protocol: inbound.Snell, Options: inbound.Options{SnellVersion: 6, PSK: "server-psk-123", Shaping: "default"}}, "node.example.com"),
			"snell", "server-psk-123", "node.example.com:24443",
			map[string]string{"version": "6", "userkey": testPass},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			link, err := Build(tt.node)
			if err != nil {
				t.Fatal(err)
			}
			u, err := url.Parse(link)
			if err != nil {
				t.Fatalf("%q is not a URL: %v", link, err)
			}
			got := u.User.Username()
			if pw, ok := u.User.Password(); ok {
				got += ":" + pw
			}
			if u.Scheme != tt.scheme || got != tt.userinfo || u.Host != tt.host {
				t.Errorf("%s://%s@%s, want %s://%s@%s", u.Scheme, got, u.Host, tt.scheme, tt.userinfo, tt.host)
			}
			if u.Fragment != tt.node.Inbound.Name {
				t.Errorf("name = %q, want %q", u.Fragment, tt.node.Inbound.Name)
			}
			q := map[string]string{}
			for k, v := range u.Query() {
				q[k] = v[0]
			}
			if len(q) != len(tt.query) {
				t.Errorf("query = %v, want %v", q, tt.query)
			}
			for k, want := range tt.query {
				if q[k] != want {
					t.Errorf("query[%s] = %q, want %q (full: %v)", k, q[k], want, q)
				}
			}
		})
	}
}

// Hysteria 2 与 AnyTLS 的官方规范是 host:port/?query（query 前有斜杠）；其余协议的惯例没有。
func TestBuildPathBeforeQuery(t *testing.T) {
	for p, want := range map[inbound.Protocol]string{inbound.Hysteria2: ":24443/?", inbound.AnyTLS: ":24443/?", inbound.TUIC: ":24443?", inbound.Trojan: ":24443?"} {
		link, err := Build(node(inbound.Inbound{Name: "x", Protocol: p, TLS: cert()}, "node.example.com"))
		if err != nil || !strings.Contains(link, want) {
			t.Errorf("%s: %q does not contain %q (err %v)", p, link, want, err)
		}
	}
}

// 密码里的 @ / : + 必须被转义，否则客户端会把它们当成 URI 的分隔符。
func TestBuildEscapesCredentials(t *testing.T) {
	link, err := Build(node(inbound.Inbound{Name: "t", Protocol: inbound.Trojan, TLS: cert()}, "node.example.com"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(link, "p@ss") || strings.Contains(link, "w:rd") {
		t.Errorf("credentials are not escaped: %s", link)
	}
}

func TestBuildVMess(t *testing.T) {
	tests := []struct {
		name string
		in   inbound.Inbound
		want map[string]string
	}{
		{
			"tcp, no tls",
			inbound.Inbound{Name: "vmess", Protocol: inbound.VMess, TLS: inbound.TLS{Mode: inbound.TLSNone}, Transport: inbound.Transport{Type: inbound.TransportTCP}},
			map[string]string{"net": "tcp", "type": "none", "tls": "", "path": "", "host": "", "sni": ""},
		},
		{
			"ws with tls",
			inbound.Inbound{Name: "vmess", Protocol: inbound.VMess, TLS: cert(), Transport: inbound.Transport{Type: inbound.TransportWS, Path: "/ws", Host: "h.example.com"}},
			map[string]string{"net": "ws", "type": "none", "tls": "tls", "path": "/ws", "host": "h.example.com", "sni": "node.example.com"},
		},
		{
			"httpupgrade with tls",
			inbound.Inbound{Name: "vmess", Protocol: inbound.VMess, TLS: cert(), Transport: inbound.Transport{Type: inbound.TransportHTTPUpgrade, Path: "/up", Host: "h.example.com"}},
			map[string]string{"net": "httpupgrade", "type": "none", "tls": "tls", "path": "/up", "host": "h.example.com", "sni": "node.example.com"},
		},
		{
			"grpc keeps the service name in path",
			inbound.Inbound{Name: "vmess", Protocol: inbound.VMess, TLS: cert(), Transport: inbound.Transport{Type: inbound.TransportGRPC, ServiceName: "svc"}},
			map[string]string{"net": "grpc", "type": "gun", "tls": "tls", "path": "svc", "host": "", "sni": "node.example.com"},
		},
		{
			"a configured sni and alpn",
			inbound.Inbound{Name: "vmess", Protocol: inbound.VMess, TLS: tunedCert(func(t *inbound.TLS) { t.ServerName, t.ALPN = "front.example.com", []string{"h2"} }), Transport: inbound.Transport{Type: inbound.TransportTCP}},
			map[string]string{"net": "tcp", "type": "none", "tls": "tls", "path": "", "host": "", "sni": "front.example.com", "alpn": "h2"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			link, err := Build(node(tt.in, "node.example.com"))
			if err != nil {
				t.Fatal(err)
			}
			raw, ok := strings.CutPrefix(link, "vmess://")
			if !ok {
				t.Fatalf("not a vmess link: %s", link)
			}
			b, err := base64.StdEncoding.DecodeString(raw)
			if err != nil {
				t.Fatal(err)
			}
			var got map[string]string
			if err := json.Unmarshal(b, &got); err != nil {
				t.Fatalf("payload is not a flat JSON object of strings: %v\n%s", err, b)
			}
			base := map[string]string{"v": "2", "ps": "vmess", "add": "node.example.com", "port": "24443", "id": testUUID, "aid": "0", "scy": "auto"}
			for k, v := range tt.want {
				base[k] = v
			}
			if len(got) != len(base) {
				t.Errorf("payload = %v, want %v", got, base)
			}
			for k, want := range base {
				if got[k] != want {
					t.Errorf("%s = %q, want %q (full: %v)", k, got[k], want, got)
				}
			}
		})
	}
}

func TestBuildRejects(t *testing.T) {
	if _, err := Build(node(inbound.Inbound{Name: "x", Protocol: "wireguard"}, "h.example.com")); err == nil {
		t.Error("unknown protocol accepted")
	}
	if _, err := Build(node(inbound.Inbound{Name: "x", Protocol: inbound.AnyTLS, TLS: cert()}, "")); err == nil {
		t.Error("empty host accepted")
	}
}

// 每种支持的协议都有链接格式：加了协议却忘了这一处，这里会报。
func TestEveryProtocolHasALinker(t *testing.T) {
	for _, p := range inbound.Protocols() {
		if _, ok := linkers[p]; !ok {
			t.Errorf("protocol %s has no share link format", p)
		}
	}
}
