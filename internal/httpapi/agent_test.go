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

	"github.com/knifelf/3s-ui/internal/agent"
)

type fakeAgent struct {
	status  agent.Status
	saved   []string
	cleared bool

	history []agent.Message
	host    string
	events  []agent.Event
	err     error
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

	for _, c := range [][3]string{{"GET", "/agent/settings", ""}, {"PUT", "/agent/settings", "{}"}, {"DELETE", "/agent/settings", "{}"}, {"POST", "/agent/chat", "{}"}} {
		if rec := hn.do(c[0], apiPath+c[1], c[2]); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without credentials = %d, want 401", c[0], c[1], rec.Code)
		}
		if rec := hn.do(c[0], apiPath+c[1], c[2], withBearer(token)); rec.Code != http.StatusForbidden || errorCode(t, rec) != "session_required" {
			t.Errorf("%s %s with a token = %d %s, want 403 session_required", c[0], c[1], rec.Code, rec.Body)
		}
	}

	rec := hn.do("PUT", apiPath+"/agent/settings", `{"base_url":"https://api.example.com/v1","model":"m","api_key":"sk-test"}`, withCookie(cookie))
	want := `{"base_url":"https://api.example.com/v1","model":"m","key_set":true,"enabled":true}`
	if got := strings.TrimSpace(rec.Body.String()); rec.Code != 200 || got != want {
		t.Errorf("PUT = %d %s, want %s", rec.Code, got, want)
	}
	if strings.Join(hn.agent.saved, " ") != "https://api.example.com/v1 m sk-test" {
		t.Errorf("saved %v", hn.agent.saved)
	}
	if rec := hn.do("GET", apiPath+"/agent/settings", "", withCookie(cookie)); strings.TrimSpace(rec.Body.String()) != want {
		t.Errorf("GET = %s", rec.Body)
	}
	if rec := hn.do("DELETE", apiPath+"/agent/settings", "{}", withCookie(cookie)); rec.Code != http.StatusNoContent || !hn.agent.cleared {
		t.Errorf("DELETE = %d, cleared %v", rec.Code, hn.agent.cleared)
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
