package httpapi

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/agent"
)

type fakeAgent struct {
	status  agent.Status
	saved   []string
	cleared bool

	history []agent.Message
	host    string
	events  []agent.Event
	err     error

	memory    agent.Memory
	forgotten []string
}

func (f *fakeAgent) Status(context.Context) (agent.Status, error) { return f.status, nil }
func (f *fakeAgent) Save(_ context.Context, baseURL, model, apiKey string) error {
	f.saved = []string{baseURL, model, apiKey}
	f.status = agent.Status{BaseURL: baseURL, Model: model, KeySet: apiKey != "", Enabled: true}
	return nil
}
func (f *fakeAgent) Clear(context.Context) error {
	f.cleared, f.status = true, agent.Status{}
	return nil
}
func (f *fakeAgent) SetMemoryEnabled(_ context.Context, on bool) error {
	f.status.Memory = on
	return nil
}
func (f *fakeAgent) Memory(context.Context) (agent.Memory, error) { return f.memory, nil }
func (f *fakeAgent) SaveMemory(_ context.Context, base, text string) (agent.Memory, error) {
	if base != f.memory.Text {
		return agent.Memory{}, agent.ErrMemoryChanged
	}
	f.memory.Text = text
	return f.memory, nil
}
func (f *fakeAgent) Forget(_ context.Context, entry string) error {
	if entry != f.memory.Text {
		return agent.ErrNoEntry
	}
	f.forgotten = append(f.forgotten, entry)
	return nil
}
func (f *fakeAgent) RestoreMemory(context.Context) (agent.Memory, error) {
	f.memory = agent.Memory{Text: "before", TidiedAt: time.Date(2026, 12, 11, 8, 0, 0, 0, time.UTC)}
	return f.memory, nil
}
func (f *fakeAgent) Chat(_ context.Context, requestHost string, history []agent.Message, emit func(agent.Event) error) error {
	f.host, f.history = requestHost, history
	for _, e := range f.events {
		if err := emit(e); err != nil {
			return err
		}
	}
	return f.err
}

func TestAgentSettings(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	_, token := hn.createToken(t, cookie, "monitor")

	for _, c := range [][3]string{{"GET", "/agent/settings", ""}, {"PUT", "/agent/settings", "{}"}, {"DELETE", "/agent/settings", "{}"}, {"POST", "/agent/chat", "{}"},
		{"GET", "/agent/memory", ""}, {"PUT", "/agent/memory", "{}"}, {"DELETE", "/agent/memory/entries", "{}"}, {"POST", "/agent/memory/restore", "{}"}} {
		if rec := hn.do(c[0], apiPath+c[1], c[2]); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without credentials = %d, want 401", c[0], c[1], rec.Code)
		}
		if rec := hn.do(c[0], apiPath+c[1], c[2], withBearer(token)); rec.Code != http.StatusForbidden || errorCode(t, rec) != "session_required" {
			t.Errorf("%s %s with a token = %d %s, want 403 session_required", c[0], c[1], rec.Code, rec.Body)
		}
	}

	rec := hn.do("PUT", apiPath+"/agent/settings", `{"base_url":"https://api.example.com/v1","model":"m","api_key":"sk-test"}`, withCookie(cookie))
	want := `{"base_url":"https://api.example.com/v1","model":"m","key_set":true,"enabled":true,"memory":false}`
	if got := strings.TrimSpace(rec.Body.String()); rec.Code != 200 || got != want {
		t.Errorf("PUT = %d %s, want %s", rec.Code, got, want)
	}
	if strings.Join(hn.agent.saved, " ") != "https://api.example.com/v1 m sk-test" {
		t.Errorf("saved %v", hn.agent.saved)
	}
	if rec := hn.do("GET", apiPath+"/agent/settings", "", withCookie(cookie)); strings.TrimSpace(rec.Body.String()) != want {
		t.Errorf("GET = %s", rec.Body)
	}
	// 只带开关：不动接口设置。
	hn.agent.saved = nil
	rec = hn.do("PUT", apiPath+"/agent/settings", `{"memory":true}`, withCookie(cookie))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"memory":true`) || hn.agent.saved != nil {
		t.Errorf("PUT memory = %d %s, saved %v", rec.Code, rec.Body, hn.agent.saved)
	}
	if rec := hn.do("DELETE", apiPath+"/agent/settings", "{}", withCookie(cookie)); rec.Code != http.StatusNoContent || !hn.agent.cleared {
		t.Errorf("DELETE = %d, cleared %v", rec.Code, hn.agent.cleared)
	}
}

func TestAgentMemory(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	for _, c := range []struct {
		method, path, body string
		code               int
		want               string
	}{
		{"PUT", "/agent/memory", `{"base":"","text":"a"}`, 200, `{"text":"a","can_restore":false}`},
		{"PUT", "/agent/memory", `{"base":"old","text":"b"}`, 409, ``},
		{"GET", "/agent/memory", "", 200, `{"text":"a","can_restore":false}`},
		{"DELETE", "/agent/memory/entries", `{"text":"a"}`, 204, ``},
		{"DELETE", "/agent/memory/entries", `{"text":"gone"}`, 404, ``},
		{"POST", "/agent/memory/restore", `{}`, 200, `{"text":"before","can_restore":false,"tidied_at":"2026-12-11T08:00:00Z"}`},
	} {
		rec := hn.do(c.method, apiPath+c.path, c.body, withCookie(cookie))
		if got := strings.TrimSpace(rec.Body.String()); rec.Code != c.code || c.want != "" && got != c.want {
			t.Errorf("%s %s = %d %s, want %d %s", c.method, c.path, rec.Code, got, c.code, c.want)
		}
	}
	if len(hn.agent.forgotten) != 1 {
		t.Errorf("forgotten = %v", hn.agent.forgotten)
	}
}

func TestAgentChat(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	body := `{"messages":[{"role":"user","content":"hi"}]}`
	post := func() *httptest.ResponseRecorder {
		return hn.do("POST", apiPath+"/agent/chat", body, withCookie(cookie))
	}

	hn.agent.events = []agent.Event{{Type: "start"}, {Type: "answer", Text: "hi"}}
	rec := post()
	want := "data: {\"type\":\"start\"}\n\ndata: {\"type\":\"answer\",\"text\":\"hi\"}\n\n"
	if rec.Code != 200 || rec.Body.String() != want || rec.Header().Get("Content-Type") != "text/event-stream" {
		t.Errorf("chat = %d %q %q", rec.Code, rec.Header().Get("Content-Type"), rec.Body)
	}
	if hn.agent.host != "example.com" || len(hn.agent.history) != 1 || hn.agent.history[0] != (agent.Message{Role: "user", Content: "hi"}) {
		t.Errorf("agent got %q %v", hn.agent.host, hn.agent.history)
	}

	hn.agent.events, hn.agent.err = nil, agent.ErrNotConfigured
	if rec := post(); rec.Code != http.StatusConflict || errorCode(t, rec) != "agent_not_configured" {
		t.Errorf("unconfigured = %d %s", rec.Code, rec.Body)
	}
	hn.agent.err = &agent.InputError{Msg: "bad history"}
	if rec := post(); rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_input" {
		t.Errorf("bad input = %d %s", rec.Code, rec.Body)
	}

	hn.agent.events = []agent.Event{{Type: "start"}}
	for _, tt := range []struct {
		err  error
		want string
	}{
		{&agent.ModelError{Msg: "boom"}, `{"type":"error","code":"model_error","text":"boom"}`},
		{errors.New("database is on fire"), `{"type":"error","code":"internal","text":"internal error"}`},
		// 面板要停下时对话被取消：不能说成内部错误。
		{context.Canceled, `{"type":"error","code":"unavailable","text":"the panel is shutting down"}`},
	} {
		hn.agent.err = tt.err
		if rec := post(); !strings.HasSuffix(rec.Body.String(), "data: "+tt.want+"\n\n") {
			t.Errorf("after %v: %q", tt.err, rec.Body)
		}
	}
}

// 模型很慢时要有心跳：套在 Cloudflare 后面，100 秒没数据连接就被掐掉。
func TestAgentStreamHeartbeat(t *testing.T) {
	s := &server{cfg: Config{Log: slog.New(slog.NewTextHandler(io.Discard, nil))}}
	rec := httptest.NewRecorder()
	err := s.streamAgent(rec, 10*time.Millisecond, func(emit func(agent.Event) error) error {
		if err := emit(agent.Event{Type: "start"}); err != nil {
			return err
		}
		time.Sleep(100 * time.Millisecond)
		return nil
	})
	if err != nil || !strings.Contains(rec.Body.String(), ": ping\n\n") {
		t.Errorf("stream = %q, %v; want a ping", rec.Body, err)
	}
}
