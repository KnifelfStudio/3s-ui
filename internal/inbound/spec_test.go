package inbound

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

// withCert 给入站补上证书路径，让需要证书的协议能通过规范化。
func withCert(in Inbound) Inbound {
	in.TLS = TLS{Mode: TLSCert, CertificatePath: "/certs/fullchain.pem", KeyPath: "/certs/key.pem"}
	return in
}

func TestNormalize(t *testing.T) {
	tests := []struct {
		name    string
		in      Inbound
		wantErr string // 非空：错误信息应包含它
		check   func(t *testing.T, got Inbound)
	}{
		{
			name: "vless with only a name gets Reality, keys and tcp",
			in:   Inbound{Name: "main", Protocol: VLESS, Port: 23456},
			check: func(t *testing.T, got Inbound) {
				r := got.TLS.Reality
				if got.TLS.Mode != TLSReality || r == nil {
					t.Fatalf("TLS = %+v, want Reality", got.TLS)
				}
				if r.HandshakeServer != defaultRealityServer || r.HandshakePort != 443 {
					t.Errorf("handshake = %s:%d", r.HandshakeServer, r.HandshakePort)
				}
				if len(r.ShortID) != 16 {
					t.Errorf("short id %q, want 16 hex chars", r.ShortID)
				}
				pub, err := realityPublicKey(r.PrivateKey)
				if err != nil || pub != r.PublicKey {
					t.Errorf("public key %q does not match private key (derived %q, err %v)", r.PublicKey, pub, err)
				}
				if got.Transport.Type != TransportTCP {
					t.Errorf("transport = %q, want tcp", got.Transport.Type)
				}
			},
		},
		{
			name: "vmess with only a name is plain tcp",
			in:   Inbound{Name: "m", Protocol: VMess, Port: 23457},
			check: func(t *testing.T, got Inbound) {
				if got.TLS.Mode != TLSNone || got.Transport.Type != TransportTCP {
					t.Errorf("got %+v / %+v", got.TLS, got.Transport)
				}
			},
		},
		{
			name: "node address is trimmed",
			in:   Inbound{Name: "m", Protocol: VMess, Port: 23457, NodeAddress: " node.example.com "},
			check: func(t *testing.T, got Inbound) {
				if got.NodeAddress != "node.example.com" {
					t.Errorf("NodeAddress = %q", got.NodeAddress)
				}
			},
		},
		{
			name: "node address may be an IPv6 address",
			in:   Inbound{Name: "m", Protocol: VMess, Port: 23457, NodeAddress: "2001:db8::1"},
			check: func(t *testing.T, got Inbound) {
				if got.NodeAddress != "2001:db8::1" {
					t.Errorf("NodeAddress = %q", got.NodeAddress)
				}
			},
		},
		{
			name:    "node address with a port is rejected",
			in:      Inbound{Name: "m", Protocol: VMess, Port: 23457, NodeAddress: "node.example.com:8443"},
			wantErr: "node_address",
		},
		{
			name:    "node address with a scheme is rejected",
			in:      Inbound{Name: "m", Protocol: VMess, Port: 23457, NodeAddress: "https://node.example.com"},
			wantErr: "node_address",
		},
		{
			name:    "trojan defaults to TLS and therefore needs a certificate",
			in:      Inbound{Name: "t", Protocol: Trojan, Port: 23458},
			wantErr: "certificate",
		},
		{
			name: "trojan with certificate",
			in:   withCert(Inbound{Name: "t", Protocol: Trojan, Port: 23458}),
			check: func(t *testing.T, got Inbound) {
				if got.TLS.Mode != TLSCert || got.TLS.Reality != nil {
					t.Errorf("TLS = %+v", got.TLS)
				}
			},
		},
		{
			name:    "certificate paths must be absolute",
			in:      Inbound{Name: "t", Protocol: Trojan, Port: 1234, TLS: TLS{Mode: TLSCert, CertificatePath: "c.pem", KeyPath: "/k.pem"}},
			wantErr: "absolute",
		},
		{
			name:    "vmess cannot use Reality",
			in:      Inbound{Name: "m", Protocol: VMess, Port: 1234, TLS: TLS{Mode: TLSReality}},
			wantErr: "reality",
		},
		{
			name:    "hysteria2 cannot turn TLS off",
			in:      Inbound{Name: "h", Protocol: Hysteria2, Port: 1234, TLS: TLS{Mode: TLSNone}},
			wantErr: "tls mode",
		},
		{
			name:    "reality does not run over websocket",
			in:      Inbound{Name: "v", Protocol: VLESS, Port: 1234, Transport: Transport{Type: TransportWS}},
			wantErr: "reality",
		},
		{
			name: "reality over grpc is fine and gets a service name",
			in:   Inbound{Name: "v", Protocol: VLESS, Port: 1234, Transport: Transport{Type: TransportGRPC}},
			check: func(t *testing.T, got Inbound) {
				if got.Transport.ServiceName == "" {
					t.Error("grpc service name not defaulted")
				}
			},
		},
		{
			name: "vless TLS over websocket gets a random path",
			in:   withCert(Inbound{Name: "v", Protocol: VLESS, Port: 1234, Transport: Transport{Type: TransportWS}}),
			check: func(t *testing.T, got Inbound) {
				if !strings.HasPrefix(got.Transport.Path, "/") || len(got.Transport.Path) < 5 {
					t.Errorf("path = %q", got.Transport.Path)
				}
			},
		},
		{
			name:    "websocket path must start with a slash",
			in:      withCert(Inbound{Name: "v", Protocol: VLESS, Port: 1234, Transport: Transport{Type: TransportWS, Path: "x"}}),
			wantErr: "path",
		},
		{
			name:    "reality does not run over httpupgrade",
			in:      Inbound{Name: "v", Protocol: VLESS, Port: 1234, Transport: Transport{Type: TransportHTTPUpgrade}},
			wantErr: "reality",
		},
		{
			name: "vless TLS over httpupgrade gets a random path",
			in:   withCert(Inbound{Name: "v", Protocol: VLESS, Port: 1234, Transport: Transport{Type: TransportHTTPUpgrade}}),
			check: func(t *testing.T, got Inbound) {
				if !strings.HasPrefix(got.Transport.Path, "/") || len(got.Transport.Path) < 5 {
					t.Errorf("path = %q", got.Transport.Path)
				}
			},
		},
		{
			name:    "httpupgrade path must start with a slash",
			in:      withCert(Inbound{Name: "v", Protocol: VLESS, Port: 1234, Transport: Transport{Type: TransportHTTPUpgrade, Path: "x"}}),
			wantErr: "path",
		},
		{
			name: "switching from httpupgrade to grpc drops path and host",
			in:   withCert(Inbound{Name: "v", Protocol: VLESS, Port: 1234, Transport: Transport{Type: TransportGRPC, Path: "/p", Host: "h.example.com"}}),
			check: func(t *testing.T, got Inbound) {
				if got.Transport.Path != "" || got.Transport.Host != "" {
					t.Errorf("transport = %+v, want no path or host", got.Transport)
				}
			},
		},
		{
			name:    "quic protocols have no httpupgrade either",
			in:      withCert(Inbound{Name: "h", Protocol: Hysteria2, Port: 1234, Transport: Transport{Type: TransportHTTPUpgrade}}),
			wantErr: "transport",
		},
		{
			name: "vless multiplex keeps its padding",
			in:   withCert(Inbound{Name: "v", Protocol: VLESS, Port: 1234, Options: Options{Multiplex: true, MultiplexPadding: true}}),
			check: func(t *testing.T, got Inbound) {
				if !got.Options.Multiplex || !got.Options.MultiplexPadding {
					t.Errorf("options = %+v", got.Options)
				}
			},
		},
		{
			name: "multiplex padding without multiplex is dropped",
			in:   withCert(Inbound{Name: "t", Protocol: Trojan, Port: 1234, Options: Options{MultiplexPadding: true}}),
			check: func(t *testing.T, got Inbound) {
				if got.Options != (Options{}) {
					t.Errorf("options = %+v, want empty", got.Options)
				}
			},
		},
		{
			name: "protocols without multiplex drop it",
			in:   withCert(Inbound{Name: "h", Protocol: Hysteria2, Port: 1234, Options: Options{Multiplex: true, MultiplexPadding: true, ObfsPassword: "pw"}}),
			check: func(t *testing.T, got Inbound) {
				if got.Options.Multiplex || got.Options.MultiplexPadding || got.Options.ObfsPassword != "pw" {
					t.Errorf("options = %+v", got.Options)
				}
			},
		},
		{
			name: "trojan fallback is trimmed and kept on tcp",
			in:   withCert(Inbound{Name: "t", Protocol: Trojan, Port: 1234, Options: Options{Fallback: &Fallback{Server: " 127.0.0.1 ", Port: 8080}}}),
			check: func(t *testing.T, got Inbound) {
				if f := got.Options.Fallback; f == nil || f.Server != "127.0.0.1" || f.Port != 8080 {
					t.Errorf("fallback = %+v", f)
				}
			},
		},
		{
			name: "an empty fallback means none",
			in:   withCert(Inbound{Name: "t", Protocol: Trojan, Port: 1234, Options: Options{Fallback: &Fallback{}}}),
			check: func(t *testing.T, got Inbound) {
				if got.Options.Fallback != nil {
					t.Errorf("fallback = %+v, want nil", got.Options.Fallback)
				}
			},
		},
		{
			name:    "fallback needs a valid host",
			in:      withCert(Inbound{Name: "t", Protocol: Trojan, Port: 1234, Options: Options{Fallback: &Fallback{Server: "http://x", Port: 8080}}}),
			wantErr: "fallback",
		},
		{
			name:    "fallback needs a port",
			in:      withCert(Inbound{Name: "t", Protocol: Trojan, Port: 1234, Options: Options{Fallback: &Fallback{Server: "127.0.0.1"}}}),
			wantErr: "fallback",
		},
		{
			name:    "fallback port must be in range",
			in:      withCert(Inbound{Name: "t", Protocol: Trojan, Port: 1234, Options: Options{Fallback: &Fallback{Server: "127.0.0.1", Port: 70000}}}),
			wantErr: "fallback",
		},
		{
			// sing-box 的 check 放行这个组合，但探测请求拿不到回应（实测），所以只在纯 TCP 下保留。
			name: "fallback is dropped over websocket",
			in:   withCert(Inbound{Name: "t", Protocol: Trojan, Port: 1234, Transport: Transport{Type: TransportWS}, Options: Options{Fallback: &Fallback{Server: "127.0.0.1", Port: 8080}}}),
			check: func(t *testing.T, got Inbound) {
				if got.Options.Fallback != nil {
					t.Errorf("fallback = %+v, want nil", got.Options.Fallback)
				}
			},
		},
		{
			name: "only trojan has a fallback",
			in:   withCert(Inbound{Name: "v", Protocol: VMess, Port: 1234, Options: Options{Fallback: &Fallback{Server: "127.0.0.1", Port: 8080}}}),
			check: func(t *testing.T, got Inbound) {
				if got.Options.Fallback != nil {
					t.Errorf("fallback = %+v, want nil", got.Options.Fallback)
				}
			},
		},
		{
			name:    "quic protocols have no transport layer",
			in:      withCert(Inbound{Name: "h", Protocol: Hysteria2, Port: 1234, Transport: Transport{Type: TransportWS}}),
			wantErr: "transport",
		},
		{
			name: "hysteria2 with certificate, transport left empty",
			in:   withCert(Inbound{Name: "h", Protocol: Hysteria2, Port: 1234, Options: Options{ObfsPassword: "pw", Masquerade: &Masquerade{Type: "proxy", URL: "https://example.com"}}}),
			check: func(t *testing.T, got Inbound) {
				if got.Transport != (Transport{}) {
					t.Errorf("transport = %+v, want empty", got.Transport)
				}
				if got.Options.ObfsPassword != "pw" {
					t.Errorf("options = %+v", got.Options)
				}
			},
		},
		{
			name:    "masquerade proxy must be http(s)",
			in:      withCert(Inbound{Name: "h", Protocol: Hysteria2, Port: 1234, Options: Options{Masquerade: &Masquerade{Type: "proxy", URL: "file:///etc"}}}),
			wantErr: "masquerade",
		},
		{
			name: "tuic defaults to bbr",
			in:   withCert(Inbound{Name: "u", Protocol: TUIC, Port: 1234}),
			check: func(t *testing.T, got Inbound) {
				if got.Options.CongestionControl != "bbr" {
					t.Errorf("congestion control = %q", got.Options.CongestionControl)
				}
			},
		},
		{
			name:    "tuic rejects unknown congestion control",
			in:      withCert(Inbound{Name: "u", Protocol: TUIC, Port: 1234, Options: Options{CongestionControl: "reno"}}),
			wantErr: "congestion",
		},
		{
			name: "snell with only a name gets version 5, no obfs and a generated psk",
			in:   Inbound{Name: "s", Protocol: Snell, Port: 1234},
			check: func(t *testing.T, got Inbound) {
				o := got.Options
				if o.SnellVersion != 5 || o.ObfsMode != "none" || o.Shaping != "" || !snellPSKRe.MatchString(o.PSK) {
					t.Errorf("options = %+v", o)
				}
				if got.TLS.Mode != TLSNone || got.Transport != (Transport{}) {
					t.Errorf("snell has no TLS or transport, got %+v / %+v", got.TLS, got.Transport)
				}
			},
		},
		{
			name: "snell version 6 drops obfs and defaults the shaping",
			in:   Inbound{Name: "s", Protocol: Snell, Port: 1234, Options: Options{SnellVersion: 6, ObfsMode: "http", PSK: "a-long-enough-psk"}},
			check: func(t *testing.T, got Inbound) {
				o := got.Options
				if o.ObfsMode != "" || o.Shaping != "default" || o.PSK != "a-long-enough-psk" {
					t.Errorf("options = %+v", o)
				}
			},
		},
		{
			name: "snell version 5 drops the v6 shaping",
			in:   Inbound{Name: "s", Protocol: Snell, Port: 1234, Options: Options{SnellVersion: 5, ObfsMode: "http", Shaping: "unshaped"}},
			check: func(t *testing.T, got Inbound) {
				if got.Options.Shaping != "" || got.Options.ObfsMode != "http" {
					t.Errorf("options = %+v", got.Options)
				}
			},
		},
		{name: "snell rejects an unknown version", in: Inbound{Name: "s", Protocol: Snell, Port: 1234, Options: Options{SnellVersion: 4}}, wantErr: "version"},
		{name: "snell rejects tls obfs", in: Inbound{Name: "s", Protocol: Snell, Port: 1234, Options: Options{ObfsMode: "tls"}}, wantErr: "obfs"},
		{name: "snell rejects an unknown shaping", in: Inbound{Name: "s", Protocol: Snell, Port: 1234, Options: Options{SnellVersion: 6, Shaping: "fast"}}, wantErr: "shaping"},
		{name: "snell rejects a short psk", in: Inbound{Name: "s", Protocol: Snell, Port: 1234, Options: Options{PSK: "short"}}, wantErr: "psk"},
		{name: "snell rejects a psk with a space", in: Inbound{Name: "s", Protocol: Snell, Port: 1234, Options: Options{PSK: "has a space in it"}}, wantErr: "psk"},
		{name: "snell cannot use TLS", in: Inbound{Name: "s", Protocol: Snell, Port: 1234, TLS: TLS{Mode: TLSCert, CertID: 1}}, wantErr: "tls mode"},
		{
			name: "options that do not belong to the protocol are cleared",
			in:   Inbound{Name: "v", Protocol: VLESS, Port: 1234, Options: Options{ObfsPassword: "x", ZeroRTT: true}},
			check: func(t *testing.T, got Inbound) {
				if got.Options != (Options{}) {
					t.Errorf("options = %+v, want empty", got.Options)
				}
			},
		},
		{
			name: "TLS fields that do not belong to the mode are cleared",
			in:   Inbound{Name: "m", Protocol: VMess, Port: 1234, TLS: TLS{Mode: TLSNone, CertificatePath: "/a", KeyPath: "/b"}},
			check: func(t *testing.T, got Inbound) {
				if !reflect.DeepEqual(got.TLS, TLS{Mode: TLSNone}) {
					t.Errorf("TLS = %+v", got.TLS)
				}
			},
		},
		{
			name: "supplied Reality private key is kept and the public key derived",
			in: Inbound{Name: "v", Protocol: VLESS, Port: 1234, TLS: TLS{Mode: TLSReality, Reality: &Reality{
				PrivateKey: "GDUCiluUy3NJJHqjwjtmXf99Y3dhXIX0oYL50st3L1A", PublicKey: "ignored", ShortID: "ab12", HandshakeServer: "dl.google.com", HandshakePort: 8443,
			}}},
			check: func(t *testing.T, got Inbound) {
				r := got.TLS.Reality
				if r.PrivateKey != "GDUCiluUy3NJJHqjwjtmXf99Y3dhXIX0oYL50st3L1A" || r.PublicKey != "LM-TBwrLsWrfEfw47pbEWM_Aur0Klkb3yP-vjf4__HY" {
					t.Errorf("keys = %q / %q", r.PrivateKey, r.PublicKey)
				}
				if r.ShortID != "ab12" || r.HandshakeServer != "dl.google.com" || r.HandshakePort != 8443 {
					t.Errorf("reality = %+v", r)
				}
			},
		},
		{
			name:    "Reality private key must be a valid X25519 key",
			in:      Inbound{Name: "v", Protocol: VLESS, Port: 1234, TLS: TLS{Mode: TLSReality, Reality: &Reality{PrivateKey: "nope"}}},
			wantErr: "private key",
		},
		{
			name:    "Reality short id must be even-length hex of at most 16 chars",
			in:      Inbound{Name: "v", Protocol: VLESS, Port: 1234, TLS: TLS{Mode: TLSReality, Reality: &Reality{ShortID: "xyz"}}},
			wantErr: "short id",
		},
		{
			name:    "Reality handshake server must be a bare host name",
			in:      Inbound{Name: "v", Protocol: VLESS, Port: 1234, TLS: TLS{Mode: TLSReality, Reality: &Reality{HandshakeServer: "https://a.com/x"}}},
			wantErr: "handshake server",
		},
		{name: "empty name", in: Inbound{Protocol: VLESS, Port: 1234}, wantErr: "name"},
		{name: "blank name", in: Inbound{Name: "   ", Protocol: VLESS, Port: 1234}, wantErr: "name"},
		{name: "name too long", in: Inbound{Name: strings.Repeat("长", 65), Protocol: VLESS, Port: 1234}, wantErr: "name"},
		{name: "unknown protocol", in: Inbound{Name: "x", Protocol: "shadowsocks", Port: 1234}, wantErr: "protocol"},
		{name: "port zero", in: Inbound{Name: "x", Protocol: VLESS, Port: 0}, wantErr: "port"},
		{name: "port too large", in: Inbound{Name: "x", Protocol: VLESS, Port: 65536}, wantErr: "port"},
		{name: "port 80 is reserved", in: Inbound{Name: "x", Protocol: VLESS, Port: 80}, wantErr: "port"},
		{name: "port 443 is reserved", in: Inbound{Name: "x", Protocol: VLESS, Port: 443}, wantErr: "port"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.in
			err := Normalize(&got)
			if tt.wantErr != "" {
				var ie *InputError
				if !errors.As(err, &ie) {
					t.Fatalf("err = %v, want *InputError", err)
				}
				if !strings.Contains(strings.ToLower(err.Error()), tt.wantErr) {
					t.Fatalf("err = %q, want it to mention %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Normalize: %v", err)
			}
			if tt.check != nil {
				tt.check(t, got)
			}
		})
	}
}

// 证书模式下"面板证书"与"手填路径"二选一；别的模式里两者都被清掉，前端切换模式时不必逐个字段清理。
func TestNormalizeCertSource(t *testing.T) {
	tests := []struct {
		name    string
		tls     TLS
		proto   Protocol
		want    TLS    // wantErr 为空时比较
		wantErr string // 非空：错误信息应包含它
	}{
		{name: "panel certificate", proto: Trojan, tls: TLS{Mode: TLSCert, CertID: 3}, want: TLS{Mode: TLSCert, CertID: 3}},
		{name: "manual paths", proto: Hysteria2, tls: TLS{Mode: TLSCert, CertificatePath: "/c.pem", KeyPath: "/k.pem"}, want: TLS{Mode: TLSCert, CertificatePath: "/c.pem", KeyPath: "/k.pem"}},
		{name: "both sources are contradictory", proto: Trojan, tls: TLS{Mode: TLSCert, CertID: 3, CertificatePath: "/c.pem"}, wantErr: "not both"},
		{name: "both sources, key only", proto: Trojan, tls: TLS{Mode: TLSCert, CertID: 3, KeyPath: "/k.pem"}, wantErr: "not both"},
		{name: "neither source", proto: AnyTLS, tls: TLS{Mode: TLSCert}, wantErr: "cert_id"},
		{name: "negative id", proto: Trojan, tls: TLS{Mode: TLSCert, CertID: -1}, wantErr: "cert_id"},
		{name: "reality clears the certificate", proto: VLESS, tls: TLS{Mode: TLSReality, CertID: 3, CertificatePath: "/c.pem", KeyPath: "/k.pem"}},
		{name: "no tls clears the certificate", proto: VMess, tls: TLS{Mode: TLSNone, CertID: 3, CertificatePath: "/c.pem"}, want: TLS{Mode: TLSNone}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := Inbound{Name: "x", Protocol: tt.proto, Port: 1234, TLS: tt.tls}
			err := Normalize(&in)
			if tt.wantErr != "" {
				var ie *InputError
				if !errors.As(err, &ie) || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want an InputError mentioning %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if in.TLS.Mode == TLSReality {
				if in.TLS.CertID != 0 || in.TLS.CertificatePath != "" || in.TLS.KeyPath != "" {
					t.Errorf("TLS = %+v, want the certificate fields cleared", in.TLS)
				}
				return
			}
			if !reflect.DeepEqual(in.TLS, tt.want) {
				t.Errorf("TLS = %+v, want %+v", in.TLS, tt.want)
			}
		})
	}
}

// 规范化是幂等的：编辑时把读出来的入站原样交回去，不能再改动任何字段
// （尤其不能给 Reality 换一把新密钥，那会让所有已发出的客户端配置失效）。
func TestNormalizeIsIdempotent(t *testing.T) {
	for _, p := range Protocols() {
		t.Run(string(p), func(t *testing.T) {
			in := withCert(Inbound{Name: "x", Protocol: p, Port: 1234})
			if p == VLESS || p == Snell {
				in.TLS = TLS{} // VLESS 走默认的 Reality；Snell 没有证书可配
			}
			if err := Normalize(&in); err != nil {
				t.Fatal(err)
			}
			again := in
			if err := Normalize(&again); err != nil {
				t.Fatalf("second Normalize: %v", err)
			}
			if !equalInbound(in, again) {
				t.Errorf("Normalize changed an already-normalized inbound:\n first: %+v\nsecond: %+v", in, again)
			}
		})
	}
}

func equalInbound(a, b Inbound) bool { return reflect.DeepEqual(a, b) }

// 每次生成的 Reality 密钥都不同，且能互相推出对应的公钥。
func TestNewRealityPrivateKey(t *testing.T) {
	a, err := newRealityPrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := newRealityPrivateKey()
	if a == b {
		t.Error("two generated keys are identical")
	}
	if _, err := realityPublicKey(a); err != nil {
		t.Errorf("generated key is not usable: %v", err)
	}
}

// 各协议能否被路由规则的用户条件匹配（5.5）：这是对 sing-box 1.14.4 逐个核实的结论（见 spec.userRouting），
// 前端据此提示。加协议时要先核实它的入站是否设置 metadata.User，再在这里写下结论。
func TestUserRouting(t *testing.T) {
	want := map[Protocol]bool{VLESS: true, VMess: true, Trojan: true, Hysteria2: true, TUIC: true, AnyTLS: true, Naive: true, Snell: false}
	got := map[Protocol]bool{}
	for _, p := range Describe() {
		got[p.Protocol] = p.UserRouting
	}
	if len(got) != len(want) {
		t.Fatalf("Describe lists %d protocols, the verified table has %d", len(got), len(want))
	}
	for p, w := range want {
		if got[p] != w {
			t.Errorf("%s: user_routing = %v, want %v", p, got[p], w)
		}
	}
}

func TestNetwork(t *testing.T) {
	want := map[Protocol]string{VLESS: "tcp", VMess: "tcp", Trojan: "tcp", AnyTLS: "tcp", Naive: "tcp", Snell: "tcp", Hysteria2: "udp", TUIC: "udp"}
	for _, p := range Protocols() {
		if got := (Inbound{Protocol: p}).Network(); got != want[p] {
			t.Errorf("%s: Network() = %q, want %q", p, got, want[p])
		}
	}
}

func TestNormalizeListener(t *testing.T) {
	tests := []struct {
		name     string
		protocol Protocol
		in       Listener
		want     Listener
		wantErr  string
	}{
		{"empty is dual stack", Trojan, Listener{}, Listener{}, ""},
		{"ipv4", Trojan, Listener{Address: " 192.0.2.7 "}, Listener{Address: "192.0.2.7"}, ""},
		{"ipv6 is canonicalized", Trojan, Listener{Address: "2001:0db8:0:0:0:0:0:1"}, Listener{Address: "2001:db8::1"}, ""},
		{"host names are not resolved by sing-box", Trojan, Listener{Address: "example.com"}, Listener{}, "IP address"},
		{"zones are rejected", Trojan, Listener{Address: "fe80::1%eth0"}, Listener{}, "IP address"},
		{"sockopt is kept for tcp protocols", Trojan, Listener{TCPFastOpen: true, MPTCP: true}, Listener{TCPFastOpen: true, MPTCP: true}, ""},
		{"sockopt is cleared for quic protocols", Hysteria2, Listener{Address: "::", TCPFastOpen: true, MPTCP: true}, Listener{Address: "::"}, ""},
		{"tuic is udp too", TUIC, Listener{TCPFastOpen: true}, Listener{}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := withCert(Inbound{Name: "x", Protocol: tt.protocol, Port: 1234, Listener: tt.in})
			err := Normalize(&in)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if in.Listener != tt.want {
				t.Errorf("Listener = %+v, want %+v", in.Listener, tt.want)
			}
		})
	}
}

func TestNormalizeTLSTuning(t *testing.T) {
	certTLS := func(mut func(*TLS)) TLS {
		t := TLS{Mode: TLSCert, CertificatePath: "/certs/fullchain.pem", KeyPath: "/certs/key.pem"}
		mut(&t)
		return t
	}
	tests := []struct {
		name     string
		protocol Protocol
		tls      TLS
		want     func(*TLS) // 在输入基础上期望的差异
		wantErr  string
	}{
		{"nothing set stays empty", Trojan, certTLS(func(*TLS) {}), func(*TLS) {}, ""},
		{
			"everything is kept for a tcp protocol", Trojan,
			certTLS(func(t *TLS) {
				t.ServerName, t.ALPN, t.MinVersion, t.MaxVersion = "example.com", []string{"h2", "http/1.1"}, "1.2", "1.3"
				t.CipherSuites = []string{"TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256"}
			}),
			func(t *TLS) {
				t.ServerName, t.ALPN, t.MinVersion, t.MaxVersion = "example.com", []string{"h2", "http/1.1"}, "1.2", "1.3"
				t.CipherSuites = []string{"TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256"}
			}, "",
		},
		{
			"duplicates in alpn and suites collapse, order is kept", Trojan,
			certTLS(func(t *TLS) {
				t.ALPN = []string{"http/1.1", "http/1.1", "h2"}
				t.CipherSuites = []string{"TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256", "TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256"}
			}),
			func(t *TLS) {
				t.ALPN = []string{"http/1.1", "h2"}
				t.CipherSuites = []string{"TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256"}
			}, "",
		},
		{
			"suites are dropped when the minimum is 1.3", Trojan,
			certTLS(func(t *TLS) { t.MinVersion, t.CipherSuites = "1.3", []string{"TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256"} }),
			func(t *TLS) { t.MinVersion = "1.3" }, "",
		},
		{
			"quic protocols have no versions or suites", TUIC,
			certTLS(func(t *TLS) {
				t.ServerName, t.ALPN, t.MinVersion, t.CipherSuites = "example.com", []string{"h3"}, "1.2", []string{"TLS_RSA_WITH_AES_128_CBC_SHA"}
			}),
			func(t *TLS) { t.ServerName, t.ALPN = "example.com", []string{"h3"} }, "",
		},
		{
			"hysteria2 keeps only the server name", Hysteria2,
			certTLS(func(t *TLS) { t.ServerName, t.ALPN = "example.com", []string{"h2"} }),
			func(t *TLS) { t.ServerName = "example.com" }, "",
		},
		{"naive keeps only the server name", Naive, certTLS(func(t *TLS) { t.ServerName, t.MinVersion = "example.com", "1.3" }), func(t *TLS) { t.ServerName = "example.com" }, ""},
		{
			"reality drops all of it", VLESS,
			TLS{Mode: TLSReality, ServerName: "example.com", ALPN: []string{"h2"}, MinVersion: "1.2"},
			nil, "",
		},
		{"server name must be a host", Trojan, certTLS(func(t *TLS) { t.ServerName = "a b" }), nil, "server name"},
		{"server name must not be an ip", Trojan, certTLS(func(t *TLS) { t.ServerName = "192.0.2.1" }), nil, "not an IP"},
		{"unknown alpn", Trojan, certTLS(func(t *TLS) { t.ALPN = []string{"spdy/3"} }), nil, "alpn"},
		{"unknown version", Trojan, certTLS(func(t *TLS) { t.MinVersion = "1.1" }), nil, "version"},
		{"min above max", Trojan, certTLS(func(t *TLS) { t.MinVersion, t.MaxVersion = "1.3", "1.2" }), nil, "minimum"},
		{"unknown suite", Trojan, certTLS(func(t *TLS) { t.CipherSuites = []string{"TLS_NOPE"} }), nil, "cipher suite"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := Inbound{Name: "x", Protocol: tt.protocol, Port: 1234, TLS: tt.tls}
			err := Normalize(&in)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tt.tls.Mode == TLSReality {
				if in.TLS.ServerName != "" || in.TLS.ALPN != nil || in.TLS.MinVersion != "" {
					t.Errorf("TLS = %+v, want the tuning fields cleared for Reality", in.TLS)
				}
				return
			}
			want := certTLS(func(*TLS) {})
			tt.want(&want)
			if !reflect.DeepEqual(in.TLS, want) {
				t.Errorf("TLS = %+v, want %+v", in.TLS, want)
			}
		})
	}
}

func TestInboundALPN(t *testing.T) {
	tests := []struct {
		name string
		in   Inbound
		want []string
	}{
		{"tuic defaults to h3", Inbound{Protocol: TUIC}, []string{"h3"}},
		{"a configured alpn wins", Inbound{Protocol: TUIC, TLS: TLS{ALPN: []string{"h3", "h2"}}}, []string{"h3", "h2"}},
		{"trojan sends none unless configured", Inbound{Protocol: Trojan}, nil},
		{"trojan configured", Inbound{Protocol: Trojan, TLS: TLS{ALPN: []string{"h2"}}}, []string{"h2"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.in.ALPN(); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("ALPN() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestVisionNeedsTLS13(t *testing.T) {
	in := Inbound{Protocol: VLESS, TLS: TLS{Mode: TLSCert}}
	if in.VisionFlow() == "" {
		t.Fatal("vision flow is off by default for tls over tcp")
	}
	in.TLS.MaxVersion = "1.2"
	if got := in.VisionFlow(); got != "" {
		t.Errorf("VisionFlow() = %q with TLS capped at 1.2, want none", got)
	}
}

func TestNormalizeHysteria2(t *testing.T) {
	hy := func(o Options) Inbound {
		return withCert(Inbound{Name: "h", Protocol: Hysteria2, Port: 1234, Options: o})
	}
	tests := []struct {
		name    string
		in      Options
		want    Options
		wantErr string
	}{
		{"nothing set", Options{}, Options{}, ""},
		{"bandwidth", Options{UpMbps: 100, DownMbps: 200}, Options{UpMbps: 100, DownMbps: 200}, ""},
		{"ignore client bandwidth", Options{IgnoreClientBandwidth: true}, Options{IgnoreClientBandwidth: true}, ""},
		{"bandwidth and ignore conflict", Options{UpMbps: 1, IgnoreClientBandwidth: true}, Options{}, "cannot be used together"},
		{"port range", Options{PortRange: "20000-30000"}, Options{PortRange: "20000-30000"}, ""},
		{"port ranges are sorted and trimmed", Options{PortRange: " 40000-40100 , 20000-30000"}, Options{PortRange: "20000-30000,40000-40100"}, ""},
		{"port ranges overlap", Options{PortRange: "20000-30000,25000-26000"}, Options{}, "port range"},
		{"port ranges touch", Options{PortRange: "20000-30000,30000-31000"}, Options{}, "port range"},
		{"single port is not a range", Options{PortRange: "20000"}, Options{}, "port range"},
		{"port range reversed", Options{PortRange: "30000-20000"}, Options{}, "port range"},
		{"port range out of bounds", Options{PortRange: "1000-70000"}, Options{}, "port range"},
		{"port range junk", Options{PortRange: "20000-30000,5"}, Options{}, "port range"},
		{"negative bandwidth", Options{DownMbps: -1}, Options{}, "bandwidth"},
		{"absurd bandwidth", Options{UpMbps: maxMbps + 1}, Options{}, "bandwidth"},
		{"no masquerade type is no masquerade", Options{Masquerade: &Masquerade{URL: "https://x.test"}}, Options{}, ""},
		{
			"proxy keeps only its fields",
			Options{Masquerade: &Masquerade{Type: "proxy", URL: "https://example.com", RewriteHost: true, Directory: "/srv", Content: "x"}},
			Options{Masquerade: &Masquerade{Type: "proxy", URL: "https://example.com", RewriteHost: true}}, "",
		},
		{"proxy needs http(s)", Options{Masquerade: &Masquerade{Type: "proxy", URL: "ftp://example.com"}}, Options{}, "http or https"},
		{"proxy needs a url", Options{Masquerade: &Masquerade{Type: "proxy"}}, Options{}, "http or https"},
		{
			"file is cleaned",
			Options{Masquerade: &Masquerade{Type: "file", Directory: "/var/www/./site/"}},
			Options{Masquerade: &Masquerade{Type: "file", Directory: "/var/www/site"}}, "",
		},
		{"file must be absolute", Options{Masquerade: &Masquerade{Type: "file", Directory: "www"}}, Options{}, "absolute"},
		{"file must not be the root", Options{Masquerade: &Masquerade{Type: "file", Directory: "/"}}, Options{}, "absolute"},
		{"file must not be the root via dots", Options{Masquerade: &Masquerade{Type: "file", Directory: "/var/.."}}, Options{}, "absolute"},
		{
			"string defaults to 200",
			Options{Masquerade: &Masquerade{Type: "string", Content: "hi", Headers: map[string]string{}}},
			Options{Masquerade: &Masquerade{Type: "string", StatusCode: 200, Content: "hi"}}, "",
		},
		{"string status code range", Options{Masquerade: &Masquerade{Type: "string", StatusCode: 99}}, Options{}, "status code"},
		{"string header injection", Options{Masquerade: &Masquerade{Type: "string", Headers: map[string]string{"X-A": "a\r\nSet-Cookie: b"}}}, Options{}, "header"},
		{"string bad header name", Options{Masquerade: &Masquerade{Type: "string", Headers: map[string]string{"X A": "a"}}}, Options{}, "header"},
		{"unknown type", Options{Masquerade: &Masquerade{Type: "404"}}, Options{}, "type must be"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := hy(tt.in)
			err := Normalize(&in)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(in.Options, tt.want) {
				t.Errorf("Options = %+v (masquerade %+v), want %+v (masquerade %+v)", in.Options, in.Options.Masquerade, tt.want, tt.want.Masquerade)
			}
		})
	}
}

func TestNormalizeTUICAuthTimeout(t *testing.T) {
	for _, tt := range []struct {
		secs    int
		wantErr bool
	}{{0, false}, {1, false}, {60, false}, {-1, true}, {61, true}} {
		in := withCert(Inbound{Name: "u", Protocol: TUIC, Port: 1234, Options: Options{AuthTimeout: tt.secs}})
		err := Normalize(&in)
		if (err != nil) != tt.wantErr {
			t.Errorf("auth timeout %d: err = %v, wantErr %v", tt.secs, err, tt.wantErr)
		}
		if err == nil && in.Options.AuthTimeout != tt.secs {
			t.Errorf("auth timeout %d became %d", tt.secs, in.Options.AuthTimeout)
		}
	}
}

// 只有 VLESS、VMess、Trojan 的入站能开多路复用；前端据此显示开关。
func TestMultiplexSupport(t *testing.T) {
	want := map[Protocol]bool{VLESS: true, VMess: true, Trojan: true}
	for _, p := range Describe() {
		if p.Multiplex != want[p.Protocol] {
			t.Errorf("%s: multiplex = %v, want %v", p.Protocol, p.Multiplex, want[p.Protocol])
		}
	}
}

// 订阅给客户端写多路复用的规则放在模型里，与服务端配置共用：Vision 流控自带 TCP 的性能路径，客户端同时开 mux 没有意义
// （sing-box 实测 TCP 走 Vision、mux 被绕过），所以带 Vision 的入站不给客户端写。
func TestClientMultiplex(t *testing.T) {
	reality := TLS{Mode: TLSReality}
	cert := TLS{Mode: TLSCert}
	ws := Transport{Type: TransportWS}
	for _, tt := range []struct {
		name        string
		in          Inbound
		padding, on bool
	}{
		{"vmess with multiplex", Inbound{Protocol: VMess, TLS: cert, Options: Options{Multiplex: true}}, false, true},
		{"padding follows", Inbound{Protocol: Trojan, TLS: cert, Options: Options{Multiplex: true, MultiplexPadding: true}}, true, true},
		{"off by default", Inbound{Protocol: VMess, TLS: cert}, false, false},
		{"vless over ws has no vision, so it gets multiplex", Inbound{Protocol: VLESS, TLS: reality, Transport: ws, Options: Options{Multiplex: true}}, false, true},
		{"vless reality tcp uses vision, so no client multiplex", Inbound{Protocol: VLESS, TLS: reality, Options: Options{Multiplex: true, MultiplexPadding: true}}, false, false},
	} {
		padding, on := tt.in.ClientMultiplex()
		if padding != tt.padding || on != tt.on {
			t.Errorf("%s: (%v, %v), want (%v, %v)", tt.name, padding, on, tt.padding, tt.on)
		}
	}
}

const goodScheme = "stop=3\n0=30-30\n1=100-400\n2=400-500,c,500-1000"

func TestNormalizeAnyTLSPaddingScheme(t *testing.T) {
	norm := func(scheme string, p Protocol) (Inbound, error) {
		in := withCert(Inbound{Name: "a", Protocol: p, Port: 1234, Options: Options{PaddingScheme: scheme}})
		err := Normalize(&in)
		return in, err
	}
	for _, tt := range []struct{ name, in, want string }{
		{"empty means the built-in scheme", "", ""},
		{"a valid scheme is kept", goodScheme, goodScheme},
		{"blank lines, spaces and CRLF are tidied", "  stop=3 \r\n\r\n0=30-30\r\n1=100-400\r\n2=400-500,c,500-1000\r\n", goodScheme},
		{"only whitespace means the built-in scheme", " \n \n", ""},
	} {
		in, err := norm(tt.in, AnyTLS)
		if err != nil || in.Options.PaddingScheme != tt.want {
			t.Errorf("%s: scheme %q, err %v; want %q", tt.name, in.Options.PaddingScheme, err, tt.want)
		}
	}

	for name, bad := range map[string]string{
		"no stop":                "0=30-30",
		"not key=value":          "stop=2\ngarbage",
		"stop is zero":           "stop=0",
		"stop is not a number":   "stop=x",
		"stop twice":             "stop=2\nstop=3",
		"key is not a number":    "stop=2\nfoo=30-30",
		"duplicate key":          "stop=2\n0=30-30\n0=40-40",
		"value is not a range":   "stop=2\n1=abc",
		"range is reversed":      "stop=2\n1=500-100",
		"range is out of bounds": "stop=2\n1=0-70000",
		"empty value":            "stop=2\n1=",
		"too many lines":         "stop=2\n" + strings.Repeat("0=1-2\n", 70),
	} {
		if _, err := norm(bad, AnyTLS); err == nil || !strings.Contains(err.Error(), "padding") {
			t.Errorf("%s: err = %v, want a padding scheme error", name, err)
		}
	}

	if in, err := norm(goodScheme, VLESS); err != nil || in.Options.PaddingScheme != "" {
		t.Errorf("a protocol without padding schemes keeps %q (err %v)", in.Options.PaddingScheme, err)
	}
}
