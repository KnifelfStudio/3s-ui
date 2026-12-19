package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/conns"
	"github.com/KnifelfStudio/cantabox/internal/store"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

// 行取自 1.14.4 的真实输出（去掉时间与级别前缀之后，即 parseLogLine 的结果）。
func TestConnUsers(t *testing.T) {
	src := func(s string) netip.AddrPort { return netip.MustParseAddrPort(s) }
	tests := []struct {
		name  string
		lines []string
		tag   string
		src   netip.AddrPort
		want  string
	}{
		{"listener then user, same log id", []string{
			"[2238570576 0ms] inbound/vless[in-1]: inbound connection from 127.0.0.1:59068",
			"[192320934 0ms] inbound/vless[in-1]: inbound connection from 127.0.0.1:59067",
			"[192320934 1ms] inbound/vless[in-1]: [user-2] inbound connection to 127.0.0.1:21099",
			"[2238570576 1ms] inbound/vless[in-1]: [user-1] inbound connection to 127.0.0.1:21099",
			"[2238570576 1ms] outbound/direct[direct]: outbound connection to 127.0.0.1:21099",
		}, "in-1", src("127.0.0.1:59068"), "user-1"},
		{"the other connection", []string{
			"[2238570576 0ms] inbound/vless[in-1]: inbound connection from 127.0.0.1:59068",
			"[192320934 0ms] inbound/vless[in-1]: inbound connection from 127.0.0.1:59067",
			"[192320934 1ms] inbound/vless[in-1]: [user-2] inbound connection to 127.0.0.1:21099",
		}, "in-1", src("127.0.0.1:59067"), "user-2"},
		{"udp over QUIC", []string{
			"[11 0ms] inbound/hysteria2[in-3]: inbound packet connection from [2001:db8::1]:4433",
			"[11 0ms] inbound/hysteria2[in-3]: [user-7] inbound packet connection to 8.8.8.8:53",
		}, "in-3", src("[2001:db8::1]:4433"), "user-7"},
		{"naive has both on one line", []string{
			"[5 0ms] inbound/naive[in-4]: [user-9] inbound connection from 203.0.113.5:5000",
		}, "in-4", src("203.0.113.5:5000"), "user-9"},
		{"vless packetaddr", []string{
			"[6 0ms] inbound/vless[in-1]: inbound connection from 203.0.113.5:6000",
			"[6 1ms] inbound/vless[in-1]: [user-3] inbound packet addr connection",
		}, "in-1", src("203.0.113.5:6000"), "user-3"},
		{"IPv4-mapped source in the log", []string{
			"[8 0ms] inbound/trojan[in-2]: inbound connection from [::ffff:198.51.100.7]:7000",
			"[8 0ms] inbound/trojan[in-2]: [user-4] inbound connection to example.com:443",
		}, "in-2", src("198.51.100.7:7000"), "user-4"},
		{"same source on another inbound is not the same connection", []string{
			"[9 0ms] inbound/vless[in-1]: inbound connection from 203.0.113.5:8000",
			"[9 0ms] inbound/vless[in-1]: [user-5] inbound connection to example.com:443",
		}, "in-2", src("203.0.113.5:8000"), ""},
		{"user line without a source", []string{
			"[10 0ms] inbound/vless[in-1]: [user-5] inbound connection to example.com:443",
		}, "in-1", src("203.0.113.5:8000"), ""},
		{"user names are the panel's user names, spaces and brackets included", []string{
			"[12 0ms] inbound/vless[in-1]: inbound connection from 203.0.113.5:9000",
			"[12 0ms] inbound/vless[in-1]: [张 三[1] inbound connection to example.com:443",
		}, "in-1", src("203.0.113.5:9000"), "张 三[1"},
		{"errors are not connections", []string{
			"[13 0ms] inbound/vless[in-1]: process connection from 203.0.113.5:9100: EOF",
		}, "in-1", src("203.0.113.5:9100"), ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			u := NewConnUsers()
			for _, l := range tt.lines {
				u.Observe(l)
			}
			if got := u.lookup(tt.tag, tt.src); got != tt.want {
				t.Errorf("lookup(%s, %s) = %q, want %q", tt.tag, tt.src, got, tt.want)
			}
		})
	}
}

// 表有界，但被读到的键会被提回当前一代：一直有人看的长连接不会被新连接挤掉。
func TestGenMapKeepsWhatIsRead(t *testing.T) {
	g := newGenMap[int, int](4)
	g.put(0, 0)
	for i := 1; i < 20; i++ {
		g.put(i, i)
		if _, ok := g.get(0); !ok {
			t.Fatalf("key read after every write was evicted at %d", i)
		}
	}
	if _, ok := g.get(1); ok {
		t.Error("an old key that was never read is still there")
	}
	if n := len(g.cur) + len(g.old); n > 8 {
		t.Errorf("%d entries, want at most two generations of 4", n)
	}
}

// Clash API 的一项，取自 1.14.4 的真实响应。
const clashSample = `{"connections":[
 {"chains":["direct"],"download":112,"id":"df7fb6ce-8c62-4847-89c7-e791fdb5009e",
  "metadata":{"destinationIP":"127.0.0.1","destinationPort":"21099","dnsMode":"normal","host":"","network":"tcp","processPath":"","sourceIP":"127.0.0.1","sourcePort":"59068","type":"vless/in-1"},
  "rule":"final","rulePayload":"","start":"2026-11-22T19:57:21.842664+08:00","upload":79},
 {"chains":["hk","proxy"],"download":0,"id":"ecee48d5-3783-402a-a820-73c84b98115a",
  "metadata":{"destinationIP":"","destinationPort":"443","host":"www.example.com","network":"udp","sourceIP":"::ffff:198.51.100.7","sourcePort":"7000","type":"hysteria2/in-3"},
  "start":"2026-11-22T19:57:22+08:00","upload":5}],"downloadTotal":112,"memory":1,"uploadTotal":84}`

func TestToConns(t *testing.T) {
	var body struct {
		Connections []clashConn `json:"connections"`
	}
	if err := json.Unmarshal([]byte(clashSample), &body); err != nil {
		t.Fatal(err)
	}
	users := map[string]int64{"in-1|127.0.0.1:59068": 1}
	got := toConns(body.Connections, func(tag string, src netip.AddrPort) int64 { return users[connKey(tag, src)] })
	start := func(s string) time.Time { v, _ := time.Parse(time.RFC3339Nano, s); return v }
	want := []conns.Conn{
		{ID: "df7fb6ce-8c62-4847-89c7-e791fdb5009e", Network: "tcp", InboundID: 1, UserID: 1, Source: netip.MustParseAddrPort("127.0.0.1:59068"),
			Destination: "127.0.0.1:21099", Outbound: "direct", Start: start("2026-11-22T19:57:21.842664+08:00"), Up: 79, Down: 112},
		{ID: "ecee48d5-3783-402a-a820-73c84b98115a", Network: "udp", InboundID: 3, Source: netip.MustParseAddrPort("198.51.100.7:7000"),
			Destination: "www.example.com:443", Outbound: "hk", Start: start("2026-11-22T19:57:22+08:00"), Up: 5},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d conns", len(got))
	}
	for i := range want {
		if !got[i].Start.Equal(want[i].Start) {
			t.Errorf("[%d] start = %v, want %v", i, got[i].Start, want[i].Start)
		}
		got[i].Start, want[i].Start = time.Time{}, time.Time{}
		if !reflect.DeepEqual(got[i], want[i]) {
			t.Errorf("[%d]\n got %+v\nwant %+v", i, got[i], want[i])
		}
	}
}

// Builder 只在核心带 with_clash_api 且端口与密钥都在时写 clash_api；V2Ray API 与它互不影响。
func TestBuilderClashAPISection(t *testing.T) {
	ctx := context.Background()
	db := newBuilderDB(t)
	section := func(f Features) map[string]json.RawMessage {
		t.Helper()
		out, err := Builder{}.Build(ctx, db, f)
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Experimental map[string]json.RawMessage `json:"experimental"`
		}
		if err := json.Unmarshal(out, &doc); err != nil {
			t.Fatal(err)
		}
		return doc.Experimental
	}
	kv := store.NewSettings(db)
	if got := section(Features{ClashAPI: true}); got != nil {
		t.Errorf("without port and secret: %s, want no experimental section", got)
	}
	if err := kv.Set(ctx, SettingClashAPIPort, "38005"); err != nil {
		t.Fatal(err)
	}
	if got := section(Features{ClashAPI: true}); got != nil {
		t.Errorf("without a secret: %s, want no experimental section", got)
	}
	if err := kv.Set(ctx, SettingClashAPISecret, "s3cret"); err != nil {
		t.Fatal(err)
	}
	// 核心没编译它：写了 sing-box 会拒绝启动。
	if got := section(Features{}); got != nil {
		t.Errorf("for a core without the API: %s, want no experimental section", got)
	}
	got := section(Features{ClashAPI: true})
	var api clashAPI
	if err := json.Unmarshal(got["clash_api"], &api); err != nil || api != (clashAPI{ExternalController: "127.0.0.1:38005", Secret: "s3cret"}) || got["v2ray_api"] != nil {
		t.Errorf("clash_api only: %s", got)
	}
	if err := kv.Set(ctx, SettingStatsPort, "38004"); err != nil {
		t.Fatal(err)
	}
	if got := section(Features{V2RayAPI: true, ClashAPI: true}); got["clash_api"] == nil || got["v2ray_api"] == nil {
		t.Errorf("both: %s", got)
	}
	if got := section(Features{V2RayAPI: true}); got["clash_api"] != nil || got["v2ray_api"] == nil {
		t.Errorf("v2ray_api only: %s", got)
	}
}

// fakeClash 是 Clash API 的连接接口：要求密钥，记下断开了哪些。
type fakeClash struct {
	mu     sync.Mutex
	body   string
	status int
	closed []string
}

func (f *fakeClash) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer s3cret" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if f.status != 0 {
		w.WriteHeader(f.status)
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/connections":
		_, _ = w.Write([]byte(f.body))
	case r.Method == http.MethodDelete:
		f.closed = append(f.closed, r.URL.Path)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func TestConnSource(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, testHealth, nil)
	clash := &fakeClash{body: clashSample}
	srv := httptest.NewServer(clash)
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	kv := store.NewSettings(f.db)
	users := NewConnUsers()
	src := NewConnSource(f.mgr, users)

	// 假核心读得出版本，但没有 with_clash_api：确实不支持。
	if _, err := src.Connections(ctx); !errors.Is(err, conns.ErrUnsupported) {
		t.Errorf("core without the tag: %v, want ErrUnsupported", err)
	}
	if err := kv.Set(ctx, SettingBinaryPath, fakeVersionBinary(t, t.TempDir(), "1.14.4", "with_clash_api")); err != nil {
		t.Fatal(err)
	}
	if _, err := src.Connections(ctx); !errors.Is(err, conns.ErrUnsupported) {
		t.Errorf("no port and secret yet: %v, want ErrUnsupported", err)
	}
	if err := kv.Set(ctx, SettingClashAPIPort, u.Port()); err != nil {
		t.Fatal(err)
	}
	if err := kv.Set(ctx, SettingClashAPISecret, "s3cret"); err != nil {
		t.Fatal(err)
	}
	if _, err := src.Connections(ctx); !errors.Is(err, conns.ErrNotRunning) {
		t.Errorf("core stopped: %v, want ErrNotRunning", err)
	}

	f.startWith(fakeOpts{})
	alice, err := store.NewUsers(f.db).Create(ctx, user.User{Name: "alice", Enabled: true, SubToken: "t", CreatedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	users.Observe("[1 0ms] inbound/vless[in-1]: inbound connection from 127.0.0.1:59068")
	users.Observe("[1 0ms] inbound/vless[in-1]: [alice] inbound connection to 127.0.0.1:21099")
	list, err := src.Connections(ctx)
	if err != nil || len(list) != 2 || list[0].UserID != alice.ID || list[1].UserID != 0 {
		t.Fatalf("Connections = %+v, %v", list, err)
	}

	if err := src.Close(ctx, list[0].ID); err != nil {
		t.Fatal(err)
	}
	// id 会拼进路径：不是 uuid 的一律当作不存在，请求根本不发出去。
	if err := src.Close(ctx, "../configs"); !errors.Is(err, conns.ErrNotFound) {
		t.Errorf("Close(../configs) = %v, want ErrNotFound", err)
	}
	if want := []string{"/connections/" + list[0].ID}; !reflect.DeepEqual(clash.closed, want) {
		t.Errorf("closed %v, want %v", clash.closed, want)
	}

	clash.status = http.StatusUnauthorized
	if _, err := src.Connections(ctx); err == nil || errors.Is(err, conns.ErrNotRunning) {
		t.Errorf("rejected secret = %v, want a plain error", err)
	}
	// 接口连不上而核心仍是同一个进程：如实报错，不假装"没在运行"。
	srv.Close()
	if _, err := src.Connections(ctx); err == nil || errors.Is(err, conns.ErrNotRunning) {
		t.Errorf("API down = %v, want a plain error", err)
	}
}
