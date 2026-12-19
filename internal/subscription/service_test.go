package subscription

import (
	"context"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/rules"
	"github.com/KnifelfStudio/cantabox/internal/share"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

// fakeStore 是内存里的用户、入站与绑定；SetSubToken 真的改令牌，重置的效果能从 UserByToken 看出来。
type fakeStore struct {
	users    []user.User
	inbounds []inbound.Inbound
	bindings []user.Binding
	periods  map[int64]user.Period
	texts    map[string]string
}

func (f *fakeStore) Text(_ context.Context, key string) (string, error) { return f.texts[key], nil }
func (f *fakeStore) SetText(_ context.Context, key, text string) error {
	if f.texts == nil {
		f.texts = map[string]string{}
	}
	f.texts[key] = text
	return nil
}

func (f *fakeStore) UserByToken(_ context.Context, token string) (user.User, error) {
	for _, u := range f.users {
		if u.SubToken == token {
			return u, nil
		}
	}
	return user.User{}, user.ErrNotFound
}

func (f *fakeStore) Users(context.Context) ([]user.User, error)          { return f.users, nil }
func (f *fakeStore) Inbounds(context.Context) ([]inbound.Inbound, error) { return f.inbounds, nil }
func (f *fakeStore) Bindings(context.Context) ([]user.Binding, error)    { return f.bindings, nil }

func (f *fakeStore) Period(_ context.Context, id int64) (user.Period, error) {
	return f.periods[id], nil
}

func (f *fakeStore) SetSubToken(_ context.Context, id int64, token string) error {
	for i := range f.users {
		if f.users[i].ID == id {
			f.users[i].SubToken = token
			return nil
		}
	}
	return user.ErrNotFound
}

type fakeSettings struct {
	host, publicURL string
	err             error
}

func (f fakeSettings) NodeHost(context.Context, string) (string, error) { return f.host, f.err }
func (f fakeSettings) PublicURL(context.Context) (string, error)        { return f.publicURL, nil }

// unaddressedProfile 是带分流表的 Profile：规则集都已缓存，但没设置面板对外地址、给不出下载地址。
func unaddressedProfile(nodes []share.Node) Profile {
	sets := map[rules.Set]string{}
	for _, s := range rules.TableSets() {
		sets[s] = ""
	}
	return Profile{Nodes: nodes, RuleSets: sets, Table: rules.Table()}
}

func newStore() *fakeStore {
	return &fakeStore{
		users: []user.User{
			{ID: 1, Name: "alice", Enabled: true, SubToken: "tok-alice"},
			{ID: 2, Name: "bob", Enabled: false, SubToken: "tok-bob"},                                    // 管理员停用
			{ID: 3, Name: "carol", Enabled: true, Suspended: user.SuspendedQuota, SubToken: "tok-carol"}, // 超额暂停
			{ID: 4, Name: "dave", Enabled: true, SubToken: "tok-dave"},                                   // 没有绑定
		},
		inbounds: []inbound.Inbound{
			{ID: 10, Name: "hy2", Protocol: inbound.Hysteria2, Port: 24001, Enabled: true},
			{ID: 11, Name: "anytls", Protocol: inbound.AnyTLS, Port: 24002, Enabled: false}, // 停用的入站
			{ID: 12, Name: "trojan", Protocol: inbound.Trojan, Port: 24003, Enabled: true},
		},
		bindings: []user.Binding{
			{UserID: 1, InboundID: 10, Credential: user.Credential{Password: "a-hy2"}},
			{UserID: 3, InboundID: 10, Credential: user.Credential{Password: "c-hy2"}},
			{UserID: 1, InboundID: 11, Credential: user.Credential{Password: "a-anytls"}},
			{UserID: 2, InboundID: 12, Credential: user.Credential{Password: "b-trojan"}},
			{UserID: 1, InboundID: 12, Credential: user.Credential{Password: "a-trojan"}},
		},
	}
}

func newService(t *testing.T, st Store, set Settings) *Service {
	t.Helper()
	svc, err := NewService(Config{Store: st, Settings: set, RuleSets: rules.Cache{Dir: t.TempDir()}})
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func TestRender(t *testing.T) {
	tests := []struct {
		name    string
		token   string
		want    []string // 订阅里的节点（出站标签）；nil 且 wantErr 为空表示 200 但没有节点
		wantErr error
	}{
		{name: "active user gets the nodes of enabled inbounds", token: "tok-alice", want: []string{"hy2", "trojan"}},
		{name: "suspended user still gets real nodes", token: "tok-carol", want: []string{"hy2"}},
		{name: "user without bindings gets an empty subscription", token: "tok-dave"},
		{name: "disabled user looks like an unknown token", token: "tok-bob", wantErr: ErrNotFound},
		{name: "unknown token", token: "tok-nobody", wantErr: ErrNotFound},
		{name: "empty token", token: "", wantErr: ErrNotFound},
	}
	svc := newService(t, newStore(), fakeSettings{host: "node.example.com"})
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := svc.Render(context.Background(), Request{Token: tt.token, Host: "sub.example.com", Format: "sing-box"})
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr != nil {
				return
			}
			if got.ContentType != "application/json; charset=utf-8" {
				t.Errorf("content type = %q", got.ContentType)
			}
			nodes := nodeOutbounds(t, got.Body)
			if len(nodes) != len(tt.want) {
				t.Fatalf("nodes = %v, want %v", nodes, tt.want)
			}
			for i, tag := range tt.want {
				if nodes[i]["tag"] != tag || nodes[i]["server"] != "node.example.com" {
					t.Errorf("node %d = %v, want %q at node.example.com", i, nodes[i], tag)
				}
			}
		})
	}
}

func TestRenderPropagatesNodeHostError(t *testing.T) {
	boom := errors.New("no node address")
	svc := newService(t, newStore(), fakeSettings{err: boom})
	if _, err := svc.Render(context.Background(), Request{Token: "tok-alice", Format: "sing-box"}); !errors.Is(err, boom) {
		t.Errorf("err = %v, want %v", err, boom)
	}
	// 没有节点就用不着节点地址，取不到也不该失败。
	if _, err := svc.Render(context.Background(), Request{Token: "tok-dave"}); err != nil {
		t.Errorf("user without nodes: %v, want no error", err)
	}
}

// 入站自己的节点地址优先，没填的用全局地址。
func TestRenderUsesInboundAddress(t *testing.T) {
	st := newStore()
	st.inbounds[2].NodeAddress = "cdn.example.com" // trojan
	svc := newService(t, st, fakeSettings{host: "node.example.com"})
	got, err := svc.Render(context.Background(), Request{Token: "tok-alice", Format: "sing-box"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"hy2": "node.example.com", "trojan": "cdn.example.com"}
	for _, n := range nodeOutbounds(t, got.Body) {
		if n["server"] != want[n["tag"].(string)] {
			t.Errorf("node %v, want server %q", n, want[n["tag"].(string)])
		}
	}
}

// 全局节点地址只在确有启用的节点没有自己的地址时才取；停用的入站没地址不算。
func TestRenderResolvesGlobalHostOnlyWhenNeeded(t *testing.T) {
	boom := errors.New("no node address")
	st := newStore() // alice：hy2(10)、停用的 anytls(11)、trojan(12)
	st.inbounds[0].NodeAddress = "a.example.com"
	st.inbounds[2].NodeAddress = "b.example.com"
	svc := newService(t, st, fakeSettings{err: boom})
	if _, err := svc.Render(context.Background(), Request{Token: "tok-alice", Format: "sing-box"}); err != nil {
		t.Errorf("every enabled inbound has an address: err = %v, want none", err)
	}

	st.inbounds[2].NodeAddress = ""
	if _, err := svc.Render(context.Background(), Request{Token: "tok-alice", Format: "sing-box"}); !errors.Is(err, boom) {
		t.Errorf("trojan has no address: err = %v, want %v", err, boom)
	}
}

// 验收：重置后旧令牌立即失效，新令牌能用，且是新生成的随机串。
func TestReset(t *testing.T) {
	ctx := context.Background()
	st := newStore()
	svc := newService(t, st, fakeSettings{host: "node.example.com"})
	if err := svc.Reset(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Render(ctx, Request{Token: "tok-alice"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("old token after reset: %v, want ErrNotFound", err)
	}
	fresh := st.users[0].SubToken
	if len(fresh) != 32 || fresh == "tok-alice" {
		t.Errorf("new token = %q, want 32 random characters", fresh)
	}
	if got, err := svc.Render(ctx, Request{Token: fresh, Format: "sing-box"}); err != nil || len(got.Body) == 0 {
		t.Errorf("new token: %q, %v", got.Body, err)
	}
	if err := svc.Reset(ctx, 1); err != nil || st.users[0].SubToken == fresh {
		t.Errorf("a second reset did not change the token: %v", err)
	}
	if err := svc.Reset(ctx, 99); !errors.Is(err, user.ErrNotFound) {
		t.Errorf("Reset(unknown) = %v, want user.ErrNotFound", err)
	}
}

func TestURLs(t *testing.T) {
	tests := []struct {
		name, publicURL, want string
	}{
		{"public URL set", "https://panel.example.com", "https://panel.example.com/sub/tok-alice"},
		{"no public URL: a path the browser resolves against its own origin", "", "/sub/tok-alice"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := newService(t, newStore(), fakeSettings{publicURL: tt.publicURL}).URLs(context.Background(), "/sub/")
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 4 || got[1] != tt.want {
				t.Errorf("URLs = %v, want user 1 at %q", got, tt.want)
			}
		})
	}
}

// 响应头与用户的流量、配额、到期一致；不限量、不过期写 0；已到重置日但还没清零的累计按零报；
// 被暂停的用户同样带头（客户端靠它显示用尽/到期）。
func TestRenderHeaders(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	expires := time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC)
	st := newStore()
	st.users[0].QuotaBytes, st.users[0].ExpiresAt, st.users[0].ResetDay = 100<<30, &expires, 1
	st.periods = map[int64]user.Period{
		1: {Used: 5, Up: 2, Down: 3, Since: now.Add(-time.Hour)},
		// carol 超额暂停：配额 1000，已用 1500，没有重置日。
		3: {Used: 1500, Up: 500, Down: 1000, Since: now.Add(-48 * time.Hour)},
	}
	st.users[2].QuotaBytes = 1000
	// dave 没有流量记录、不限量、不过期。
	svc, err := NewService(Config{Store: st, Settings: fakeSettings{host: "n.example.com"}, RuleSets: rules.Cache{Dir: t.TempDir()},
		Now: func() time.Time { return now }, Loc: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		token, userinfo string
	}{
		{"tok-alice", "upload=2; download=3; total=107374182400; expire=" + strconv.FormatInt(expires.Unix(), 10)},
		{"tok-carol", "upload=500; download=1000; total=1000; expire=0"},
		{"tok-dave", "upload=0; download=0; total=0; expire=0"},
	}
	for _, tt := range tests {
		t.Run(tt.token, func(t *testing.T) {
			got, err := svc.Render(context.Background(), Request{Token: tt.token})
			if err != nil {
				t.Fatal(err)
			}
			if got.Headers["Subscription-Userinfo"] != tt.userinfo {
				t.Errorf("Subscription-Userinfo = %q, want %q", got.Headers["Subscription-Userinfo"], tt.userinfo)
			}
			if got.Headers["Profile-Update-Interval"] != "24" {
				t.Errorf("Profile-Update-Interval = %q", got.Headers["Profile-Update-Interval"])
			}
		})
	}

	// 累计的起点早于最近一次重置日（11 月 1 日）：清零还没跑，按零报。
	st.periods[1] = user.Period{Used: 5, Up: 2, Down: 3, Since: time.Date(2026, 10, 15, 0, 0, 0, 0, time.UTC)}
	got, err := svc.Render(context.Background(), Request{Token: "tok-alice"})
	if err != nil || !strings.HasPrefix(got.Headers["Subscription-Userinfo"], "upload=0; download=0; total=") {
		t.Errorf("stale period = %q, %v; want zero usage", got.Headers["Subscription-Userinfo"], err)
	}
}

// 详情页的用量与状态和 Subscription-Userinfo 同一个口径；停用与不存在的令牌一样拿不到。
func TestInfo(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	expires := time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC)
	st := newStore()
	st.users[0].QuotaBytes, st.users[0].ExpiresAt, st.users[0].ResetDay = 100<<30, &expires, 1
	st.users[2].QuotaBytes = 1000
	st.periods = map[int64]user.Period{
		1: {Used: 5, Up: 2, Down: 3, Since: now.Add(-time.Hour)},
		3: {Used: 1500, Up: 500, Down: 1000, Since: now.Add(-48 * time.Hour)},
	}
	svc, err := NewService(Config{Store: st, Settings: fakeSettings{}, RuleSets: rules.Cache{Dir: t.TempDir()},
		Now: func() time.Time { return now }, Loc: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	check := func(token string, want Info) {
		t.Helper()
		got, err := svc.Info(context.Background(), token)
		if err != nil {
			t.Fatalf("%s: %v", token, err)
		}
		gotExp, wantExp := got.ExpiresAt, want.ExpiresAt
		got.ExpiresAt, want.ExpiresAt = nil, nil
		if got != want || (gotExp == nil) != (wantExp == nil) || (gotExp != nil && !gotExp.Equal(*wantExp)) {
			t.Errorf("%s: Info = %+v (expires %v), want %+v (expires %v)", token, got, gotExp, want, wantExp)
		}
	}
	check("tok-alice", Info{Name: "alice", State: user.StateActive, Up: 2, Down: 3, QuotaBytes: 100 << 30, ExpiresAt: &expires, ResetDay: 1})
	check("tok-carol", Info{Name: "carol", State: user.StateExhausted, Up: 500, Down: 1000, QuotaBytes: 1000})
	// 累计的起点早于最近一次重置日（11 月 1 日）：清零还没跑，按零报。
	st.periods[1] = user.Period{Used: 5, Up: 2, Down: 3, Since: time.Date(2026, 10, 15, 0, 0, 0, 0, time.UTC)}
	check("tok-alice", Info{Name: "alice", State: user.StateActive, QuotaBytes: 100 << 30, ExpiresAt: &expires, ResetDay: 1})

	for _, token := range []string{"tok-bob", "nope", ""} {
		if _, err := svc.Info(context.Background(), token); !errors.Is(err, ErrNotFound) {
			t.Errorf("Info(%q) err = %v, want ErrNotFound", token, err)
		}
	}
}

// Valid 只回答令牌能不能用（详情页的每个资源文件都要问一次），与 Render、Info 的判定一致。
func TestValid(t *testing.T) {
	svc := newService(t, newStore(), fakeSettings{})
	for _, tc := range []struct {
		token string
		ok    bool
	}{{"tok-alice", true}, {"tok-carol", true}, {"tok-bob", false}, {"nope", false}, {"", false}} {
		err := svc.Valid(context.Background(), tc.token)
		if tc.ok && err != nil || !tc.ok && !errors.Is(err, ErrNotFound) {
			t.Errorf("Valid(%q) = %v, want ok=%v", tc.token, err, tc.ok)
		}
	}
}

// 配置名进响应头前要保证安全：换行、引号、分号、非 ASCII 都不能让头被截断或注入新头。
func TestHeaderProfileName(t *testing.T) {
	tests := []struct {
		name, title, disposition string
	}{
		{"alice", "alice", "attachment; filename*=UTF-8''alice"},
		{"my sub", "my sub", "attachment; filename*=UTF-8''my%20sub"},
		{"张三", "base64:" + base64.StdEncoding.EncodeToString([]byte("张三")), "attachment; filename*=UTF-8''%E5%BC%A0%E4%B8%89"},
		{"", "subscription", "attachment; filename*=UTF-8''subscription"},
		{"a\r\nSet-Cookie: x=1", "base64:" + base64.StdEncoding.EncodeToString([]byte("a\r\nSet-Cookie: x=1")), "attachment; filename*=UTF-8''a%0D%0ASet-Cookie%3A%20x%3D1"},
		{`a"; filename="evil`, `a"; filename="evil`, "attachment; filename*=UTF-8''a%22%3B%20filename%3D%22evil"},
		{"bad\xffutf8", "base64:" + base64.StdEncoding.EncodeToString([]byte("bad\xffutf8")), "attachment; filename*=UTF-8''bad%EF%BF%BDutf8"},
	}
	for _, tt := range tests {
		h := responseHeaders(Info{Name: tt.name})
		if h["Profile-Title"] != tt.title || h["Content-Disposition"] != tt.disposition {
			t.Errorf("name %q: title %q, disposition %q; want %q, %q", tt.name, h["Profile-Title"], h["Content-Disposition"], tt.title, tt.disposition)
		}
		for k, v := range h {
			if strings.ContainsAny(v, "\r\n") {
				t.Errorf("name %q: header %s contains a line break: %q", tt.name, k, v)
			}
		}
	}
}

// 令牌无效时，响应与格式参数、UA 无关；令牌有效时，认不出的格式参数不报错（否则两者可区分）。
func TestRenderFormatDoesNotLeakTokenValidity(t *testing.T) {
	svc := newService(t, newStore(), fakeSettings{host: "n.example.com"})
	for _, format := range []string{"", "clash", "sing-box", "v2ray", "nope", "CLASH"} {
		for _, ua := range []string{"", "v2rayN/7", "clash-verge/v2", "sing-box 1.9", "curl/8"} {
			for _, tok := range []string{"tok-nobody", "tok-bob"} { // 不存在、被停用
				if _, err := svc.Render(context.Background(), Request{Token: tok, Format: format, UserAgent: ua}); !errors.Is(err, ErrNotFound) {
					t.Errorf("token %s format %q ua %q: err = %v, want ErrNotFound", tok, format, ua, err)
				}
			}
			if _, err := svc.Render(context.Background(), Request{Token: "tok-alice", Format: format, UserAgent: ua}); err != nil {
				t.Errorf("valid token with format %q ua %q: %v", format, ua, err)
			}
		}
	}
}

// 渲染器判断"能不能表示"时，节点地址已经填好（2.4 复核）。
type hostSpy struct{ seen *[]string }

func (h hostSpy) Unsupported(n share.Node) string {
	*h.seen = append(*h.seen, n.Host)
	return ""
}
func (hostSpy) Render(Profile) ([]byte, error) { return nil, nil }
func (hostSpy) ContentType() string            { return "text/plain" }
func (hostSpy) RuleSetFormat() rules.Format    { return rules.SRS }

func TestUnsupportedSeesNodeHost(t *testing.T) {
	var seen []string
	renderers["spy"], formatNames["spy"] = hostSpy{&seen}, "spy"
	defer func() { delete(renderers, "spy"); delete(formatNames, "spy") }()
	svc := newService(t, newStore(), fakeSettings{host: "node.example.com"})
	if _, err := svc.Render(context.Background(), Request{Token: "tok-alice", Host: "sub.example.com", Format: "spy"}); err != nil {
		t.Fatal(err)
	}
	if len(seen) == 0 {
		t.Fatal("Unsupported was never called")
	}
	for _, h := range seen {
		if h != "node.example.com" {
			t.Errorf("Unsupported saw host %q", h)
		}
	}
}
