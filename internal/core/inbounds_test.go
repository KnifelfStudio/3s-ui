package core

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/store"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

// selfSignedCert 在 dir 里写一对自签证书，供需要 TLS 的入站在真实 sing-box 的 check 里加载。
func selfSignedCert(t *testing.T, dir string) (certPath, keyPath string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "example.com"}, DNSNames: []string{"example.com"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPath, keyPath = filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	return certPath, keyPath
}

// normalized 返回经过 inbound.Normalize 的入站，就像它从数据库里读出来那样。
func normalized(t *testing.T, in inbound.Inbound) inbound.Inbound {
	t.Helper()
	if in.Port == 0 {
		in.Port = 34001
	}
	if in.ID == 0 {
		in.ID = 1
	}
	in.Enabled = true
	if err := inbound.Normalize(&in); err != nil {
		t.Fatalf("Normalize: %v", err)
	}
	return in
}

// tuned 在证书 TLS 上叠加 SNI、ALPN、版本这类调节项。
func tuned(t inbound.TLS, mut func(*inbound.TLS)) inbound.TLS {
	mut(&t)
	return t
}

func certTLS(dir string, t *testing.T) inbound.TLS {
	c, k := selfSignedCert(t, dir)
	return inbound.TLS{Mode: inbound.TLSCert, CertificatePath: c, KeyPath: k}
}

// 每种协议至少一个典型配置；真实 check 与表驱动的结构检查都用这一组。
func protocolSamples(t *testing.T) map[string]inbound.Inbound {
	dir := t.TempDir()
	return map[string]inbound.Inbound{
		"vless reality tcp":                 {Name: "a", Protocol: inbound.VLESS},
		"vless reality grpc":                {Name: "a", Protocol: inbound.VLESS, Transport: inbound.Transport{Type: inbound.TransportGRPC}},
		"vless tls ws":                      {Name: "a", Protocol: inbound.VLESS, TLS: certTLS(dir, t), Transport: inbound.Transport{Type: inbound.TransportWS, Host: "cdn.example.com"}},
		"vless tls httpupgrade":             {Name: "a", Protocol: inbound.VLESS, TLS: certTLS(dir, t), Transport: inbound.Transport{Type: inbound.TransportHTTPUpgrade, Host: "cdn.example.com"}},
		"trojan tls httpupgrade":            {Name: "a", Protocol: inbound.Trojan, TLS: certTLS(dir, t), Transport: inbound.Transport{Type: inbound.TransportHTTPUpgrade}},
		"vless tls multiplex padding":       {Name: "a", Protocol: inbound.VLESS, TLS: certTLS(dir, t), Options: inbound.Options{Multiplex: true, MultiplexPadding: true}},
		"vmess plain multiplex":             {Name: "a", Protocol: inbound.VMess, Options: inbound.Options{Multiplex: true}},
		"trojan tls multiplex":              {Name: "a", Protocol: inbound.Trojan, TLS: certTLS(dir, t), Options: inbound.Options{Multiplex: true}},
		"vless tls grpc":                    {Name: "a", Protocol: inbound.VLESS, TLS: certTLS(dir, t), Transport: inbound.Transport{Type: inbound.TransportGRPC}},
		"vless plain":                       {Name: "a", Protocol: inbound.VLESS, TLS: inbound.TLS{Mode: inbound.TLSNone}},
		"vmess plain":                       {Name: "a", Protocol: inbound.VMess},
		"vmess tls ws":                      {Name: "a", Protocol: inbound.VMess, TLS: certTLS(dir, t), Transport: inbound.Transport{Type: inbound.TransportWS}},
		"trojan tls":                        {Name: "a", Protocol: inbound.Trojan, TLS: certTLS(dir, t)},
		"trojan tls fallback":               {Name: "a", Protocol: inbound.Trojan, TLS: certTLS(dir, t), Options: inbound.Options{Fallback: &inbound.Fallback{Server: "127.0.0.1", Port: 8080}}},
		"trojan tls grpc":                   {Name: "a", Protocol: inbound.Trojan, TLS: certTLS(dir, t), Transport: inbound.Transport{Type: inbound.TransportGRPC}},
		"hysteria2":                         {Name: "a", Protocol: inbound.Hysteria2, TLS: certTLS(dir, t)},
		"hysteria2 advanced":                {Name: "a", Protocol: inbound.Hysteria2, TLS: certTLS(dir, t), Options: inbound.Options{ObfsPassword: "pw", Masquerade: &inbound.Masquerade{Type: "proxy", URL: "https://example.com"}}},
		"hysteria2 bandwidth":               {Name: "a", Protocol: inbound.Hysteria2, TLS: certTLS(dir, t), Options: inbound.Options{UpMbps: 100, DownMbps: 200}},
		"hysteria2 ignore client bandwidth": {Name: "a", Protocol: inbound.Hysteria2, TLS: certTLS(dir, t), Options: inbound.Options{IgnoreClientBandwidth: true}},
		"hysteria2 masquerade file":         {Name: "a", Protocol: inbound.Hysteria2, TLS: certTLS(dir, t), Options: inbound.Options{Masquerade: &inbound.Masquerade{Type: "file", Directory: dir}}},
		"hysteria2 masquerade string":       {Name: "a", Protocol: inbound.Hysteria2, TLS: certTLS(dir, t), Options: inbound.Options{Masquerade: &inbound.Masquerade{Type: "string", StatusCode: 503, Headers: map[string]string{"Content-Type": "text/plain"}, Content: "down"}}},
		"tuic auth timeout":                 {Name: "a", Protocol: inbound.TUIC, TLS: certTLS(dir, t), Options: inbound.Options{AuthTimeout: 10}},
		"trojan tuned tls": {Name: "a", Protocol: inbound.Trojan, TLS: tuned(certTLS(dir, t), func(t *inbound.TLS) {
			t.ServerName, t.ALPN, t.MinVersion, t.MaxVersion = "example.com", []string{"h2", "http/1.1"}, "1.2", "1.3"
			t.CipherSuites = []string{"TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256", "TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256"}
		})},
		"vless tls 1.3 only":        {Name: "a", Protocol: inbound.VLESS, TLS: tuned(certTLS(dir, t), func(t *inbound.TLS) { t.MinVersion = "1.3" })},
		"vless tls capped 1.2":      {Name: "a", Protocol: inbound.VLESS, TLS: tuned(certTLS(dir, t), func(t *inbound.TLS) { t.MaxVersion = "1.2" })},
		"tuic custom alpn":          {Name: "a", Protocol: inbound.TUIC, TLS: tuned(certTLS(dir, t), func(t *inbound.TLS) { t.ALPN = []string{"h3", "h2"} })},
		"trojan listen and sockopt": {Name: "a", Protocol: inbound.Trojan, TLS: certTLS(dir, t), Listener: inbound.Listener{Address: "127.0.0.1", TCPFastOpen: true, MPTCP: true}},
		"hysteria2 listen v6":       {Name: "a", Protocol: inbound.Hysteria2, TLS: certTLS(dir, t), Listener: inbound.Listener{Address: "::1"}},
		"tuic":                      {Name: "a", Protocol: inbound.TUIC, TLS: certTLS(dir, t)},
		"tuic advanced":             {Name: "a", Protocol: inbound.TUIC, TLS: certTLS(dir, t), Options: inbound.Options{CongestionControl: "cubic", ZeroRTT: true}},
		"anytls padding scheme":     {Name: "a", Protocol: inbound.AnyTLS, TLS: certTLS(dir, t), Options: inbound.Options{PaddingScheme: "stop=3\n0=30-30\n1=100-400\n2=400-500,c,500-1000"}},
		"anytls":                    {Name: "a", Protocol: inbound.AnyTLS, TLS: certTLS(dir, t)},
		"naive":                     {Name: "a", Protocol: inbound.Naive, TLS: certTLS(dir, t)},
		"snell":                     {Name: "a", Protocol: inbound.Snell},
		"snell v5 http obfs":        {Name: "a", Protocol: inbound.Snell, Options: inbound.Options{SnellVersion: 5, ObfsMode: "http"}},
		"snell v6 unshaped":         {Name: "a", Protocol: inbound.Snell, Options: inbound.Options{SnellVersion: 6, Shaping: "unshaped"}},
	}
}

// 每种协议生成的配置都必须被真实的 sing-box 接受（没有 sing-box 时跳过，见 realSingBox）。
func TestEveryProtocolPassesRealSingBoxCheck(t *testing.T) {
	bin := realSingBox(t)
	for name, in := range protocolSamples(t) {
		t.Run(name, func(t *testing.T) {
			n := normalized(t, in)
			// 带上真实生成的凭据：用户条目的字段名和值格式也要被 sing-box 接受。
			cred, err := user.NewCredential(n.Protocol)
			if err != nil {
				t.Fatal(err)
			}
			obj, ok := renderInbound(n, []user.Binding{{UserID: 1, InboundID: n.ID, Credential: cred}})
			if !ok {
				t.Fatal("renderInbound: unknown protocol")
			}
			doc := map[string]any{
				"log":       map[string]any{"level": "info"},
				"inbounds":  []any{obj},
				"outbounds": []any{map[string]any{"type": "direct", "tag": "direct"}},
			}
			b, err := json.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(path, b, 0o600); err != nil {
				t.Fatal(err)
			}
			if out, err := exec.Command(bin, "check", "-c", path, "--disable-color").CombinedOutput(); err != nil {
				t.Fatalf("sing-box check rejected the config: %v\n%s\n%s", err, out, b)
			}
		})
	}
}

// 通过 Builder 走完整路径（数据库 → 配置），所有协议放在同一份配置里一起过真实 check。
func TestBuilderWithAllProtocolsPassesRealSingBoxCheck(t *testing.T) {
	bin := realSingBox(t)
	ctx := context.Background()
	db := newBuilderDB(t)
	repo := store.NewInbounds(db)
	port := 34100
	var created []inbound.Inbound
	for _, in := range protocolSamples(t) {
		port++
		in.Port = port
		in = normalized(t, in)
		in.ID = 0
		in.Name = fmt.Sprintf("inbound-%d", port) // 名称唯一
		c, err := repo.Create(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		created = append(created, c)
	}
	// 两个用户绑定到所有入站（一个启用、一个停用），带用户的完整配置一起过 check。
	users := store.NewUsers(db)
	for i, enabled := range []bool{true, false} {
		u, err := users.Create(ctx, user.User{Name: fmt.Sprintf("u%d", i), Enabled: enabled, SubToken: fmt.Sprintf("t%d", i), CreatedAt: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		for _, in := range created {
			c, err := user.NewCredential(in.Protocol)
			if err != nil {
				t.Fatal(err)
			}
			if err := users.Bind(ctx, u.ID, in.ID, c); err != nil {
				t.Fatal(err)
			}
		}
	}
	out, err := Builder{}.Build(ctx, db, Features{})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, out, 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := exec.Command(bin, "check", "-c", path, "--disable-color").CombinedOutput(); err != nil {
		t.Fatalf("sing-box check rejected the built config: %v\n%s", err, b)
	}
}

func TestRenderInbound(t *testing.T) {
	cert := inbound.TLS{Mode: inbound.TLSCert, CertificatePath: "/c.pem", KeyPath: "/k.pem"}
	reality := inbound.TLS{Mode: inbound.TLSReality, Reality: &inbound.Reality{
		HandshakeServer: "www.microsoft.com", HandshakePort: 443, ShortID: "ab12", PrivateKey: "GDUCiluUy3NJJHqjwjtmXf99Y3dhXIX0oYL50st3L1A",
	}}
	base := func(typ string, port int) map[string]any {
		return map[string]any{"type": typ, "tag": "in-7", "listen": "::", "listen_port": port, "users": []any{}}
	}
	with := func(m map[string]any, kv ...any) map[string]any {
		for i := 0; i < len(kv); i += 2 {
			m[kv[i].(string)] = kv[i+1]
		}
		return m
	}
	certJSON := map[string]any{"enabled": true, "certificate_path": "/c.pem", "key_path": "/k.pem"}

	tests := []struct {
		name string
		in   inbound.Inbound
		want map[string]any
	}{
		{
			"vless reality",
			inbound.Inbound{Protocol: inbound.VLESS, Port: 1001, TLS: reality, Transport: inbound.Transport{Type: inbound.TransportTCP}},
			with(base("vless", 1001), "tls", map[string]any{
				"enabled": true, "server_name": "www.microsoft.com",
				"reality": map[string]any{
					"enabled": true, "handshake": map[string]any{"server": "www.microsoft.com", "server_port": 443},
					"private_key": "GDUCiluUy3NJJHqjwjtmXf99Y3dhXIX0oYL50st3L1A", "short_id": []any{"ab12"},
				},
			}),
		},
		{
			"vless tls ws with host",
			inbound.Inbound{Protocol: inbound.VLESS, Port: 1002, TLS: cert, Transport: inbound.Transport{Type: inbound.TransportWS, Path: "/p", Host: "h.example.com"}},
			with(base("vless", 1002), "tls", certJSON, "transport", map[string]any{"type": "ws", "path": "/p", "headers": map[string]any{"Host": "h.example.com"}}),
		},
		{
			"vless tls httpupgrade puts the host in its own field",
			inbound.Inbound{Protocol: inbound.VLESS, Port: 1002, TLS: cert, Transport: inbound.Transport{Type: inbound.TransportHTTPUpgrade, Path: "/p", Host: "h.example.com"}},
			with(base("vless", 1002), "tls", certJSON, "transport", map[string]any{"type": "httpupgrade", "path": "/p", "host": "h.example.com"}),
		},
		{
			"vless tls httpupgrade without host omits it",
			inbound.Inbound{Protocol: inbound.VLESS, Port: 1002, TLS: cert, Transport: inbound.Transport{Type: inbound.TransportHTTPUpgrade, Path: "/p"}},
			with(base("vless", 1002), "tls", certJSON, "transport", map[string]any{"type": "httpupgrade", "path": "/p"}),
		},
		{
			"vmess multiplex",
			inbound.Inbound{Protocol: inbound.VMess, Port: 1006, TLS: inbound.TLS{Mode: inbound.TLSNone}, Transport: inbound.Transport{Type: inbound.TransportTCP}, Options: inbound.Options{Multiplex: true}},
			with(base("vmess", 1006), "multiplex", map[string]any{"enabled": true}),
		},
		{
			"trojan multiplex with padding",
			inbound.Inbound{Protocol: inbound.Trojan, Port: 1007, TLS: cert, Transport: inbound.Transport{Type: inbound.TransportTCP}, Options: inbound.Options{Multiplex: true, MultiplexPadding: true}},
			with(base("trojan", 1007), "tls", certJSON, "multiplex", map[string]any{"enabled": true, "padding": true}),
		},
		{
			"trojan fallback",
			inbound.Inbound{Protocol: inbound.Trojan, Port: 1008, TLS: cert, Transport: inbound.Transport{Type: inbound.TransportTCP}, Options: inbound.Options{Fallback: &inbound.Fallback{Server: "127.0.0.1", Port: 8080}}},
			with(base("trojan", 1008), "tls", certJSON, "fallback", map[string]any{"server": "127.0.0.1", "server_port": 8080}),
		},
		{
			"vmess plain tcp has neither tls nor transport",
			inbound.Inbound{Protocol: inbound.VMess, Port: 1003, TLS: inbound.TLS{Mode: inbound.TLSNone}, Transport: inbound.Transport{Type: inbound.TransportTCP}},
			base("vmess", 1003),
		},
		{
			"trojan tls grpc",
			inbound.Inbound{Protocol: inbound.Trojan, Port: 1004, TLS: cert, Transport: inbound.Transport{Type: inbound.TransportGRPC, ServiceName: "svc"}},
			with(base("trojan", 1004), "tls", certJSON, "transport", map[string]any{"type": "grpc", "service_name": "svc"}),
		},
		{
			"hysteria2 with obfs and masquerade",
			inbound.Inbound{Protocol: inbound.Hysteria2, Port: 1005, TLS: cert, Options: inbound.Options{ObfsPassword: "pw", Masquerade: &inbound.Masquerade{Type: "proxy", URL: "https://a.example", RewriteHost: true}}},
			with(base("hysteria2", 1005), "tls", certJSON, "obfs", map[string]any{"type": "salamander", "password": "pw"},
				"masquerade", map[string]any{"type": "proxy", "url": "https://a.example", "rewrite_host": true}),
		},
		{
			"hysteria2 masquerade file",
			inbound.Inbound{Protocol: inbound.Hysteria2, Port: 1014, TLS: cert, Options: inbound.Options{Masquerade: &inbound.Masquerade{Type: "file", Directory: "/srv/www"}}},
			with(base("hysteria2", 1014), "tls", certJSON, "masquerade", map[string]any{"type": "file", "directory": "/srv/www"}),
		},
		{
			"hysteria2 masquerade string",
			inbound.Inbound{Protocol: inbound.Hysteria2, Port: 1015, TLS: cert, Options: inbound.Options{Masquerade: &inbound.Masquerade{Type: "string", StatusCode: 503, Headers: map[string]string{"X-A": "b"}, Content: "down"}}},
			with(base("hysteria2", 1015), "tls", certJSON, "masquerade",
				map[string]any{"type": "string", "status_code": 503, "headers": map[string]any{"X-A": "b"}, "content": "down"}),
		},
		{
			"hysteria2 bandwidth",
			inbound.Inbound{Protocol: inbound.Hysteria2, Port: 1016, TLS: cert, Options: inbound.Options{UpMbps: 100, DownMbps: 200}},
			with(base("hysteria2", 1016), "tls", certJSON, "up_mbps", 100, "down_mbps", 200),
		},
		{
			"hysteria2 ignore client bandwidth",
			inbound.Inbound{Protocol: inbound.Hysteria2, Port: 1017, TLS: cert, Options: inbound.Options{IgnoreClientBandwidth: true}},
			with(base("hysteria2", 1017), "tls", certJSON, "ignore_client_bandwidth", true),
		},
		{
			"tuic auth timeout is written in seconds",
			inbound.Inbound{Protocol: inbound.TUIC, Port: 1018, TLS: cert, Options: inbound.Options{CongestionControl: "bbr", AuthTimeout: 10}},
			with(base("tuic", 1018), "tls", map[string]any{"enabled": true, "certificate_path": "/c.pem", "key_path": "/k.pem", "alpn": []string{"h3"}},
				"congestion_control", "bbr", "auth_timeout", "10s"),
		},
		{
			"trojan with tuned tls writes versions, suites and alpn but not the server name",
			inbound.Inbound{Protocol: inbound.Trojan, Port: 1019, TLS: inbound.TLS{
				Mode: inbound.TLSCert, CertificatePath: "/c.pem", KeyPath: "/k.pem", ServerName: "example.com",
				ALPN: []string{"h2"}, MinVersion: "1.2", MaxVersion: "1.3", CipherSuites: []string{"TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256"},
			}},
			with(base("trojan", 1019), "tls", map[string]any{
				"enabled": true, "certificate_path": "/c.pem", "key_path": "/k.pem", "alpn": []string{"h2"},
				"min_version": "1.2", "max_version": "1.3", "cipher_suites": []string{"TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256"},
			}),
		},
		{
			"listen address and sockopt",
			inbound.Inbound{Protocol: inbound.VMess, Port: 1020, TLS: inbound.TLS{Mode: inbound.TLSNone}, Listener: inbound.Listener{Address: "127.0.0.1", TCPFastOpen: true, MPTCP: true}},
			with(base("vmess", 1020), "listen", "127.0.0.1", "tcp_fast_open", true, "tcp_multi_path", true),
		},
		{
			"hysteria2 without options",
			inbound.Inbound{Protocol: inbound.Hysteria2, Port: 1006, TLS: cert},
			with(base("hysteria2", 1006), "tls", certJSON),
		},
		{
			"tuic with zero rtt",
			inbound.Inbound{Protocol: inbound.TUIC, Port: 1007, TLS: cert, Options: inbound.Options{CongestionControl: "bbr", ZeroRTT: true}},
			// TUIC 的服务端没有缺省 ALPN，写明 h3（见 Inbound.ALPN）；Hysteria2 用缺省，不写。
			with(base("tuic", 1007), "tls", map[string]any{"enabled": true, "certificate_path": "/c.pem", "key_path": "/k.pem", "alpn": []string{"h3"}},
				"congestion_control", "bbr", "zero_rtt_handshake", true),
		},
		{
			"anytls padding scheme is one list entry per line",
			inbound.Inbound{Protocol: inbound.AnyTLS, Port: 1009, TLS: cert, Options: inbound.Options{PaddingScheme: "stop=2\n0=30-30\n1=100-400"}},
			with(base("anytls", 1009), "tls", certJSON, "padding_scheme", []any{"stop=2", "0=30-30", "1=100-400"}),
		},
		{
			"anytls",
			inbound.Inbound{Protocol: inbound.AnyTLS, Port: 1008, TLS: cert},
			with(base("anytls", 1008), "tls", certJSON),
		},
		{
			"naive",
			inbound.Inbound{Protocol: inbound.Naive, Port: 1009, TLS: cert},
			with(base("naive", 1009), "tls", certJSON),
		},
		{
			"snell v5 without obfs writes only version and psk",
			inbound.Inbound{Protocol: inbound.Snell, Port: 1010, Options: inbound.Options{SnellVersion: 5, PSK: "psk-psk-psk-1", ObfsMode: "none"}},
			with(base("snell", 1010), "version", 5, "psk", "psk-psk-psk-1"),
		},
		{
			"snell v5 with http obfs",
			inbound.Inbound{Protocol: inbound.Snell, Port: 1011, Options: inbound.Options{SnellVersion: 5, PSK: "psk-psk-psk-1", ObfsMode: "http"}},
			with(base("snell", 1011), "version", 5, "psk", "psk-psk-psk-1", "obfs_mode", "http"),
		},
		{
			"snell v6 default shaping is left out",
			inbound.Inbound{Protocol: inbound.Snell, Port: 1012, Options: inbound.Options{SnellVersion: 6, PSK: "psk-psk-psk-1", Shaping: "default"}},
			with(base("snell", 1012), "version", 6, "psk", "psk-psk-psk-1"),
		},
		{
			"snell v6 with unshaped traffic",
			inbound.Inbound{Protocol: inbound.Snell, Port: 1013, Options: inbound.Options{SnellVersion: 6, PSK: "psk-psk-psk-1", Shaping: "unshaped"}},
			with(base("snell", 1013), "version", 6, "psk", "psk-psk-psk-1", "mode", "unshaped"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.in.ID = 7
			got, ok := renderInbound(tt.in, nil)
			if !ok {
				t.Fatal("renderInbound: unknown protocol")
			}
			// 经 JSON 往返再比较，与真正写进配置的形状一致（[]string 与 []any 等差异就不存在了）。
			var norm map[string]any
			b, _ := json.Marshal(got)
			_ = json.Unmarshal(b, &norm)
			var wantNorm map[string]any
			b, _ = json.Marshal(tt.want)
			_ = json.Unmarshal(b, &wantNorm)
			if !reflect.DeepEqual(norm, wantNorm) {
				t.Errorf("got  %s\nwant %s", mustJSON(got), mustJSON(tt.want))
			}
		})
	}
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

// 新增协议时漏了 inboundKinds 里的记录，要在这里而不是在用户创建入站时才发现。
func TestEveryProtocolHasAKind(t *testing.T) {
	for _, p := range inbound.Protocols() {
		if _, ok := inboundKinds[p]; !ok {
			t.Errorf("protocol %q has no entry in inboundKinds", p)
		}
	}
	if len(inboundKinds) != len(inbound.Protocols()) {
		t.Errorf("inboundKinds has %d entries for %d protocols", len(inboundKinds), len(inbound.Protocols()))
	}
}

func TestBuilderInbounds(t *testing.T) {
	ctx := context.Background()
	db := newBuilderDB(t)
	repo := store.NewInbounds(db)
	add := func(name string, p inbound.Protocol, port int, enabled bool) inbound.Inbound {
		in := inbound.Inbound{Name: name, Protocol: p, Port: port, ID: 1}
		if p == inbound.Naive {
			in.TLS = inbound.TLS{Mode: inbound.TLSCert, CertificatePath: "/c.pem", KeyPath: "/k.pem"}
		}
		in = normalized(t, in)
		in.ID, in.Enabled = 0, enabled
		created, err := repo.Create(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		return created
	}
	first := add("first", inbound.VLESS, 20001, true)
	add("off", inbound.VMess, 20002, false)
	add("naive", inbound.Naive, 20003, true)
	add("snell", inbound.Snell, 20005, true)
	third := add("third", inbound.VMess, 20004, true)

	out, err := Builder{}.Build(ctx, db, Features{})
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Inbounds []map[string]any `json:"inbounds"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	var tags []any
	for _, ib := range doc.Inbounds {
		tags = append(tags, ib["tag"])
	}
	want := []any{inboundTag(first.ID), inboundTag(third.ID)}
	if !reflect.DeepEqual(tags, want) {
		t.Errorf("inbound tags = %v, want %v: only enabled inbounds, in id order, and no Naive or Snell without users", tags, want)
	}

	again, _ := Builder{}.Build(ctx, db, Features{})
	if string(again) != string(out) {
		t.Error("Build is not deterministic")
	}
}

// Builder 读的是调用方给它的事务：未提交的改动必须可见，回滚之后必须不可见（Apply 依赖这一点）。
func TestBuilderSeesUncommittedInbounds(t *testing.T) {
	ctx := context.Background()
	db := newBuilderDB(t)
	var inTx []byte
	errRollback := context.Canceled
	err := db.WithTx(ctx, func(q store.Querier) error {
		in := normalized(t, inbound.Inbound{Name: "tx", Protocol: inbound.VMess, Port: 20010})
		in.ID = 0
		if _, err := store.NewInbounds(q).Create(ctx, in); err != nil {
			return err
		}
		var err error
		inTx, err = Builder{}.Build(ctx, q, Features{})
		if err != nil {
			return err
		}
		return errRollback
	})
	if err != errRollback {
		t.Fatalf("WithTx = %v", err)
	}
	if !json.Valid(inTx) || !strings.Contains(string(inTx), `"listen_port": 20010`) {
		t.Errorf("Builder did not see the uncommitted inbound:\n%s", inTx)
	}
	after, err := Builder{}.Build(ctx, db, Features{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(after), "20010") {
		t.Errorf("rolled-back inbound is still in the config:\n%s", after)
	}
}
