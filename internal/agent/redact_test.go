package agent

import (
	"net/netip"
	"slices"
	"testing"
)

func TestRedact(t *testing.T) {
	p := Private{
		Users: map[int64]string{3: "alice", 4: "in", 5: "小明"},
		Hosts: []string{"panel.example.com", "*.node.example.net"},
		Local: []netip.Addr{netip.MustParseAddr("203.0.113.7")},
	}
	for _, tt := range []struct{ in, want string }{
		{"inbound/vless[in-3]: [alice] inbound connection to www.google.com:443", "inbound/vless[in-3]: [user#3] inbound connection to host#1:443"},
		{"inbound/vless[in-3]: [gone] inbound connection from 198.51.100.9:50000", "inbound/vless[in-3]: [user#?] inbound connection from ip#1:50000"},
		{"dial tcp 203.0.113.7:443: refused", "dial tcp 203.0.113.7:443: refused"},
		{"lookup panel.example.com on 127.0.0.1:53: no such host", "lookup panel.example.com on 127.0.0.1:53: no such host"},
		{"a.node.example.net, a.b.node.example.net", "a.node.example.net, host#1"},
		{"[2001:db8::9]:443 at 12:34:56", "[ip#1]:443 at 12:34:56"},
		{"user=小明说 name=in", "user=user#5说 name=user#4"},
		{"inbound in-4 listening, config.json written", "inbound in-4 listening, config.json written"},
		{"username=root login failed", "username=[redacted] login failed"},
		{"initial admin created panel_path=/s3cret/ username=admin", "initial admin created panel_path=[redacted] username=[redacted]"},
		{"got vless://u@h.test:443?x=1#n", "got [link]"},
		{"GET https://panel.example.com:9527/sub/AbCd1234efGH5678", "GET [subscription]"},
		{"unknown uuid 2dd61d93-75d8-4da4-ac0e-6aece7eac365", "unknown uuid [uuid]"},
		{"key 4K9vQm2xTz7LpA8sWc3RbN6y bad", "key [secret] bad"},
		{"peer yAnz5TF+lXXJte14tji3zlMNq+hd2rYUIgJBgB3fBmk= x", "peer [secret] x"},
	} {
		if got := newRedactor(p).redact(tt.in); got != tt.want {
			t.Errorf("redact(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestRedactStablePlaceholders(t *testing.T) {
	r := newRedactor(Private{})
	got := []string{r.redact("1.2.3.4 a.test"), r.redact("5.6.7.8 1.2.3.4 a.test")}
	want := []string{"ip#1 host#1", "ip#2 ip#1 host#1"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// 用户名恰好是域名里的一段（叫 "hk" 的用户，节点是 hk.example.com）：域名要整个交给域名那一步处理。
func TestRedactUserNameInsideDomain(t *testing.T) {
	p := Private{Users: map[int64]string{3: "hk", 4: "google", 5: "john.doe"}, Hosts: []string{"hk.example.com"}}
	for _, tt := range []struct{ in, want string }{
		{"lookup hk.example.com: no such host", "lookup hk.example.com: no such host"},
		{"inbound connection to www.google.com:443", "inbound connection to host#1:443"},
		{"suspended user=hk.", "suspended user=user#3."},
		{"user=john.doe over quota", "user=user#5 over quota"},
	} {
		if got := newRedactor(p).redact(tt.in); got != tt.want {
			t.Errorf("redact(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestRedactNamesAndDomainsWithoutARule(t *testing.T) {
	p := Private{Users: map[int64]string{3: "alice"}, Hosts: []string{"panel.example.com"}}
	for _, tt := range []struct{ in, want string }{
		// 已删除的用户只在错误原文里露名字（slog 的引号是转义过的）。
		{`a user named "bob" already exists`, `a user named "user#?" already exists`},
		{`request failed err="link for user \"bob\" on inbound \"ws\": boom"`, `request failed err="link for user \"user#?\" on inbound \"ws\": boom"`},
		{`link for user "alice" on inbound "ws"`, `link for user "user#3" on inbound "ws"`},
		{"ignored a private message chat_id=-1001234567", "ignored a private message chat_id=[redacted]"},
		{"inbound connection to bücher.de:443", "inbound connection to host#1:443"},
		{"inbound connection to 例子.中国:443", "inbound connection to host#1:443"},
		// 管理员自己的域名前后紧挨着中文也认得出。
		{"无法解析panel.example.com失败", "无法解析panel.example.com失败"},
	} {
		if got := newRedactor(p).redact(tt.in); got != tt.want {
			t.Errorf("redact(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
