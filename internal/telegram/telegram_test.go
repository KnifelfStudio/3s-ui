package telegram

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"
)

const testToken = "123456:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

// fakeAPI 是假的 Bot API：记下每个请求，按 replies 依次回应（用完后一律成功）。
type fakeAPI struct {
	mu      sync.Mutex
	paths   []string
	forms   []map[string]string
	replies []func(w http.ResponseWriter)
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	f.mu.Lock()
	f.paths = append(f.paths, r.Method+" "+r.URL.Path+" "+r.Header.Get("Content-Type"))
	form := map[string]string{}
	for k := range r.PostForm {
		form[k] = r.PostForm.Get(k)
	}
	f.forms = append(f.forms, form)
	var reply func(http.ResponseWriter)
	if len(f.replies) > 0 {
		reply, f.replies = f.replies[0], f.replies[1:]
	}
	f.mu.Unlock()
	if reply == nil {
		fmt.Fprint(w, `{"ok":true,"result":{}}`)
		return
	}
	reply(w)
}

func status(code int, body string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.WriteHeader(code)
		fmt.Fprint(w, body)
	}
}

func newTestClient(t *testing.T, api string) (*Client, *[]time.Duration) {
	t.Helper()
	c, err := New(api, testToken)
	if err != nil {
		t.Fatal(err)
	}
	var waits []time.Duration
	c.sleep = func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }
	return c, &waits
}

func TestSendMessage(t *testing.T) {
	tests := []struct {
		name      string
		replies   []func(http.ResponseWriter)
		requests  int
		waits     []time.Duration
		errSubstr string // 空表示成功
	}{
		{"ok", nil, 1, nil, ""},
		{"429 waits retry_after", []func(http.ResponseWriter){status(429, `{"ok":false,"error_code":429,"description":"Too Many Requests: retry after 3","parameters":{"retry_after":3}}`)}, 2, []time.Duration{3 * time.Second}, ""},
		{"429 asking too long gives up", []func(http.ResponseWriter){status(429, `{"ok":false,"description":"Too Many Requests","parameters":{"retry_after":600}}`)}, 1, nil, "retry after 600s"},
		{"5xx retries", []func(http.ResponseWriter){status(502, `bad gateway`), status(500, `{}`)}, 3, []time.Duration{2 * time.Second, 2 * time.Second}, ""},
		{"5xx until attempts run out", []func(http.ResponseWriter){status(500, ``), status(500, ``), status(500, ``)}, 3, []time.Duration{2 * time.Second, 2 * time.Second}, "telegram: 500"},
		{"4xx does not retry", []func(http.ResponseWriter){status(400, `{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`)}, 1, nil, "400 Bad Request: chat not found"},
		{"200 with ok false", []func(http.ResponseWriter){status(200, `{"ok":false,"description":"weird"}`)}, 1, nil, "weird"},
		{"redirect is not followed", []func(http.ResponseWriter){func(w http.ResponseWriter) {
			w.Header().Set("Location", "https://evil.example/")
			w.WriteHeader(http.StatusFound)
		}}, 1, nil, "302"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &fakeAPI{replies: tt.replies}
			srv := httptest.NewServer(fake)
			defer srv.Close()
			c, waits := newTestClient(t, srv.URL)
			err := c.SendMessage(context.Background(), "-1001234", "【告警】标题\n\n正文")
			if (err == nil) != (tt.errSubstr == "") || (err != nil && !strings.Contains(err.Error(), tt.errSubstr)) {
				t.Fatalf("SendMessage = %v, want error containing %q", err, tt.errSubstr)
			}
			if err != nil && strings.Contains(err.Error(), testToken) {
				t.Errorf("the token is in the error: %v", err)
			}
			if len(fake.paths) != tt.requests || fmt.Sprint(*waits) != fmt.Sprint(tt.waits) {
				t.Errorf("requests %d waits %v, want %d %v", len(fake.paths), *waits, tt.requests, tt.waits)
			}
			want := "POST /bot" + testToken + "/sendMessage application/x-www-form-urlencoded"
			if fake.paths[0] != want {
				t.Errorf("request = %q, want %q", fake.paths[0], want)
			}
			f := fake.forms[0]
			if f["chat_id"] != "-1001234" || f["text"] != "【告警】标题\n\n正文" || f["disable_web_page_preview"] != "true" || f["parse_mode"] != "" {
				t.Errorf("form = %v", f)
			}
		})
	}
}

// 纯文本：标记照原样发出（不带 parse_mode，Telegram 不解析）；超长截到 4096 个 UTF-16 码元。
func TestSendMessageIsPlainAndClipped(t *testing.T) {
	fake := &fakeAPI{}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	c, _ := newTestClient(t, srv.URL)
	hostile := `<a href="https://evil">x</a> *bold* [link](https://evil) _u_`
	if err := c.SendMessage(context.Background(), "1", "t\n\n"+hostile+strings.Repeat("中", 5000)); err != nil {
		t.Fatal(err)
	}
	text := fake.forms[0]["text"]
	if !strings.HasPrefix(text, "t\n\n"+hostile) || !strings.HasSuffix(text, "…") || len(utf16.Encode([]rune(text))) != MaxText {
		t.Errorf("text (%d units) = %.80q…", len(utf16.Encode([]rune(text))), text)
	}
}

// 连不上时 *url.Error 带着含 Token 的完整 URL：错误里只能有下层的原因。
func TestErrorsHideTheToken(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	api := srv.URL
	srv.Close() // 之后连接被拒
	c, _ := newTestClient(t, api)
	err := c.SendMessage(context.Background(), "1", "t")
	if err == nil || strings.Contains(err.Error(), testToken) || strings.Contains(err.Error(), "/bot") || !strings.HasPrefix(err.Error(), "telegram: ") {
		t.Errorf("SendMessage = %v", err)
	}
	if _, err := c.GetUpdates(context.Background(), 0, 0); err == nil || strings.Contains(err.Error(), testToken) {
		t.Errorf("GetUpdates = %v", err)
	}

	// 服务端在描述里回显了 Token（假设的最坏情形）：同样被抹掉，错误的类型保留。
	echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		fmt.Fprintf(w, `{"ok":false,"description":"bad %s"}`, strings.Split(strings.TrimPrefix(r.URL.Path, "/bot"), "/")[0])
	}))
	defer echo.Close()
	c, _ = newTestClient(t, echo.URL)
	err = c.SendMessage(context.Background(), "1", "t")
	var te *Error
	if err == nil || strings.Contains(err.Error(), testToken) || !strings.Contains(err.Error(), "<bot token>") || !errors.As(err, &te) || !te.TokenRejected() {
		t.Errorf("echoed token: %v", err)
	}

	// ctx 结束时不在重试的等待里干耗，返回最近一次的原因。
	busy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }))
	defer busy.Close()
	c, _ = newTestClient(t, busy.URL)
	c.sleep = sleepCtx
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.SendMessage(ctx, "1", "t"); err == nil || !strings.HasPrefix(err.Error(), "telegram: ") {
		t.Errorf("cancelled send = %v", err)
	}
}

func TestGetUpdates(t *testing.T) {
	fake := &fakeAPI{replies: []func(http.ResponseWriter){status(200, `{"ok":true,"result":[
		{"update_id":7,"message":{"message_id":1,"from":{"id":42,"is_bot":false},"chat":{"id":42,"type":"private"},"date":1,"text":"/status"}},
		{"update_id":8,"message":{"from":{"id":42},"chat":{"id":42,"type":"private"},"text":"x","forward_origin":{"type":"user"},"edit_date":5,"via_bot":{"id":9,"is_bot":true}}},
		{"update_id":9,"edited_message":{"text":"/disable a"}}
	]}`)}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	c, _ := newTestClient(t, srv.URL)
	ups, err := c.GetUpdates(context.Background(), -1, 25*time.Second)
	if err != nil || len(ups) != 3 {
		t.Fatalf("GetUpdates = %v, %v", ups, err)
	}
	if m := ups[0].Message; ups[0].UpdateID != 7 || m == nil || m.From.ID != 42 || m.Chat.Type != "private" || m.Text != "/status" || m.ForwardOrigin != nil {
		t.Errorf("first update = %+v", ups[0])
	}
	if m := ups[1].Message; m.ForwardOrigin == nil || m.EditDate != 5 || m.ViaBot == nil {
		t.Errorf("second update = %+v", m)
	}
	if ups[2].Message != nil {
		t.Errorf("edited_message decoded as a message: %+v", ups[2])
	}
	f := fake.forms[0]
	if fake.paths[0] != "POST /bot"+testToken+"/getUpdates application/x-www-form-urlencoded" ||
		f["offset"] != "-1" || f["timeout"] != "25" || f["limit"] != "20" || f["allowed_updates"] != `["message"]` {
		t.Errorf("request %q form %v", fake.paths[0], f)
	}
}

func TestNewValidatesToken(t *testing.T) {
	for token, ok := range map[string]bool{
		testToken:                        true,
		"123:short":                      false,
		"abc:" + strings.Repeat("A", 30): false,
		"123:" + strings.Repeat("A", 30) + "/../x": false, // 不能改写路径
		"": false,
	} {
		_, err := New(API, token)
		if (err == nil) != ok || (err != nil && strings.Contains(err.Error(), token) && token != "") {
			t.Errorf("New(%q) = %v, want ok %v", token, err, ok)
		}
	}
}

func TestClip(t *testing.T) {
	emoji := "😀" // 2 个 UTF-16 码元
	tests := []struct {
		in   string
		n    int
		want string
	}{
		{"short", 10, "short"},
		{"abcdef", 6, "abcdef"},
		{"abcdefg", 6, "abcde…"},
		{"中文中文中文", 6, "中文中文中文"}, // 18 字节但只有 6 个码元
		{"中文中文中文中", 6, "中文中文中…"},
		{strings.Repeat(emoji, 3), 6, strings.Repeat(emoji, 3)},
		{strings.Repeat(emoji, 4), 6, strings.Repeat(emoji, 2) + "…"}, // 不把表情切成半个
	}
	for _, tt := range tests {
		got := Clip(tt.in, tt.n)
		if got != tt.want || len(utf16.Encode([]rune(got))) > tt.n {
			t.Errorf("Clip(%q, %d) = %q, want %q", tt.in, tt.n, got, tt.want)
		}
	}
}
