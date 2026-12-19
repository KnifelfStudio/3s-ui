package share

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

type fakeSource struct {
	users    []user.User
	inbounds []inbound.Inbound
	bindings []user.Binding
}

func (f fakeSource) Users(context.Context) ([]user.User, error)          { return f.users, nil }
func (f fakeSource) Inbounds(context.Context) ([]inbound.Inbound, error) { return f.inbounds, nil }
func (f fakeSource) Bindings(context.Context) ([]user.Binding, error)    { return f.bindings, nil }

type fakeHosts struct {
	host string
	err  error
	got  string // 最近一次收到的 requestHost
}

func (f *fakeHosts) NodeHost(_ context.Context, requestHost string) (string, error) {
	f.got = requestHost
	return f.host, f.err
}

func newService(t *testing.T, hosts *fakeHosts) *Service {
	t.Helper()
	src := fakeSource{
		users: []user.User{{ID: 1, Name: "alice"}, {ID: 2, Name: "bob"}, {ID: 3, Name: "carol"}},
		inbounds: []inbound.Inbound{
			{ID: 10, Name: "anytls", Protocol: inbound.AnyTLS, Port: 24001, Enabled: true, TLS: cert()},
			{ID: 11, Name: "naive", Protocol: inbound.Naive, Port: 24002, TLS: cert()}, // 停用
		},
		bindings: []user.Binding{
			{UserID: 1, InboundID: 10, Credential: user.Credential{Password: "a-pass"}},
			{UserID: 2, InboundID: 10, Credential: user.Credential{Password: "b-pass"}},
			{UserID: 2, UserName: "bob", InboundID: 11, Credential: user.Credential{Password: "b-naive"}},
			{UserID: 3, InboundID: 99, Credential: user.Credential{Password: "orphan"}}, // 入站已不存在
		},
	}
	svc, err := NewService(Config{Source: src, Hosts: hosts})
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func TestLinksForAllUsers(t *testing.T) {
	hosts := &fakeHosts{host: "node.example.com"}
	got, err := newService(t, hosts).Links(context.Background(), Request{RequestHost: "panel.example.com:8443"})
	if err != nil {
		t.Fatal(err)
	}
	if hosts.got != "panel.example.com:8443" {
		t.Errorf("request host = %q was not passed to the resolver", hosts.got)
	}
	if len(got) != 3 || got[0].Name != "alice" || got[1].Name != "bob" || got[2].Name != "carol" {
		t.Fatalf("users = %+v", got)
	}
	if n := len(got[0].Links); n != 1 || !got[0].Links[0].Enabled || !strings.HasPrefix(got[0].Links[0].URL, "anytls://a-pass@node.example.com:24001") {
		t.Errorf("alice = %+v", got[0].Links)
	}
	bob := got[1].Links
	if len(bob) != 2 || bob[1].Enabled || bob[1].Protocol != inbound.Naive ||
		!strings.HasPrefix(bob[1].URL, "naive+https://bob:b-naive@node.example.com:24002") {
		t.Errorf("bob = %+v (naive must log in as the user name)", bob)
	}
	// 绑定指向已不存在的入站：跳过，不报错；Links 是 [] 而不是 nil（JSON 里要是数组）。
	if got[2].Links == nil || len(got[2].Links) != 0 {
		t.Errorf("carol = %#v", got[2].Links)
	}
}

func TestLinksForSelectedUsers(t *testing.T) {
	svc := newService(t, &fakeHosts{host: "h.example.com"})
	// 乱序、重复的 id：结果按 id 升序、每个用户一次。
	got, err := svc.Links(context.Background(), Request{UserIDs: []int64{2, 1, 2}})
	if err != nil || len(got) != 2 || got[0].UserID != 1 || got[1].UserID != 2 {
		t.Fatalf("Links = %+v, %v", got, err)
	}
	if _, err := svc.Links(context.Background(), Request{UserIDs: []int64{1, 42}}); !errors.Is(err, user.ErrNotFound) {
		t.Errorf("unknown user: err = %v, want user.ErrNotFound", err)
	}
}

func TestLinksPropagatesHostError(t *testing.T) {
	boom := errors.New("no host")
	if _, err := newService(t, &fakeHosts{err: boom}).Links(context.Background(), Request{}); !errors.Is(err, boom) {
		t.Errorf("err = %v, want the resolver's error", err)
	}
}

// linksFor 给用户 1 绑定 inbounds 里的每个入站（都用 anytls 或 vless，凭据随便），返回他的链接。
func linksFor(t *testing.T, hosts *fakeHosts, inbounds ...inbound.Inbound) ([]Link, error) {
	t.Helper()
	src := fakeSource{users: []user.User{{ID: 1, Name: "alice"}}, inbounds: inbounds}
	for _, in := range inbounds {
		src.bindings = append(src.bindings, user.Binding{UserID: 1, InboundID: in.ID, Credential: user.Credential{UUID: "u-1", Password: "p"}})
	}
	svc, err := NewService(Config{Source: src, Hosts: hosts})
	if err != nil {
		t.Fatal(err)
	}
	got, err := svc.Links(context.Background(), Request{RequestHost: "panel.example.com"})
	if err != nil {
		return nil, err
	}
	return got[0].Links, nil
}

func anytls(id int64, addr string, mut func(*inbound.Inbound)) inbound.Inbound {
	in := inbound.Inbound{ID: id, Name: fmt.Sprint("in", id), Protocol: inbound.AnyTLS, Port: int(24000 + id), Enabled: true, NodeAddress: addr, TLS: cert()}
	if mut != nil {
		mut(&in)
	}
	return in
}

// 入站自己的地址优先于全局地址；SNI 默认跟着它，手填的 SNI 与 Reality 的握手站点不受影响。
func TestLinksUseInboundAddress(t *testing.T) {
	tests := []struct {
		name string
		in   inbound.Inbound
		want []string // 链接里要有的
		deny []string // 链接里不该有的
	}{
		{"own address", anytls(1, "own.example.com", nil), []string{"@own.example.com:24001", "sni=own.example.com"}, []string{"node.example.com"}},
		{"falls back to the global address", anytls(2, "", nil), []string{"@node.example.com:24002", "sni=node.example.com"}, nil},
		{
			"explicit SNI wins over the address", anytls(3, "cdn.example.com", func(in *inbound.Inbound) { in.TLS.ServerName = "real.example.com" }),
			[]string{"@cdn.example.com:24003", "sni=real.example.com"}, []string{"sni=cdn.example.com"},
		},
		{"IPv6 address is bracketed and gives no SNI", anytls(4, "2001:db8::1", nil), []string{"@[2001:db8::1]:24004"}, []string{"sni="}},
		{
			"reality keeps the handshake server as SNI", inbound.Inbound{
				ID: 5, Name: "r", Protocol: inbound.VLESS, Port: 24005, Enabled: true, NodeAddress: "r.example.com",
				TLS: inbound.TLS{Mode: inbound.TLSReality, Reality: &inbound.Reality{HandshakeServer: "www.example.org", HandshakePort: 443, PublicKey: "pk"}},
			},
			[]string{"@r.example.com:24005", "sni=www.example.org"}, []string{"sni=r.example.com"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			links, err := linksFor(t, &fakeHosts{host: "node.example.com"}, tt.in)
			if err != nil || len(links) != 1 {
				t.Fatalf("links = %+v, %v", links, err)
			}
			for _, w := range tt.want {
				if !strings.Contains(links[0].URL, w) {
					t.Errorf("%s: missing %q", links[0].URL, w)
				}
			}
			for _, d := range tt.deny {
				if strings.Contains(links[0].URL, d) {
					t.Errorf("%s: unexpected %q", links[0].URL, d)
				}
			}
		})
	}
}

// 全局节点地址只在确有入站没有自己的地址时才取：都有就不取，取不到也不该失败。
func TestLinksResolveGlobalHostOnlyWhenNeeded(t *testing.T) {
	boom := errors.New("no host")

	hosts := &fakeHosts{err: boom}
	if _, err := linksFor(t, hosts, anytls(1, "a.example.com", nil), anytls(2, "b.example.com", nil)); err != nil || hosts.got != "" {
		t.Errorf("all inbounds have an address: err = %v, resolver called with %q; want no error and no call", err, hosts.got)
	}
	if _, err := linksFor(t, &fakeHosts{err: boom}, anytls(1, "a.example.com", nil), anytls(2, "", nil)); !errors.Is(err, boom) {
		t.Errorf("one inbound lacks an address: err = %v, want the resolver's error", err)
	}
}

func TestFillHost(t *testing.T) {
	boom := errors.New("no host")
	node := func(host string) Node { return Node{Host: host} }
	tests := []struct {
		name      string
		nodes     []Node
		getErr    error
		wantHosts []string
		wantCalls int
		wantErr   error
	}{
		{"all have an address", []Node{node("a"), node("b")}, nil, []string{"a", "b"}, 0, nil},
		{"fills only the empty ones, asks once", []Node{node("a"), node(""), node("")}, nil, []string{"a", "g", "g"}, 1, nil},
		{"none have an address", []Node{node(""), node("")}, nil, []string{"g", "g"}, 1, nil},
		{"no nodes", nil, nil, nil, 0, nil},
		{"resolver error leaves the nodes alone", []Node{node("a"), node("")}, boom, []string{"a", ""}, 1, boom},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			err := FillHost(tt.nodes, func() (string, error) {
				calls++
				return "g", tt.getErr
			})
			if !errors.Is(err, tt.wantErr) || calls != tt.wantCalls {
				t.Errorf("err = %v, calls = %d; want %v, %d", err, calls, tt.wantErr, tt.wantCalls)
			}
			for i, n := range tt.nodes {
				if n.Host != tt.wantHosts[i] {
					t.Errorf("node %d host = %q, want %q", i, n.Host, tt.wantHosts[i])
				}
			}
		})
	}
}

func TestNewServiceValidatesConfig(t *testing.T) {
	if _, err := NewService(Config{}); err == nil {
		t.Error("empty config accepted")
	}
}
