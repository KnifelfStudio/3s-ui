package route

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestNormalize(t *testing.T) {
	key16 := "AAAAAAAAAAAAAAAAAAAAAA=="                     // 16 字节
	key32 := "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=" // 32 字节
	tests := []struct {
		name string
		in   Outbound
		want Options // 规范化后的参数；wantErr 非空时不看
		err  string  // 期望错误信息里的片段，空即应当成功
	}{
		{"socks minimal", Outbound{Tag: "up", Type: SOCKS, Options: Options{Server: "Proxy.Example.COM", Port: 1080}},
			Options{Server: "proxy.example.com", Port: 1080}, ""},
		// 不属于该类型的字段被清掉，而不是报错。
		{"foreign fields dropped", Outbound{Tag: "up", Type: SOCKS, Options: Options{Server: "1.2.3.4", Port: 1, Method: "aes-128-gcm", Members: []string{"x"}, URL: "https://x", TLS: true}},
			Options{Server: "1.2.3.4", Port: 1}, ""},
		{"socks with auth and detour", Outbound{Tag: "up", Type: SOCKS, Options: Options{Server: "::FFFF:1.2.3.4", Port: 1, Username: "u", Password: "p", Detour: "chain"}},
			Options{Server: "::ffff:1.2.3.4", Port: 1, Username: "u", Password: "p", Detour: "chain"}, ""},
		{"loopback allowed", Outbound{Tag: "warp", Type: SOCKS, Options: Options{Server: "127.0.0.1", Port: 40000}},
			Options{Server: "127.0.0.1", Port: 40000}, ""},
		{"http tls", Outbound{Tag: "h", Type: HTTP, Options: Options{Server: "a.com", Port: 443, TLS: true}},
			Options{Server: "a.com", Port: 443, TLS: true}, ""},
		{"ss default method", Outbound{Tag: "s", Type: Shadowsocks, Options: Options{Server: "a.com", Port: 1, Password: key16}},
			Options{Server: "a.com", Port: 1, Method: "2022-blake3-aes-128-gcm", Password: key16}, ""},
		{"ss 2022 multi-user", Outbound{Tag: "s", Type: Shadowsocks, Options: Options{Server: "a.com", Port: 1, Method: "2022-blake3-aes-256-gcm", Password: key32 + ":" + key32}},
			Options{Server: "a.com", Port: 1, Method: "2022-blake3-aes-256-gcm", Password: key32 + ":" + key32}, ""},
		{"ss aead any password", Outbound{Tag: "s", Type: Shadowsocks, Options: Options{Server: "a.com", Port: 1, Method: "aes-128-gcm", Password: "hello"}},
			Options{Server: "a.com", Port: 1, Method: "aes-128-gcm", Password: "hello"}, ""},
		{"selector", Outbound{Tag: "g", Type: Selector, Options: Options{Members: []string{"a", "direct"}, Default: "direct"}},
			Options{Members: []string{"a", "direct"}, Default: "direct"}, ""},
		{"urltest defaults", Outbound{Tag: "auto", Type: URLTest, Options: Options{Members: []string{"a"}}},
			Options{Members: []string{"a"}, URL: defaultTestURL, Interval: defaultInterval, Tolerance: defaultTolerance}, ""},
		{"tor empty", Outbound{Tag: "t", Type: Tor}, Options{}, ""},
		{"tor keeps only detour", Outbound{Tag: "t", Type: Tor, Options: Options{Server: "a.com", Port: 1, Detour: "up"}}, Options{Detour: "up"}, ""},
		{"tor bad detour", Outbound{Tag: "t", Type: Tor, Options: Options{Detour: "Up!"}}, Options{}, "not a valid outbound tag"},
		{"direct empty", Outbound{Tag: "d", Type: Direct}, Options{}, ""},
		{"direct bind", Outbound{Tag: "d", Type: Direct, Options: Options{Inet4Bind: "10.0.0.2", Inet6Bind: "2001:DB8::1", BindInterface: "eth0.100"}},
			Options{Inet4Bind: "10.0.0.2", Inet6Bind: "2001:db8::1", BindInterface: "eth0.100"}, ""},

		{"unknown type", Outbound{Tag: "x", Type: "block"}, Options{}, "unsupported outbound type"},
		{"empty tag", Outbound{Type: Direct}, Options{}, "tag must be"},
		{"uppercase tag", Outbound{Tag: "HK", Type: Direct}, Options{}, "tag must be"},
		{"tag with space", Outbound{Tag: "a b", Type: Direct}, Options{}, "tag must be"},
		{"tag too long", Outbound{Tag: strings.Repeat("a", 33), Type: Direct}, Options{}, "tag must be"},
		{"reserved direct", Outbound{Tag: "direct", Type: Direct}, Options{}, "reserved"},
		{"reserved block", Outbound{Tag: "block", Type: Direct}, Options{}, "reserved"},
		{"server required", Outbound{Tag: "a", Type: SOCKS, Options: Options{Port: 1}}, Options{}, "server is required"},
		{"port required", Outbound{Tag: "a", Type: HTTP, Options: Options{Server: "a.com"}}, Options{}, "port is required"},
		{"port range", Outbound{Tag: "a", Type: SOCKS, Options: Options{Server: "a.com", Port: 70000}}, Options{}, "port must be"},
		{"server with scheme", Outbound{Tag: "a", Type: SOCKS, Options: Options{Server: "socks5://a.com", Port: 1}}, Options{}, "server must be"},
		{"server with port", Outbound{Tag: "a", Type: SOCKS, Options: Options{Server: "a.com:1080", Port: 1}}, Options{}, "server must be"},
		{"server with zone", Outbound{Tag: "a", Type: SOCKS, Options: Options{Server: "fe80::1%eth0", Port: 1}}, Options{}, "zone"},
		{"bracketed ipv6", Outbound{Tag: "a", Type: SOCKS, Options: Options{Server: "[::1]", Port: 1}}, Options{}, "server must be"},
		{"password without user", Outbound{Tag: "a", Type: SOCKS, Options: Options{Server: "a.com", Port: 1, Password: "p"}}, Options{}, "needs a username"},
		{"newline in password", Outbound{Tag: "a", Type: HTTP, Options: Options{Server: "a.com", Port: 1, Username: "u", Password: "p\n"}}, Options{}, "control characters"},
		{"bad detour", Outbound{Tag: "a", Type: SOCKS, Options: Options{Server: "a.com", Port: 1, Detour: "Bad"}}, Options{}, "detour"},
		{"ss password required", Outbound{Tag: "s", Type: Shadowsocks, Options: Options{Server: "a.com", Port: 1}}, Options{}, "password is required"},
		{"ss unknown method", Outbound{Tag: "s", Type: Shadowsocks, Options: Options{Server: "a.com", Port: 1, Method: "rc4-md5", Password: "x"}}, Options{}, "unsupported shadowsocks method"},
		{"ss 2022 not base64", Outbound{Tag: "s", Type: Shadowsocks, Options: Options{Server: "a.com", Port: 1, Password: "hello"}}, Options{}, "16-byte key"},
		{"ss 2022 wrong length", Outbound{Tag: "s", Type: Shadowsocks, Options: Options{Server: "a.com", Port: 1, Method: "2022-blake3-aes-256-gcm", Password: key16}}, Options{}, "32-byte key"},
		{"members required", Outbound{Tag: "g", Type: Selector}, Options{}, "members is required"},
		{"duplicate member", Outbound{Tag: "g", Type: URLTest, Options: Options{Members: []string{"a", "a"}}}, Options{}, "twice"},
		{"bad member", Outbound{Tag: "g", Type: Selector, Options: Options{Members: []string{"A"}}}, Options{}, "not a valid outbound tag"},
		{"default not a member", Outbound{Tag: "g", Type: Selector, Options: Options{Members: []string{"a"}, Default: "b"}}, Options{}, "one of the members"},
		{"too many members", Outbound{Tag: "g", Type: Selector, Options: Options{Members: manyTags(maxMembers + 1)}}, Options{}, "at most"},
		{"test url scheme", Outbound{Tag: "g", Type: URLTest, Options: Options{Members: []string{"a"}, URL: "file:///etc/passwd"}}, Options{}, "http or https"},
		{"interval too short", Outbound{Tag: "g", Type: URLTest, Options: Options{Members: []string{"a"}, Interval: 5}}, Options{}, "interval"},
		{"tolerance range", Outbound{Tag: "g", Type: URLTest, Options: Options{Members: []string{"a"}, Tolerance: -1}}, Options{}, "tolerance"},
		{"bind v4 is v6", Outbound{Tag: "d", Type: Direct, Options: Options{Inet4Bind: "::1"}}, Options{}, "IPv4"},
		{"bind v6 is v4", Outbound{Tag: "d", Type: Direct, Options: Options{Inet6Bind: "1.2.3.4"}}, Options{}, "IPv6"},
		{"bad interface", Outbound{Tag: "d", Type: Direct, Options: Options{BindInterface: "eth 0"}}, Options{}, "interface"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := tt.in
			err := Normalize(&o)
			if tt.err != "" {
				var in *InputError
				if !errors.As(err, &in) || !strings.Contains(err.Error(), tt.err) {
					t.Fatalf("err = %v, want an InputError containing %q", err, tt.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(o.Options, tt.want) {
				t.Errorf("options = %+v\nwant      %+v", o.Options, tt.want)
			}
			// 幂等：编辑时原样交回不改变任何字段。
			again := o
			if err := Normalize(&again); err != nil || !reflect.DeepEqual(again, o) {
				t.Errorf("not idempotent: %+v, %v", again, err)
			}
		})
	}
}

func manyTags(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = "m" + strings.Repeat("x", i%20) + string(rune('a'+i%26)) + string(rune('a'+i/26))
	}
	return out
}

// 字段定义是"一种类型有哪些参数"的唯一来源（keepFields 按它过滤），所以每个字段 id 都必须是 Options 真有的 json 键，
// 否则那个字段会被悄悄丢掉；每种类型都要有定义。
func TestSpecsMatchOptions(t *testing.T) {
	keys := map[string]bool{}
	rt := reflect.TypeOf(Options{})
	for i := range rt.NumField() {
		keys[strings.Split(rt.Field(i).Tag.Get("json"), ",")[0]] = true
	}
	for _, typ := range Types() {
		sp, ok := specs[typ]
		if !ok || sp.name == "" || sp.check == nil {
			t.Errorf("type %q has no complete spec", typ)
			continue
		}
		for _, f := range sp.fields {
			if !keys[f.ID] {
				t.Errorf("%s: field %q is not a json key of Options", typ, f.ID)
			}
			if (f.Kind == KindSelect) != (len(f.Options) > 0) {
				t.Errorf("%s: field %q: options are only for select fields", typ, f.ID)
			}
		}
	}
	if len(specs) != len(Types()) {
		t.Errorf("specs has %d types, Types() lists %d", len(specs), len(Types()))
	}
	got := Describe()
	if !slices.Equal(got.Builtin, []string{BuiltinDirect}) || len(got.Types) != len(Types()) {
		t.Errorf("Describe = %+v", got)
	}
}
