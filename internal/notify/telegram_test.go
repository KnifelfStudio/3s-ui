package notify

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"unicode/utf16"

	"github.com/KnifelfStudio/cantabox/internal/telegram"
)

const testToken = "123456:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

// fakeTelegram 是假的 Bot API：记下每个请求，按 replies 依次回应（用完后一律成功）。
// 重试、退避、429 的细节在 internal/telegram 里测，这里看通道把消息排成什么样、发到哪里。
type fakeTelegram struct {
	mu      sync.Mutex
	paths   []string
	forms   []map[string]string
	replies []func(w http.ResponseWriter)
}

func (f *fakeTelegram) ServeHTTP(w http.ResponseWriter, r *http.Request) {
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

func newTestTelegram(t *testing.T, api string) Channel {
	t.Helper()
	ch, err := TelegramSpec(api).New(map[string]string{"bot_token": testToken, "chat_id": "-1001234"})
	if err != nil {
		t.Fatal(err)
	}
	return ch
}

func TestTelegramSend(t *testing.T) {
	tests := []struct {
		name      string
		replies   []func(http.ResponseWriter)
		errSubstr string // 空表示成功
	}{
		{"ok", nil, ""},
		{"4xx does not retry", []func(http.ResponseWriter){status(400, `{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`)}, "400 Bad Request: chat not found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &fakeTelegram{replies: tt.replies}
			srv := httptest.NewServer(fake)
			defer srv.Close()
			err := newTestTelegram(t, srv.URL).Send(context.Background(), Message{Title: "【告警】标题", Body: "正文"})
			if (err == nil) != (tt.errSubstr == "") || (err != nil && !strings.Contains(err.Error(), tt.errSubstr)) {
				t.Fatalf("Send = %v, want error containing %q", err, tt.errSubstr)
			}
			if len(fake.paths) != 1 || fake.paths[0] != "POST /bot"+testToken+"/sendMessage application/x-www-form-urlencoded" {
				t.Errorf("requests = %q", fake.paths)
			}
			f := fake.forms[0]
			if f["chat_id"] != "-1001234" || f["text"] != "【告警】标题\n\n正文" || f["disable_web_page_preview"] != "true" || f["parse_mode"] != "" {
				t.Errorf("form = %v", f)
			}
		})
	}
}

// 纯文本：标记照原样发出（不带 parse_mode，Telegram 不解析）；超长截到 4096 个 UTF-16 码元。
func TestTelegramTextIsPlainAndClipped(t *testing.T) {
	fake := &fakeTelegram{}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	hostile := `<a href="https://evil">x</a> *bold* [link](https://evil) _u_`
	if err := newTestTelegram(t, srv.URL).Send(context.Background(), Message{Title: "t", Body: hostile + strings.Repeat("中", 5000)}); err != nil {
		t.Fatal(err)
	}
	text := fake.forms[0]["text"]
	if !strings.HasPrefix(text, "t\n\n"+hostile) || !strings.HasSuffix(text, "…") || len(utf16.Encode([]rune(text))) != telegram.MaxText {
		t.Errorf("text (%d units) = %.80q…", len(utf16.Encode([]rune(text))), text)
	}
}

// 连不上、服务端回显 Token：通道的错误里都没有 Token（错误会显示在设置页、写进日志）。
func TestTelegramErrorsHideTheToken(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	api := srv.URL
	srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // 不在重试的等待里干耗
	if err := newTestTelegram(t, api).Send(ctx, Message{Title: "t"}); err == nil || strings.Contains(err.Error(), testToken) || !strings.HasPrefix(err.Error(), "telegram: ") {
		t.Errorf("Send = %v", err)
	}
	echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		fmt.Fprintf(w, `{"ok":false,"description":"bad %s"}`, strings.TrimPrefix(strings.TrimSuffix(r.URL.Path, "/sendMessage"), "/bot"))
	}))
	defer echo.Close()
	if err := newTestTelegram(t, echo.URL).Send(context.Background(), Message{Title: "t"}); err == nil || strings.Contains(err.Error(), testToken) || !strings.Contains(err.Error(), "<bot token>") {
		t.Errorf("echoed token: %v", err)
	}
}

func TestTelegramSpecValidates(t *testing.T) {
	spec := TelegramSpec(TelegramAPI)
	tests := []struct {
		token, chat string
		ok          bool
	}{
		{testToken, "123", true},
		{testToken, "-1001234567890", true},
		{testToken, "@my_channel", true},
		{"123:short", "1", false},
		{"abc:" + strings.Repeat("A", 30), "1", false},
		{"123:" + strings.Repeat("A", 30) + "/../x", "1", false}, // 不能改写路径
		{testToken, "abc", false},
		{testToken, "@ab", false},
		{testToken, "1 2", false},
	}
	for _, tt := range tests {
		_, err := spec.New(map[string]string{"bot_token": tt.token, "chat_id": tt.chat})
		var ie *InputError
		if (err == nil) != tt.ok || (err != nil && !errors.As(err, &ie)) {
			t.Errorf("New(%q, %q) = %v, want ok %v", tt.token, tt.chat, err, tt.ok)
		}
		if err != nil && strings.Contains(err.Error(), tt.token) {
			t.Errorf("the token is in the error: %v", err)
		}
	}
}
