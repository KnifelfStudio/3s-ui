package tgbot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	botToken  = "123456:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	botToken2 = "654321:BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"
	admin     = 42
)

// fakeBotAPI 是假的 Bot API：getUpdates 按 offset 的语义（负数取队尾、之前的作废；正数确认之前的）出队并支持长轮询，
// sendMessage 记下回复。status 非零时 getUpdates 返回这个错误状态。
type fakeBotAPI struct {
	mu      sync.Mutex
	queue   []map[string]any
	nextID  int64
	sent    []string // "<chat>: <text>"
	gets    int
	tokens  map[string]bool // 请求路径里出现过的 Token
	status  int
	offsets []string
}

func (f *fakeBotAPI) push(chat, from int64, chatType, text string, extra map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	msg := map[string]any{"from": map[string]any{"id": from, "is_bot": false}, "chat": map[string]any{"id": chat, "type": chatType}, "text": text}
	for k, v := range extra {
		msg[k] = v
	}
	f.queue = append(f.queue, map[string]any{"update_id": f.nextID, "message": msg})
}

func (f *fakeBotAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	token, method, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/bot"), "/")
	f.mu.Lock()
	if f.tokens == nil {
		f.tokens = map[string]bool{}
	}
	f.tokens[token] = true
	f.mu.Unlock()
	switch method {
	case "sendMessage":
		f.mu.Lock()
		f.sent = append(f.sent, r.PostForm.Get("chat_id")+": "+r.PostForm.Get("text"))
		f.mu.Unlock()
		fmt.Fprint(w, `{"ok":true,"result":{}}`)
	case "getUpdates":
		offset, _ := strconv.ParseInt(r.PostForm.Get("offset"), 10, 64)
		timeout, _ := strconv.Atoi(r.PostForm.Get("timeout"))
		deadline := time.Now().Add(time.Duration(timeout) * time.Second)
		for {
			f.mu.Lock()
			if f.status != 0 {
				code := f.status
				f.gets++
				f.mu.Unlock()
				w.WriteHeader(code)
				fmt.Fprintf(w, `{"ok":false,"error_code":%d,"description":"%s"}`, code, http.StatusText(code))
				return
			}
			if offset < 0 {
				f.queue = f.queue[max(0, len(f.queue)+int(offset)):]
			} else {
				for len(f.queue) > 0 && f.queue[0]["update_id"].(int64) < offset {
					f.queue = f.queue[1:]
				}
			}
			if len(f.queue) > 0 || !time.Now().Before(deadline) || r.Context().Err() != nil {
				f.gets++
				f.offsets = append(f.offsets, r.PostForm.Get("offset"))
				b, _ := json.Marshal(map[string]any{"ok": true, "result": f.queue})
				f.mu.Unlock()
				_, _ = w.Write(b)
				return
			}
			f.mu.Unlock()
			time.Sleep(5 * time.Millisecond)
		}
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fakeBotAPI) replies() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.sent...)
}

func (f *fakeBotAPI) polls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.gets
}

func (f *fakeBotAPI) setStatus(code int) {
	f.mu.Lock()
	f.status = code
	f.mu.Unlock()
}

type memStore struct {
	mu sync.Mutex
	s  *Settings
}

func (m *memStore) Settings(context.Context) (Settings, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.s == nil {
		return Settings{}, false, nil
	}
	return *m.s, true, nil
}

func (m *memStore) SaveSettings(_ context.Context, s Settings) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.s = &s
	return nil
}

type fixture struct {
	svc   *Service
	api   *fakeBotAPI
	users *fakeUsers
	store *memStore
	logs  *syncBuffer
	clock *testClock

	mu    sync.Mutex
	token string // 通知通道里的 Token；空表示没保存
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuffer) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func newServiceFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{api: &fakeBotAPI{}, users: newFakeUsers(), store: &memStore{}, logs: &syncBuffer{}, token: botToken}
	srv := httptest.NewServer(f.api)
	t.Cleanup(srv.Close)
	f.clock = &testClock{t: t0}
	var err error
	f.svc, err = NewService(Config{
		Store: f.store, Users: f.users, API: srv.URL, Loc: time.UTC, Now: f.clock.Now,
		System: fakeSystem{}, Core: fakeCore{},
		Token: func(context.Context) (string, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.token == "" {
				return "", ErrNoToken
			}
			return f.token, nil
		},
		Log: slog.New(slog.NewTextHandler(f.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	if err != nil {
		t.Fatal(err)
	}
	f.svc.bot.code = func() string { return "0420" }
	f.svc.pollTimeout, f.svc.minBackoff, f.svc.maxBackoff, f.svc.idle = time.Second, 10*time.Millisecond, 40*time.Millisecond, 50*time.Millisecond
	return f
}

func (f *fixture) setToken(tok string) {
	f.mu.Lock()
	f.token = tok
	f.mu.Unlock()
}

func (f *fixture) run(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); f.svc.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("Run did not stop")
		}
	})
}

func (f *fixture) enable(t *testing.T, ids ...int64) {
	t.Helper()
	if _, err := f.svc.Update(context.Background(), Input{Enabled: true, AllowedChatIDs: ids}); err != nil {
		t.Fatal(err)
	}
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (f *fixture) state() State {
	v, _ := f.svc.Get(context.Background())
	return v.Status.State
}

// 启动时积压的命令丢掉不执行；之后白名单里的人的私聊命令被处理并回复，白名单外的、群里的、转发的一概不回。
func TestRunAnswersOnlyTheAllowlist(t *testing.T) {
	f := newServiceFixture(t)
	f.enable(t, admin)
	// 面板停机期间攒下的积压：确认码与停用都不能在之后突然执行。
	f.api.push(admin, admin, "private", "/disable alice", nil)
	f.api.push(admin, admin, "private", "/confirm 0420", nil)
	f.api.push(admin, admin, "private", "/status", nil)
	f.run(t)
	eventually(t, "the backlog to be skipped", func() bool { return f.state() == StateRunning && f.api.polls() >= 1 })

	f.api.push(99, 99, "private", "/status", nil)                                                                   // 白名单外
	f.api.push(-100123, admin, "group", "/users", nil)                                                              // 群里
	f.api.push(admin, admin, "private", "/users", map[string]any{"forward_origin": map[string]any{"type": "user"}}) // 转发
	f.api.push(admin, admin, "private", "/disable alice", nil)
	eventually(t, "the reply to /disable", func() bool { return len(f.api.replies()) == 1 })
	f.clock.Advance(2 * time.Second) // 躲开每秒一条的限频
	f.api.push(admin, admin, "private", "/confirm 0420", nil)
	eventually(t, "the reply to /confirm", func() bool { return len(f.api.replies()) == 2 })

	got := f.api.replies()
	if !strings.HasPrefix(got[0], "42: 将停用用户「alice」") || !strings.HasPrefix(got[1], "42: 已停用用户「alice」") {
		t.Errorf("replies = %q", got)
	}
	f.users.mu.Lock()
	sets := fmt.Sprint(f.users.sets)
	f.users.mu.Unlock()
	if f.users.enabled(1) || sets != "[1:false]" {
		t.Errorf("SetEnabled calls = %v (the backlog must not run)", sets)
	}
	f.api.mu.Lock()
	first := f.api.offsets[0]
	f.api.mu.Unlock()
	if first != "-1" {
		t.Errorf("first getUpdates offset = %q, want -1", first)
	}
	logs := f.logs.String()
	if !strings.Contains(logs, "chat_id=99") || strings.Contains(logs, "/status") || strings.Contains(logs, botToken) {
		t.Errorf("logs = %s", logs)
	}
	if v, _ := f.svc.Get(context.Background()); v.Status.LastCommandAt.IsZero() || v.Status.LastPollAt.IsZero() {
		t.Errorf("status = %+v", v.Status)
	}
}

// Token 被拒（401）就停止轮询、状态说明原因；Token 换了就自动换过去（新机器人的积压同样丢掉）。
// 连不上（5xx）退避重试，恢复后状态回到 running。
func TestRunStopsOnRejectedTokenAndBacksOff(t *testing.T) {
	f := newServiceFixture(t)
	f.enable(t, admin)
	f.api.setStatus(http.StatusUnauthorized)
	f.run(t)
	eventually(t, "the rejected state", func() bool { return f.state() == StateRejected })
	n := f.api.polls()
	time.Sleep(200 * time.Millisecond) // 足够跑好几轮 idle 重查
	if f.api.polls() != n {
		t.Errorf("kept polling with a rejected token: %d → %d", n, f.api.polls())
	}
	v, _ := f.svc.Get(context.Background())
	if !strings.Contains(v.Status.LastError, "401") || strings.Contains(v.Status.LastError, botToken) {
		t.Errorf("status = %+v", v.Status)
	}

	// 通知里换了 Token：不用在这里重新保存。
	f.api.setStatus(http.StatusBadGateway)
	f.setToken(botToken2)
	eventually(t, "backing off on 502", func() bool { return f.state() == StateError && f.api.polls() >= n+3 })
	f.api.setStatus(0)
	eventually(t, "recovery", func() bool { return f.state() == StateRunning })
	f.api.mu.Lock()
	used := f.api.tokens[botToken2]
	f.api.mu.Unlock()
	if !used {
		t.Error("the new token was not used")
	}

	// 原 Token 被拒后，原样重新保存设置也会重试一次。
	f.setToken(botToken)
	f.api.setStatus(http.StatusUnauthorized)
	eventually(t, "rejected again", func() bool { return f.state() == StateRejected })
	f.api.setStatus(0)
	f.enable(t, admin)
	eventually(t, "retry after saving", func() bool { return f.state() == StateRunning })
}

// 关掉即停：正在进行的长轮询被打断，不再请求；通知里没有 Token 时状态说明原因。
func TestRunStopsWhenDisabled(t *testing.T) {
	f := newServiceFixture(t)
	f.svc.pollTimeout = 20 * time.Second // 打断的是一次很长的轮询
	f.enable(t, admin)
	f.run(t)
	eventually(t, "running", func() bool { return f.state() == StateRunning && f.api.polls() >= 1 })
	if _, err := f.svc.Update(context.Background(), Input{Enabled: false, AllowedChatIDs: []int64{admin}}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	n := f.api.polls()
	f.api.push(admin, admin, "private", "/status", nil)
	time.Sleep(200 * time.Millisecond)
	if f.api.polls() > n+1 || len(f.api.replies()) != 0 || f.state() != StateOff {
		t.Errorf("after disabling: polls %d → %d, replies %q, state %s", n, f.api.polls(), f.api.replies(), f.state())
	}

	// 开着时通知里的 Token 没了（Update 不让没有 Token 时打开，所以直接改存储）。
	f.setToken("")
	f.store.mu.Lock()
	f.store.s.Enabled = true
	f.store.mu.Unlock()
	eventually(t, "the no-token error", func() bool {
		v, _ := f.svc.Get(context.Background())
		return v.Status.State == StateError && strings.Contains(v.Status.LastError, "bot token") && !v.TokenReady
	})
}

// 保存规则：校验不过 400；没有 Token 不能打开，关着时照常保存。
func TestUpdate(t *testing.T) {
	ctx := context.Background()
	f := newServiceFixture(t)
	steps := []struct {
		name string
		in   Input
		err  string // 非空：要求 InputError 且包含该文字
	}{
		{"enable without ids", Input{Enabled: true}, "at least one"},
		{"bad id", Input{Enabled: true, AllowedChatIDs: []int64{-5}}, "positive"},
		{"too many ids", Input{Enabled: true, AllowedChatIDs: []int64{1, 2, 3, 4, 5, 6}}, "at most 5"},
		{"edit while off", Input{AllowedChatIDs: []int64{admin}}, ""},
		{"enable", Input{Enabled: true, AllowedChatIDs: []int64{admin}}, ""},
		{"same again", Input{Enabled: true, AllowedChatIDs: []int64{admin}}, ""},
		{"add", Input{Enabled: true, AllowedChatIDs: []int64{7, admin, 7}}, ""},
		{"remove", Input{Enabled: true, AllowedChatIDs: []int64{7}}, ""},
		{"disable", Input{Enabled: false, AllowedChatIDs: []int64{7, 8}}, ""},
	}
	for _, s := range steps {
		v, err := f.svc.Update(ctx, s.in)
		var ie *InputError
		if s.err == "" && err != nil || s.err != "" && (!errors.As(err, &ie) || !strings.Contains(err.Error(), s.err)) {
			t.Errorf("%s: err %v, want %q", s.name, err, s.err)
		}
		if err == nil && (v.Enabled != s.in.Enabled || !v.TokenReady) {
			t.Errorf("%s: view %+v", s.name, v)
		}
	}
	if v, _ := f.svc.Get(ctx); fmt.Sprint(v.AllowedChatIDs) != "[7 8]" || v.Enabled || v.Status.State != StateOff {
		t.Errorf("saved = %+v", v)
	}

	// 通知里没有 Token：打开是 ErrNoToken，关着保存照常。
	f.setToken("")
	if _, err := f.svc.Update(ctx, Input{Enabled: true, AllowedChatIDs: []int64{7}}); !errors.Is(err, ErrNoToken) {
		t.Errorf("enable without a token = %v", err)
	}
	if v, err := f.svc.Update(ctx, Input{AllowedChatIDs: []int64{7}}); err != nil || v.TokenReady {
		t.Errorf("save while off without a token = %+v, %v", v, err)
	}
}
