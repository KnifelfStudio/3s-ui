package core

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/store"
	"github.com/KnifelfStudio/cantabox/internal/traffic"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

func TestParseFeatures(t *testing.T) {
	tests := []struct {
		name, out string
		want      Features
	}{
		{"self-built core", "sing-box version 1.14.4\n\nEnvironment: go1.27.4 darwin/arm64\nTags: with_v2ray_api,with_quic,with_utls,with_clash_api\nCGO: enabled\n", Features{V2RayAPI: true, ClashAPI: true}},
		{"official release", "sing-box version 1.14.4\n\nEnvironment: go1.26.10 darwin/arm64\nTags: with_gvisor,with_quic,with_dhcp,with_wireguard,with_utls,with_acme,with_clash_api\nRevision: c005f35\n", Features{ClashAPI: true}},
		{"tag as a substring of another is not a match", "Tags: with_v2ray_api_extra,x_with_v2ray_api\n", Features{}},
		{"spaces after commas", "Tags: with_quic, with_v2ray_api\n", Features{V2RayAPI: true}},
		{"no tags line", "sing-box version 1.14.4\n", Features{}},
		{"empty", "", Features{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := parseFeatures(tt.out); got != tt.want {
				t.Errorf("parseFeatures = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// 与 sing-box 的 stats.proto 一致的编码，测试里用它造响应。
func pbString(num int, s string) []byte {
	return append(binary.AppendUvarint(binary.AppendUvarint(nil, uint64(num<<3|2)), uint64(len(s))), s...)
}

func pbVarint(num int, v uint64) []byte {
	return binary.AppendUvarint(binary.AppendUvarint(nil, uint64(num<<3)), v)
}

func pbBytes(num int, b []byte) []byte {
	return append(binary.AppendUvarint(binary.AppendUvarint(nil, uint64(num<<3|2)), uint64(len(b))), b...)
}

func pbStat(name string, value uint64) []byte {
	return pbBytes(1, append(pbString(1, name), pbVarint(2, value)...))
}

func grpcFrame(msg []byte) []byte {
	return append(binary.BigEndian.AppendUint32([]byte{0}, uint32(len(msg))), msg...)
}

func TestDecodeQueryStats(t *testing.T) {
	big := uint64(5) << 40 // 超过 32 位：几 TB 的流量也要读对
	tests := []struct {
		name    string
		msg     []byte
		want    map[string]int64
		wantErr bool
	}{
		{"two counters", append(pbStat("user>>>user-1>>>traffic>>>uplink", 100), pbStat("user>>>user-1>>>traffic>>>downlink", 2500)...),
			map[string]int64{"user>>>user-1>>>traffic>>>uplink": 100, "user>>>user-1>>>traffic>>>downlink": 2500}, false},
		{"large value", pbStat("u", big), map[string]int64{"u": int64(big)}, false},
		{"zero value is omitted on the wire", pbBytes(1, pbString(1, "idle")), map[string]int64{"idle": 0}, false},
		{"empty response", nil, map[string]int64{}, false},
		{"unknown fields are skipped", append(pbVarint(7, 1), pbStat("a", 1)...), map[string]int64{"a": 1}, false},
		{"unknown fixed-width field inside a stat", pbBytes(1, append(append(pbString(1, "a"), 0x19, 1, 2, 3, 4, 5, 6, 7, 8), pbVarint(2, 9)...)), map[string]int64{"a": 9}, false},
		{"truncated length", []byte{0x0a, 0x10, 'x'}, nil, true},
		{"truncated varint", []byte{0x10, 0x80}, nil, true},
		{"group wire type", []byte{0x0b}, nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := decodeQueryStats(tt.msg)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestGRPCMessage(t *testing.T) {
	if m, err := grpcMessage(nil); err != nil || m != nil {
		t.Errorf("empty body = %v, %v, want no message and no error", m, err)
	}
	if m, err := grpcMessage(grpcFrame([]byte("hi"))); err != nil || string(m) != "hi" {
		t.Errorf("framed = %q, %v", m, err)
	}
	for name, body := range map[string][]byte{
		"short header":   {0, 0, 0},
		"compressed":     {1, 0, 0, 0, 0},
		"length too big": {0, 0, 0, 0, 9, 'x'},
		"trailing data":  append(grpcFrame([]byte("a")), 'b'),
	} {
		if _, err := grpcMessage(body); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

// 用标准库的 h2c 服务器扮演核心的 gRPC 服务，验证请求格式、trailer 里的状态与响应解码。
func TestStatsClientQueryStats(t *testing.T) {
	respond := func(grpcStatus, message string, body []byte, trailersOnly bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != queryStatsPath || r.Header.Get("Content-Type") != "application/grpc" || r.ProtoMajor != 2 {
				t.Errorf("unexpected request %s %s %s HTTP/%d", r.Method, r.URL.Path, r.Header.Get("Content-Type"), r.ProtoMajor)
			}
			w.Header().Set("Content-Type", "application/grpc")
			if trailersOnly { // 出错时 gRPC 把状态放在响应头里
				w.Header().Set("Grpc-Status", grpcStatus)
				w.Header().Set("Grpc-Message", message)
				return
			}
			w.Header().Set("Trailer", "Grpc-Status, Grpc-Message")
			_, _ = w.Write(body)
			w.Header().Set("Grpc-Status", grpcStatus)
			w.Header().Set("Grpc-Message", message)
		}
	}
	body := grpcFrame(append(pbStat("user>>>user-1>>>traffic>>>uplink", 7), pbStat("user>>>user-1>>>traffic>>>downlink", 9)...))
	tests := []struct {
		name    string
		handler http.HandlerFunc
		want    map[string]int64
		wantErr string
	}{
		{"ok", respond("0", "", body, false), map[string]int64{"user>>>user-1>>>traffic>>>uplink": 7, "user>>>user-1>>>traffic>>>downlink": 9}, ""},
		{"ok with no counters", respond("0", "", nil, false), map[string]int64{}, ""},
		{"grpc error in trailers", respond("13", "boom", nil, false), nil, "grpc status \"13\""},
		{"grpc error in headers only", respond("12", "unimplemented", nil, true), nil, "grpc status \"12\""},
		{"no status at all", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(body) }, nil, "grpc status \"\""},
		{"http error", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }, nil, "HTTP 500"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewUnstartedServer(tt.handler)
			var p http.Protocols
			p.SetUnencryptedHTTP2(true)
			srv.Config.Protocols = &p
			srv.Start()
			defer srv.Close()

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			got, err := newStatsClient(5*time.Second).QueryStats(ctx, strings.TrimPrefix(srv.URL, "http://"))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %v, %v; want %v", got, err, tt.want)
			}
		})
	}
}

func TestSamplesFromCounters(t *testing.T) {
	got := samplesFromCounters(map[string]int64{
		"user>>>user-1>>>traffic>>>uplink":   10,
		"user>>>user-1>>>traffic>>>downlink": 20,
		"user>>>user-2>>>traffic>>>downlink": 5,  // 只有一个方向
		"user>>>stranger>>>traffic>>>uplink": 99, // 不是面板的用户
		"inbound>>>in-1>>>traffic>>>uplink":  99, // 不是用户计数器
		"user>>>user-3>>>other>>>uplink":     99,
		"user>>>user-4>>>traffic>>>sideways": 99, // 未知方向不会凭空造出 0 字节的用户之外的数据
	}, map[string]int64{"user-1": 1, "user-2": 2, "user-3": 3, "user-4": 4})
	sort.Slice(got, func(i, j int) bool { return got[i].UserID < got[j].UserID })
	want := []traffic.Sample{
		{UserID: 1, Counter: traffic.Counter{Up: 10, Down: 20}},
		{UserID: 2, Counter: traffic.Counter{Down: 5}},
		{UserID: 4},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

// Builder 只在核心支持且已分配端口时写 v2ray_api，统计的是所有有凭据可用的用户。
func TestBuilderStatsSection(t *testing.T) {
	ctx := context.Background()
	db := newBuilderDB(t)
	in, err := store.NewInbounds(db).Create(ctx, func() inbound.Inbound {
		i := normalized(t, inbound.Inbound{Name: "v", Protocol: inbound.VMess, Port: 20001})
		i.ID = 0
		return i
	}())
	if err != nil {
		t.Fatal(err)
	}
	users := store.NewUsers(db)
	mk := func(name string, enabled bool) int64 {
		u, err := users.Create(ctx, user.User{Name: name, Enabled: enabled, SubToken: name, CreatedAt: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		if err := users.Bind(ctx, u.ID, in.ID, user.Credential{UUID: "x"}); err != nil {
			t.Fatal(err)
		}
		return u.ID
	}
	// 名称故意与 id 逆序：用户按 id 排，不是按名称。
	mk("z", true)
	mk("a", true)
	mk("off", false)

	section := func(f Features) *struct {
		V2RayAPI *struct {
			Listen string `json:"listen"`
			Stats  struct {
				Enabled bool     `json:"enabled"`
				Users   []string `json:"users"`
			} `json:"stats"`
		} `json:"v2ray_api"`
	} {
		t.Helper()
		out, err := Builder{}.Build(ctx, db, f)
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Experimental *struct {
				V2RayAPI *struct {
					Listen string `json:"listen"`
					Stats  struct {
						Enabled bool     `json:"enabled"`
						Users   []string `json:"users"`
					} `json:"stats"`
				} `json:"v2ray_api"`
			} `json:"experimental"`
		}
		if err := json.Unmarshal(out, &doc); err != nil {
			t.Fatal(err)
		}
		return doc.Experimental
	}

	// 核心支持，但还没有分配端口：没有这一节。
	if got := section(Features{V2RayAPI: true}); got != nil {
		t.Errorf("without a stats port: %+v, want no experimental section", got)
	}
	if err := store.NewSettings(db).Set(ctx, SettingStatsPort, "38004"); err != nil {
		t.Fatal(err)
	}
	// 端口有了，但核心不支持（官方发行版）：写了 sing-box 会拒绝启动，所以不能写。
	if got := section(Features{}); got != nil {
		t.Errorf("for a core without the API: %+v, want no experimental section", got)
	}
	got := section(Features{V2RayAPI: true})
	if got == nil || got.V2RayAPI == nil {
		t.Fatal("no v2ray_api section for a supporting core with a port")
	}
	if got.V2RayAPI.Listen != "127.0.0.1:38004" || !got.V2RayAPI.Stats.Enabled {
		t.Errorf("v2ray_api = %+v", got.V2RayAPI)
	}
	if want := []string{"z", "a"}; !reflect.DeepEqual(got.V2RayAPI.Stats.Users, want) {
		t.Errorf("tracked users = %v, want %v (enabled users only, in id order)", got.V2RayAPI.Stats.Users, want)
	}

	// 没有任何用户时是 []，不是 null。
	if _, err := db.ExecContext(ctx, "DELETE FROM users"); err != nil {
		t.Fatal(err)
	}
	out, _ := Builder{}.Build(ctx, db, Features{V2RayAPI: true})
	if !strings.Contains(string(out), `"users": []`) {
		t.Errorf("no users must be encoded as []:\n%s", out)
	}
	again, _ := Builder{}.Build(ctx, db, Features{V2RayAPI: true})
	if string(again) != string(out) {
		t.Error("Build is not deterministic")
	}
}

// 核心进程活着却不应答：读取要在超时后失败，而不是把采集器永远卡住。
func TestStatsClientTimesOut(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	var p http.Protocols
	p.SetUnencryptedHTTP2(true)
	srv.Config.Protocols = &p
	srv.Start()
	defer srv.Close()
	defer close(release)

	start := time.Now()
	_, err := newStatsClient(100*time.Millisecond).QueryStats(context.Background(), strings.TrimPrefix(srv.URL, "http://"))
	if err == nil {
		t.Fatal("QueryStats against a silent server succeeded")
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("took %v to give up", d)
	}
}

// "没装核心 / 读不出版本"不等于"核心不支持统计"：前者不能叫用户去换核心，生成配置时也不能当成没有能力。
func TestStatsSourceReadinessAndProbeFailure(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, testHealth, nil)
	src := NewStatsSource(f.mgr)
	setBin := func(path string) {
		t.Helper()
		if _, err := f.db.ExecContext(ctx, "UPDATE settings SET value = ? WHERE key = ?", path, SettingBinaryPath); err != nil {
			t.Fatal(err)
		}
	}

	// 假核心读得出版本，但没有 with_v2ray_api：确实不支持。
	if err := src.Ready(ctx); !errors.Is(err, traffic.ErrUnsupported) {
		t.Errorf("core without the tag: Ready = %v, want ErrUnsupported", err)
	}

	setBin(filepath.Join(t.TempDir(), "missing"))
	if err := src.Ready(ctx); !errors.Is(err, traffic.ErrNotRunning) {
		t.Errorf("not installed: Ready = %v, want ErrNotRunning", err)
	}

	broken := filepath.Join(t.TempDir(), "sing-box")
	if err := os.WriteFile(broken, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	setBin(broken)
	if err := src.Ready(ctx); !errors.Is(err, traffic.ErrNotRunning) {
		t.Errorf("version unreadable: Ready = %v, want ErrNotRunning", err)
	}
	// 同一个二进制上生成配置也必须失败：静默按"没有能力"生成，会让核心重启后不再有统计。
	if err := f.mgr.Apply(ctx, f.db); err == nil || !strings.Contains(err.Error(), "probe sing-box") {
		t.Errorf("Apply with an unreadable version = %v, want a probe error", err)
	}
}
