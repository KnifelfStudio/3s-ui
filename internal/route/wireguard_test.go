package route

import (
	"reflect"
	"strings"
	"testing"
)

// 一对由 `sing-box generate wg-keypair` 生成的密钥：公钥要与 WireGuard 自己算出的一致。
const (
	testPrivateKey = "CIx8DPBbVxHJx5TFsQikiK1uQTRQKCn/M2yGXrZjB3I="
	testPublicKey  = "LusiDhPVXTGWcXdfcFL4WznZxhdjmNeS/YPAeDT2Lno="
	warpPeerKey    = "bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wPfgyo="
)

func wg(o Options) Outbound { return Outbound{Tag: "warp", Type: WireGuard, Options: o} }

func TestNormalizeWireGuard(t *testing.T) {
	base := Options{Server: "engage.cloudflareclient.com", Port: 2408, Address: []string{"172.16.0.2/32"}, PrivateKey: testPrivateKey, PeerPublicKey: warpPeerKey}
	with := func(f func(*Options)) Options {
		o := base
		o.Address = append([]string(nil), base.Address...)
		f(&o)
		return o
	}
	tests := []struct {
		name string
		in   Options
		want Options
		err  string
	}{
		{"defaults and derived public key", base, Options{Server: "engage.cloudflareclient.com", Port: 2408, Address: []string{"172.16.0.2/32"},
			PrivateKey: testPrivateKey, PublicKey: testPublicKey, PeerPublicKey: warpPeerKey, AllowedIPs: []string{"0.0.0.0/0", "::/0"}, MTU: 1280}, ""},
		{"everything given", with(func(o *Options) {
			o.Server, o.Address = "162.159.192.1", []string{" 172.16.0.2 ", "2606:4700:110:8A36::2/128"}
			o.AllowedIPs, o.MTU, o.Reserved = []string{"10.0.0.1/8"}, 1420, " [1, 2, 255] "
			o.PrivateKey, o.PeerPublicKey = " "+testPrivateKey+"\n", " "+warpPeerKey
		}), Options{Server: "162.159.192.1", Port: 2408, Address: []string{"172.16.0.2/32", "2606:4700:110:8a36::2/128"}, PrivateKey: testPrivateKey, PublicKey: testPublicKey,
			PeerPublicKey: warpPeerKey, AllowedIPs: []string{"10.0.0.0/8"}, MTU: 1420, Reserved: "1,2,255"}, ""},
		{"reserved as base64 client_id", with(func(o *Options) { o.Reserved = "AQL/" }), with(func(o *Options) {
			o.PublicKey, o.AllowedIPs, o.MTU, o.Reserved = testPublicKey, []string{"0.0.0.0/0", "::/0"}, 1280, "1,2,255"
		}), ""},
		// 编辑时私钥留空表示保持原值，由 Service 处理；公钥这时由 Service 从原记录拷过来。
		{"no private key", with(func(o *Options) { o.PrivateKey = "" }), with(func(o *Options) {
			o.PrivateKey, o.AllowedIPs, o.MTU = "", []string{"0.0.0.0/0", "::/0"}, 1280
		}), ""},
		// 公钥不是可填的字段：请求里带的被丢掉、按私钥重算。
		{"public key is not settable", with(func(o *Options) { o.PublicKey = warpPeerKey; o.PrivateKey = "" }), with(func(o *Options) {
			o.PrivateKey, o.AllowedIPs, o.MTU = "", []string{"0.0.0.0/0", "::/0"}, 1280
		}), ""},

		{"server required", with(func(o *Options) { o.Server = "" }), Options{}, "server is required"},
		{"address required", with(func(o *Options) { o.Address = nil }), Options{}, "address is required"},
		{"peer key required", with(func(o *Options) { o.PeerPublicKey = "" }), Options{}, "peer_public_key is required"},
		{"private key not base64", with(func(o *Options) { o.PrivateKey = "not a key" }), Options{}, "private_key must be"},
		{"private key too short", with(func(o *Options) { o.PrivateKey = "AAAAAAAAAAAAAAAAAAAAAA==" }), Options{}, "private_key must be"},
		{"peer key wrong length", with(func(o *Options) { o.PeerPublicKey = "AAAA" }), Options{}, "peer_public_key must be"},
		{"address without ip", with(func(o *Options) { o.Address = []string{"wg0"} }), Options{}, "address \"wg0\""},
		{"address with zone", with(func(o *Options) { o.Address = []string{"fe80::1%eth0/64"} }), Options{}, "address"},
		{"too many addresses", with(func(o *Options) { o.Address = strings.Fields(strings.Repeat("10.0.0.1/32 ", maxWGAddresses+1)) }), Options{}, "1 to 8"},
		{"allowed ip is a bare address", with(func(o *Options) { o.AllowedIPs = []string{"1.2.3.4"} }), Options{}, "allowed_ips entry"},
		{"mtu too small", with(func(o *Options) { o.MTU = 100 }), Options{}, "mtu"},
		{"mtu too large", with(func(o *Options) { o.MTU = 65535 }), Options{}, "mtu"},
		{"reserved two numbers", with(func(o *Options) { o.Reserved = "1,2" }), Options{}, "reserved"},
		{"reserved out of range", with(func(o *Options) { o.Reserved = "1,2,256" }), Options{}, "reserved"},
		{"reserved not numbers", with(func(o *Options) { o.Reserved = "a,b,c" }), Options{}, "reserved"},
		{"reserved base64 of 4 bytes", with(func(o *Options) { o.Reserved = "AQIDBA==" }), Options{}, "reserved"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := wg(tt.in)
			err := Normalize(&o)
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Fatalf("Normalize = %v, want an error containing %q", err, tt.err)
				}
				// 私钥绝不进错误信息。
				if strings.Contains(err.Error(), testPrivateKey) || strings.Contains(err.Error(), "not a key") {
					t.Errorf("error leaks the key: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Normalize = %v", err)
			}
			if !reflect.DeepEqual(o.Options, tt.want) {
				t.Errorf("options = %+v\nwant      %+v", o.Options, tt.want)
			}
			again := o
			if err := Normalize(&again); err != nil || !reflect.DeepEqual(again, o) {
				t.Errorf("not idempotent: %v %+v", err, again.Options)
			}
		})
	}
}

// 切到别的类型时 WireGuard 的字段全部清掉（含公钥），反之亦然。
func TestNormalizeDropsWireGuardFields(t *testing.T) {
	o := Outbound{Tag: "up", Type: SOCKS, Options: Options{Server: "a.com", Port: 1, Address: []string{"10.0.0.1/32"}, PrivateKey: testPrivateKey, PublicKey: testPublicKey, MTU: 1280, Reserved: "1,2,3"}}
	if err := Normalize(&o); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(o.Options, Options{Server: "a.com", Port: 1}) {
		t.Errorf("options = %+v", o.Options)
	}
}

func TestParseReserved(t *testing.T) {
	for in, want := range map[string][]int{"1,2,3": {1, 2, 3}, "[0, 0, 0]": {0, 0, 0}, "255 1\t2": {255, 1, 2}, "AQID": {1, 2, 3}} {
		if got, err := ParseReserved(in); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("ParseReserved(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "1,2", "1,2,3,4", "-1,2,3", "1.5,2,3", "AQIDBA==", "x"} {
		if got, err := ParseReserved(in); err == nil {
			t.Errorf("ParseReserved(%q) = %v, want an error", in, got)
		}
	}
}
