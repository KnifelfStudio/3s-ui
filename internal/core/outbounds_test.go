package core

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/route"
	"github.com/KnifelfStudio/cantabox/internal/store"
)

// 每种出站类型都要有渲染规则，反之亦然：加类型要两边一起加。
func TestOutboundKindsCoverTypes(t *testing.T) {
	for _, typ := range route.Types() {
		if _, ok := outboundKinds[typ]; !ok {
			t.Errorf("outbound type %q has no outboundKinds entry", typ)
		}
	}
	if len(outboundKinds) != len(route.Types()) {
		t.Errorf("outboundKinds has %d entries, route.Types() lists %d", len(outboundKinds), len(route.Types()))
	}
}

// allOutbounds 覆盖每种类型与各自的可选项（链式代理、分组嵌套），按依赖顺序创建，供逐字段对照与真实核心的 check 共用。
var allOutbounds = []route.Outbound{
	{Tag: "socks-plain", Type: route.SOCKS, Options: route.Options{Server: "proxy.example.com", Port: 1080}},
	{Tag: "socks-auth", Type: route.SOCKS, Options: route.Options{Server: "127.0.0.1", Port: 40000, Username: "u", Password: "p", Detour: "socks-plain"}},
	{Tag: "https", Type: route.HTTP, Options: route.Options{Server: "proxy.example.com", Port: 443, Username: "u", Password: "p", TLS: true}},
	{Tag: "https-ip", Type: route.HTTP, Options: route.Options{Server: "203.0.113.1", Port: 8443, TLS: true}},
	{Tag: "http-plain", Type: route.HTTP, Options: route.Options{Server: "2001:db8::1", Port: 3128, Detour: "https"}},
	{Tag: "ss2022", Type: route.Shadowsocks, Options: route.Options{Server: "ss.example.com", Port: 8388, Method: "2022-blake3-aes-128-gcm", Password: "AAAAAAAAAAAAAAAAAAAAAA=="}},
	{Tag: "ss-aead", Type: route.Shadowsocks, Options: route.Options{Server: "ss.example.com", Port: 8389, Method: "chacha20-ietf-poly1305", Password: "secret", Detour: "ss2022"}},
	{Tag: "pick", Type: route.Selector, Options: route.Options{Members: []string{"ss2022", "direct"}, Default: "direct"}},
	{Tag: "pick-first", Type: route.Selector, Options: route.Options{Members: []string{"pick", "socks-auth"}}},
	{Tag: "auto", Type: route.URLTest, Options: route.Options{Members: []string{"ss2022", "ss-aead", "pick"}}},
	{Tag: "out-v4", Type: route.Direct, Options: route.Options{Inet4Bind: "127.0.0.1", Inet6Bind: "::1"}},
	{Tag: "out-plain", Type: route.Direct},
	{Tag: "tor", Type: route.Tor},
	{Tag: "tor-chain", Type: route.Tor, Options: route.Options{Detour: "socks-plain"}},
}

// seedOutbounds 规范化后写进库，就像经 route.Service 创建的那样。
func seedOutbounds(t *testing.T, db *store.DB, list []route.Outbound) {
	t.Helper()
	for _, o := range list {
		if err := route.Normalize(&o); err != nil {
			t.Fatalf("%s: %v", o.Tag, err)
		}
		o.CreatedAt = time.Unix(1, 0)
		if _, err := store.NewOutbounds(db).Create(context.Background(), o); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBuilderOutbounds(t *testing.T) {
	db := newBuilderDB(t)
	seedOutbounds(t, db, allOutbounds)
	out, err := Builder{}.Build(context.Background(), db, Features{})
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Outbounds []map[string]any `json:"outbounds"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	// 数字经 JSON 解码是 float64；成员是 []any。
	want := []map[string]any{
		// 内置的 direct 总在第一个：没有路由规则时 sing-box 用第一个出站，加出站不改变现有流量的走向。
		{"type": "direct", "tag": "direct"},
		{"type": "socks", "tag": "socks-plain", "server": "proxy.example.com", "server_port": 1080.0, "version": "5"},
		{"type": "socks", "tag": "socks-auth", "server": "127.0.0.1", "server_port": 40000.0, "version": "5", "username": "u", "password": "p", "detour": "socks-plain"},
		{"type": "http", "tag": "https", "server": "proxy.example.com", "server_port": 443.0, "username": "u", "password": "p",
			"tls": map[string]any{"enabled": true, "server_name": "proxy.example.com"}},
		// 服务器是 IP 时不写 SNI，按 IP 校验证书；从不写 insecure。
		{"type": "http", "tag": "https-ip", "server": "203.0.113.1", "server_port": 8443.0, "tls": map[string]any{"enabled": true}},
		{"type": "http", "tag": "http-plain", "server": "2001:db8::1", "server_port": 3128.0, "detour": "https"},
		{"type": "shadowsocks", "tag": "ss2022", "server": "ss.example.com", "server_port": 8388.0, "method": "2022-blake3-aes-128-gcm", "password": "AAAAAAAAAAAAAAAAAAAAAA=="},
		{"type": "shadowsocks", "tag": "ss-aead", "server": "ss.example.com", "server_port": 8389.0, "method": "chacha20-ietf-poly1305", "password": "secret", "detour": "ss2022"},
		{"type": "selector", "tag": "pick", "outbounds": []any{"ss2022", "direct"}, "default": "direct"},
		{"type": "selector", "tag": "pick-first", "outbounds": []any{"pick", "socks-auth"}},
		{"type": "urltest", "tag": "auto", "outbounds": []any{"ss2022", "ss-aead", "pick"}, "url": "https://www.gstatic.com/generate_204", "interval": "180s", "tolerance": 50.0},
		{"type": "direct", "tag": "out-v4", "inet4_bind_address": "127.0.0.1", "inet6_bind_address": "::1"},
		{"type": "direct", "tag": "out-plain"},
		{"type": "tor", "tag": "tor", "data_directory": "tor"},
		{"type": "tor", "tag": "tor-chain", "data_directory": "tor", "detour": "socks-plain"},
	}
	if len(doc.Outbounds) != len(want) {
		t.Fatalf("got %d outbounds, want %d:\n%s", len(doc.Outbounds), len(want), out)
	}
	for i, w := range want {
		t.Run(w["tag"].(string), func(t *testing.T) {
			if got := doc.Outbounds[i]; !reflect.DeepEqual(got, w) {
				t.Errorf("outbound = %v\nwant       %v", got, w)
			}
		})
	}
	again, _ := Builder{}.Build(context.Background(), db, Features{})
	if string(again) != string(out) {
		t.Error("Build is not deterministic")
	}
}

// 全部类型一起交给真实的 sing-box check。注意 check 不查环、不存在的引用与 selector 的 default（实测 1.14.4），
// 那些由 route 在写入前拦住；这里看的是字段名与取值 sing-box 认不认。
func TestBuilderOutboundsPassRealSingBoxCheck(t *testing.T) {
	bin := realSingBox(t)
	db := newBuilderDB(t)
	seedOutbounds(t, db, allOutbounds)
	realCheck(t, bin, db, Features{})
	// 可选的每种加密方式都要被 sing-box 认得。
	db = newBuilderDB(t)
	keys := map[string]string{"2022-blake3-aes-128-gcm": "AAAAAAAAAAAAAAAAAAAAAA==", "2022-blake3-aes-256-gcm": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=", "2022-blake3-chacha20-poly1305": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}
	var methods []string
	for _, ti := range route.Describe().Types {
		for _, f := range ti.Fields {
			if ti.Type == route.Shadowsocks && f.ID == "method" {
				methods = f.Options
			}
		}
	}
	if len(methods) == 0 {
		t.Fatal("no shadowsocks methods in route.Describe")
	}
	var list []route.Outbound
	for i, m := range methods {
		pw := keys[m]
		if pw == "" {
			pw = "secret"
		}
		list = append(list, route.Outbound{Tag: "ss" + string(rune('a'+i)), Type: route.Shadowsocks, Options: route.Options{Server: "a.com", Port: 1, Method: m, Password: pw}})
	}
	seedOutbounds(t, db, list)
	realCheck(t, bin, db, Features{})
}
