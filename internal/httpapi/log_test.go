package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/core"
	"github.com/KnifelfStudio/cantabox/internal/logbuf"
)

// fakeLogs 用真实的缓冲区（规则在 logbuf 里测），级别的校验与 app 的实现一致，只是不碰数据库与核心。
type fakeLogs struct {
	panel, core *logbuf.Ring

	mu               sync.Mutex
	panelLvl, coreLv logbuf.Level
	sets             int   // SetLevels 成功的次数
	err              error // 非 nil 时 SetLevels 返回它（如核心拒绝）
}

func newFakeLogs() *fakeLogs {
	return &fakeLogs{panel: logbuf.NewRing(50, 2), core: logbuf.NewRing(50, 2), panelLvl: logbuf.LevelInfo, coreLv: logbuf.LevelInfo}
}

func (f *fakeLogs) Ring(source string) *logbuf.Ring {
	switch source {
	case "panel":
		return f.panel
	case "core":
		return f.core
	}
	return nil
}

func (f *fakeLogs) Levels(context.Context) (logbuf.Level, logbuf.Level, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.panelLvl, f.coreLv, nil
}

func (f *fakeLogs) SetLevels(_ context.Context, panel, coreLevel logbuf.Level) error {
	if _, err := panel.Slog(); err != nil {
		return err
	}
	if err := core.CheckLogLevel(coreLevel); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.panelLvl, f.coreLv = panel, coreLevel
	f.sets++
	return nil
}

func TestLogRoutesNeedSession(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	_, token := hn.createToken(t, cookie, "ci")
	for _, r := range []struct{ method, path, body string }{
		{"GET", "/logs?source=core", ""},
		{"GET", "/logs/stream?source=core", ""},
		{"GET", "/logs/settings", ""},
		{"PUT", "/logs/settings", `{"panel_level":"info","core_level":"info"}`},
	} {
		if rec := hn.do(r.method, apiPath+r.path, r.body); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without auth = %d", r.method, r.path, rec.Code)
		}
		if rec := hn.do(r.method, apiPath+r.path, r.body, withBearer(token)); rec.Code != http.StatusForbidden || errorCode(t, rec) != "session_required" {
			t.Errorf("%s %s with a token = %d %s", r.method, r.path, rec.Code, rec.Body)
		}
	}
}

func TestLogsSnapshot(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	for i, lvl := range []logbuf.Level{logbuf.LevelDebug, logbuf.LevelInfo, logbuf.LevelWarn, logbuf.LevelError} {
		hn.logs.core.Add(logbuf.Entry{Level: lvl, Text: fmt.Sprint("line", i)})
	}
	tests := []struct {
		query  string
		status int
		want   string // 各行的 text，逗号分隔
	}{
		{"source=core", 200, "line0,line1,line2,line3"},
		{"source=core&level=warn", 200, "line2,line3"},
		{"source=core&tail=2", 200, "line2,line3"},
		{"source=core&level=info&tail=1", 200, "line3"},
		{"source=core&tail=0", 200, ""},
		{"source=core&tail=999999", 200, "line0,line1,line2,line3"},
		{"source=panel", 200, ""},
		{"source=other", 400, ""},
		{"", 400, ""},
		{"source=core&level=loud", 400, ""},
		{"source=core&tail=-1", 400, ""},
		{"source=core&tail=x", 400, ""},
	}
	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			rec := hn.do("GET", apiPath+"/logs?"+tt.query, "", withCookie(cookie))
			if rec.Code != tt.status {
				t.Fatalf("status = %d %s", rec.Code, rec.Body)
			}
			if tt.status != 200 {
				if code := errorCode(t, rec); code != "invalid_input" {
					t.Errorf("code = %q", code)
				}
				return
			}
			v := decodeBody[struct {
				Entries []logEntryResponse `json:"entries"`
			}](t, rec)
			var got []string
			for _, e := range v.Entries {
				got = append(got, e.Text)
				if e.ID != hn.logs.core.ID(e.Seq) || e.Time.IsZero() || e.Level == "" {
					t.Errorf("entry = %+v", e)
				}
			}
			if strings.Join(got, ",") != tt.want || v.Entries == nil {
				t.Errorf("entries = %v, want %q", got, tt.want)
			}
			if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
				t.Errorf("Cache-Control = %q", cc)
			}
		})
	}
}

// sseEvent 是读到的一个 SSE 事件；comment 是注释行（心跳）。
type sseEvent struct {
	id, event, data, comment string
}

// sseReader 从真实的 HTTP 连接上逐个读事件。
type sseReader struct {
	t  *testing.T
	sc *bufio.Scanner
}

func (r *sseReader) next() sseEvent {
	r.t.Helper()
	var ev sseEvent
	for r.sc.Scan() {
		line := r.sc.Text()
		switch {
		case line == "":
			return ev
		case strings.HasPrefix(line, ":"):
			ev.comment = strings.TrimSpace(line[1:])
		case strings.HasPrefix(line, "id: "):
			ev.id = line[4:]
		case strings.HasPrefix(line, "event: "):
			ev.event = line[7:]
		case strings.HasPrefix(line, "data: "):
			ev.data = line[6:]
		default:
			r.t.Fatalf("unexpected SSE line %q", line)
		}
	}
	r.t.Fatalf("stream ended: %v", r.sc.Err())
	return ev
}

func (r *sseReader) entry() logEntryResponse {
	r.t.Helper()
	ev := r.next()
	var e logEntryResponse
	if ev.event != "" || json.Unmarshal([]byte(ev.data), &e) != nil || ev.id != e.ID {
		r.t.Fatalf("event = %+v, want a log line", ev)
	}
	return e
}

// openStream 对真实的 HTTP 服务开一个流（ResponseRecorder 不能边写边读）。
func openStream(t *testing.T, srv *httptest.Server, cookie *http.Cookie, query, lastID string) (*http.Response, *sseReader) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+apiPath+"/logs/stream?"+query, nil)
	req.AddCookie(cookie)
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Body.Close() })
	return res, &sseReader{t: t, sc: bufio.NewScanner(res.Body)}
}

func TestLogStream(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	srv := httptest.NewServer(hn.h)
	t.Cleanup(srv.Close) // 在各个流的 cancel 之后执行（Cleanup 后进先出）：Close 要等所有请求结束
	ring := hn.logs.panel
	for _, s := range []string{"a", "b", "c"} {
		ring.Add(logbuf.Entry{Level: logbuf.LevelInfo, Text: s})
	}

	res, rd := openStream(t, srv, cookie, "source=panel&level=info&tail=2", "")
	if res.StatusCode != 200 {
		t.Fatalf("status = %d", res.StatusCode)
	}
	for k, want := range map[string]string{"Content-Type": "text/event-stream", "Cache-Control": "no-store", "X-Accel-Buffering": "no"} {
		if got := res.Header.Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	// 先回放最近 2 行，再推送新行；低于 info 的不发，但 id 跟上。
	if e := rd.entry(); e.Text != "b" {
		t.Fatalf("replay[0] = %+v", e)
	}
	if e := rd.entry(); e.Text != "c" || e.Level != "info" {
		t.Fatalf("replay[1] = %+v", e)
	}
	ring.Add(logbuf.Entry{Level: logbuf.LevelWarn, Text: "live"})
	live := rd.entry()
	if live.Text != "live" || live.Seq != 4 {
		t.Fatalf("live = %+v", live)
	}
	ring.Add(logbuf.Entry{Level: logbuf.LevelDebug, Text: "hidden"})
	if ev := rd.next(); ev.id != ring.ID(5) || ev.data != "" || ev.event != "" {
		t.Fatalf("filtered line = %+v, want an id-only event", ev)
	}

	// 断开即释放订阅：名额只有 2 个，开第三个之前先断一个。
	_, rd2 := openStream(t, srv, cookie, "source=panel&tail=0", "")
	if ev := rd2.next(); ev.id != ring.ID(5) {
		t.Fatalf("tail=0 first event = %+v, want only the current id", ev)
	}
	res3, _ := openStream(t, srv, cookie, "source=panel", "")
	if res3.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("third stream = %d, want 429", res3.StatusCode)
	}
	_ = res.Body.Close()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		r, _ := openStream(t, srv, cookie, "source=panel&tail=0", "")
		_ = r.Body.Close()
		if r.StatusCode == 200 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("closing a stream did not free its slot: still %d", r.StatusCode)
		}
	}
}

func TestLogStreamResume(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	srv := httptest.NewServer(hn.h)
	t.Cleanup(srv.Close) // 在各个流的 cancel 之后执行（Cleanup 后进先出）：Close 要等所有请求结束
	ring := hn.logs.core
	for i := 1; i <= 5; i++ {
		ring.Add(logbuf.Entry{Level: logbuf.LevelInfo, Text: fmt.Sprint(i)})
	}
	// 带 Last-Event-ID 续传：从那一行之后接着发，不回放、不重复。
	_, rd := openStream(t, srv, cookie, "source=core&tail=1000", ring.ID(3))
	if e := rd.entry(); e.Text != "4" {
		t.Fatalf("resumed at %+v, want line 4", e)
	}
	if e := rd.entry(); e.Text != "5" {
		t.Fatalf("then %+v, want line 5", e)
	}

	// 续传点之后的行已被覆盖：先说丢了几行，再接着发还在的。
	for i := 6; i <= 60; i++ {
		ring.Add(logbuf.Entry{Level: logbuf.LevelInfo, Text: fmt.Sprint(i)})
	}
	// 第一个流照常跟上（写得比它读得快时，中间可能夹着 missed 事件）。
	for ev := rd.next(); !strings.Contains(ev.data, `"text":"60"`); ev = rd.next() {
	}
	_, rd2 := openStream(t, srv, cookie, "source=core", ring.ID(5))
	if ev := rd2.next(); ev.event != "missed" || ev.data != `{"count":5}` {
		t.Fatalf("first event = %+v, want missed 5 (lines 6-10 were overwritten)", ev)
	}
	if e := rd2.entry(); e.Text != "11" {
		t.Fatalf("after missed = %+v, want line 11", e)
	}

	// 别的缓冲区（面板重启过）的 id：当作新连接，回放 tail 行。
	_, rd3 := openStream(t, srv, cookie, "source=panel", "deadbeef-3")
	hn.logs.panel.Add(logbuf.Entry{Level: logbuf.LevelInfo, Text: "p1"})
	if e := rd3.entry(); e.Text != "p1" {
		t.Fatalf("foreign id = %+v, want a fresh stream", e)
	}
}

func TestLogStreamHeartbeatAndClose(t *testing.T) {
	ring := logbuf.NewRing(10, 1)
	wake, cancel, err := ring.Subscribe()
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	rec := httptest.NewRecorder()
	st := &sseStream{w: rec, rc: http.NewResponseController(rec), ring: ring}
	done := make(chan struct{})
	go func() { defer close(done); st.follow(context.Background(), wake, 0, 10*time.Millisecond) }()
	time.Sleep(60 * time.Millisecond)
	ring.Close() // 面板关闭：流随之结束
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("stream did not end when the buffer closed")
	}
	if n := strings.Count(rec.Body.String(), ": ping\n\n"); n < 2 {
		t.Errorf("heartbeats = %d in %q, want several", n, rec.Body)
	}

	// 客户端断开（ctx 结束）同样立即返回。
	ring2 := logbuf.NewRing(10, 1)
	wake2, cancel2, _ := ring2.Subscribe()
	defer cancel2()
	ctx, stop := context.WithCancel(context.Background())
	done2 := make(chan struct{})
	go func() { defer close(done2); st.follow(ctx, wake2, 0, time.Hour) }()
	stop()
	select {
	case <-done2:
	case <-time.After(5 * time.Second):
		t.Fatal("stream did not end when the client went away")
	}
}

func TestLogSettingsRoutes(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	type settings struct {
		PanelLevel  string   `json:"panel_level"`
		CoreLevel   string   `json:"core_level"`
		PanelLevels []string `json:"panel_levels"`
		CoreLevels  []string `json:"core_levels"`
	}
	rec := hn.do("GET", apiPath+"/logs/settings", "", withCookie(cookie))
	v := decodeBody[settings](t, rec)
	if rec.Code != 200 || v.PanelLevel != "info" || v.CoreLevel != "info" ||
		strings.Join(v.PanelLevels, ",") != "debug,info,warn,error" || strings.Join(v.CoreLevels, ",") != "trace,debug,info" {
		t.Fatalf("GET = %d %s", rec.Code, rec.Body)
	}
	tests := []struct {
		body   string
		status int
		code   string
	}{
		{`{"panel_level":"debug","core_level":"debug"}`, 200, ""},
		{`{"panel_level":"trace","core_level":"info"}`, 400, "invalid_input"}, // 面板没有 trace
		{`{"panel_level":"info","core_level":"warn"}`, 400, "invalid_input"},  // 核心不许高于 info
		{`{"panel_level":"loud","core_level":"info"}`, 400, "invalid_input"},
		{`{"panel_level":"info"}`, 400, "invalid_input"}, // 整体替换：漏写不是"不改"
		{`{"panel_level":"info","core_level":"info","x":1}`, 400, "bad_request"},
	}
	for _, tt := range tests {
		rec := hn.do("PUT", apiPath+"/logs/settings", tt.body, withCookie(cookie))
		if rec.Code != tt.status || (tt.code != "" && errorCode(t, rec) != tt.code) {
			t.Errorf("PUT %s = %d %s", tt.body, rec.Code, rec.Body)
		}
	}
	if rec := hn.do("GET", apiPath+"/logs/settings", "", withCookie(cookie)); decodeBody[settings](t, rec).CoreLevel != "debug" {
		t.Errorf("after PUT: %s", rec.Body)
	}
	// 核心拒绝或起不来：与其他配置变更同一套错误码。
	hn.logs.err = &core.CheckError{Output: "bad"}
	if rec := hn.do("PUT", apiPath+"/logs/settings", `{"panel_level":"info","core_level":"trace"}`, withCookie(cookie)); rec.Code != http.StatusUnprocessableEntity || errorCode(t, rec) != "config_rejected" {
		t.Errorf("core rejected = %d %s", rec.Code, rec.Body)
	}
	hn.logs.err = errors.New("boom")
	if rec := hn.do("PUT", apiPath+"/logs/settings", `{"panel_level":"info","core_level":"trace"}`, withCookie(cookie)); rec.Code != http.StatusInternalServerError {
		t.Errorf("internal error = %d", rec.Code)
	}
	if hn.logs.sets != 1 {
		t.Errorf("SetLevels succeeded %d times, want 1", hn.logs.sets)
	}
}
