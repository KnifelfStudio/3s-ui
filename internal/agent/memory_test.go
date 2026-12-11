package agent

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func memoryText(t *testing.T, s *Service) string {
	t.Helper()
	m, err := s.Memory(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return m.Text
}

func TestRemember(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestService(t)
	for _, entry := range []string{"  node.example.com 套了 CF\n用 WS  ", "偏好：回答简短", "偏好：回答简短"} {
		if _, err := s.remember(ctx, entry); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := memoryText(t, s), "node.example.com 套了 CF 用 WS\n偏好：回答简短"; got != want {
		t.Fatalf("memory = %q, want %q", got, want)
	}
	for _, bad := range []string{
		"", "  \n ", strings.Repeat("长", 201),
		"链接 vless://abc@h:443", "订阅 https://panel.example.com/sub/abc",
		"用户 2dd61d93-75d8-4da4-ac0e-6aece7eac365", "密码 aG9sZHNlY3JldDEyMzQ1Njc4OTA",
	} {
		var in *InputError
		if _, err := s.remember(ctx, bad); !errors.As(err, &in) {
			t.Errorf("remember(%q) = %v; want InputError", bad, err)
		}
	}
	if _, err := s.SaveMemory(ctx, memoryText(t, s), strings.TrimSpace(strings.Repeat(strings.Repeat("满", 199)+"\n", 20))); err != nil { // 3999 字
		t.Fatal(err)
	}
	var in *InputError
	if _, err := s.remember(ctx, "再来一条"); !errors.As(err, &in) {
		t.Errorf("remember when full = %v; want InputError", err)
	}
}

func TestMemoryEdit(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestService(t)
	got, err := s.SaveMemory(ctx, "", " a \r\n\n b \n")
	if err != nil || got.Text != "a\nb" {
		t.Fatalf("SaveMemory = %+v, %v", got, err)
	}
	var in *InputError
	for _, bad := range []string{strings.Repeat("x ", 101), "ok\ntrojan://p@h:1", strings.Repeat(strings.Repeat("满", 200)+"\n", 20)} {
		if _, err := s.SaveMemory(ctx, "a\nb", bad); !errors.As(err, &in) {
			t.Errorf("SaveMemory(%.20q) = %v; want InputError", bad, err)
		}
	}
	if err := s.Forget(ctx, "a"); err != nil || memoryText(t, s) != "b" {
		t.Fatalf("Forget = %v, memory %q", err, memoryText(t, s))
	}
	if err := s.Forget(ctx, "a"); !errors.Is(err, ErrNoEntry) {
		t.Errorf("Forget twice = %v; want ErrNoEntry", err)
	}
	if got, err := s.SaveMemory(ctx, "b", ""); err != nil || got.Text != "" {
		t.Fatalf("clearing = %+v, %v", got, err)
	}
}

// 编辑期间对话里记了新的一条：按旧内容改出来的全文不能盖掉它。
func TestMemoryEditConflict(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestService(t)
	if _, err := s.SaveMemory(ctx, "", "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.remember(ctx, "b"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveMemory(ctx, "a", "a2"); !errors.Is(err, ErrMemoryChanged) {
		t.Errorf("stale save = %v; want ErrMemoryChanged", err)
	}
	if got := memoryText(t, s); got != "a\nb" {
		t.Errorf("memory = %q", got)
	}
}

func TestChatMemory(t *testing.T) {
	ctx := context.Background()
	model := newFakeModel(t, sayCall("1", "remember", `{"text":"MEMO-NEW"}`), sayText("好"))
	s := chatService(t, model)
	if _, err := s.SaveMemory(ctx, "", "MEMO-OLD"); err != nil {
		t.Fatal(err)
	}
	sent := func(i int) string {
		return quote(model.bodies[i]["messages"].([]any)[0].(map[string]any)["content"].(string))
	}
	offered := func(i int) bool {
		return slices.ContainsFunc(model.bodies[i]["tools"].([]any), func(v any) bool {
			return v.(map[string]any)["function"].(map[string]any)["name"] == "remember"
		})
	}

	// 缺省关：不给工具、不带进会话，模型硬要调也写不进去。
	events, err := ask(s)
	if err != nil {
		t.Fatal(err)
	}
	if offered(0) || strings.Contains(sent(0), "MEMO-OLD") {
		t.Error("memory leaked into a chat while switched off")
	}
	if r := events[2]; r.Type != "result" || !r.Failed || memoryText(t, s) != "MEMO-OLD" {
		t.Errorf("remember while off = %+v, memory %q", r, memoryText(t, s))
	}

	if err := s.SetMemoryEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	if st, _ := s.Status(ctx); !st.Memory {
		t.Error("Status.Memory = false after enabling")
	}
	model.bodies = nil
	if events, err = ask(s); err != nil {
		t.Fatal(err)
	}
	if !offered(0) || !strings.Contains(sent(0), "MEMO-OLD") {
		t.Error("memory not offered to the model")
	}
	if r := events[2]; r.Failed || r.Tool != "remember" || r.Text != "MEMO-NEW" {
		t.Errorf("remember result = %+v", r)
	}
	if got := memoryText(t, s); got != "MEMO-OLD\nMEMO-NEW" {
		t.Errorf("memory = %q", got)
	}
}

func TestTidy(t *testing.T) {
	ctx := context.Background()
	model := newFakeModel(t, sayText("```\n- 合并后\n```"))
	s := chatService(t, model)
	now := time.Date(2026, 12, 11, 8, 0, 0, 0, time.UTC)
	s.cfg.Now = func() time.Time { return now }
	tidy := func(wantRequests int) {
		t.Helper()
		if err := s.tidy(ctx); err != nil {
			t.Fatal(err)
		}
		if len(model.bodies) != wantRequests {
			t.Fatalf("model requests = %d, want %d", len(model.bodies), wantRequests)
		}
	}
	if _, err := s.SaveMemory(ctx, "", "一\n二"); err != nil {
		t.Fatal(err)
	}
	tidy(0) // 记忆关着
	if err := s.SetMemoryEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	tidy(1)
	if _, ok := model.bodies[0]["tools"]; ok {
		t.Error("tidy offered tools")
	}
	m, _ := s.Memory(ctx)
	if m.Text != "合并后" || !m.CanRestore || !m.TidiedAt.Equal(now) {
		t.Fatalf("after tidy = %+v", m)
	}
	now = now.Add(48 * time.Hour)
	tidy(1) // 内容没变
	if _, err := s.remember(ctx, "三"); err != nil {
		t.Fatal(err)
	}
	tidy(2)
	if _, err := s.remember(ctx, "四"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	tidy(2) // 一天一次

	got, err := s.RestoreMemory(ctx)
	if err != nil || got.Text != "合并后\n三" || got.CanRestore {
		t.Fatalf("RestoreMemory = %+v, %v", got, err)
	}
	now = now.Add(48 * time.Hour)
	tidy(2) // 恢复出来的内容不马上又整理
	var in *InputError
	if _, err := s.RestoreMemory(ctx); !errors.As(err, &in) {
		t.Errorf("restore twice = %v; want InputError", err)
	}
}

// 结果不能用、请求失败或整理期间内容被改过：原文留着。
func TestTidyKeepsOriginal(t *testing.T) {
	ctx := context.Background()
	var edit func()
	for _, tt := range []struct {
		name    string
		reply   string
		status  int
		edit    bool
		wantErr bool
	}{
		{name: "empty", reply: sayText(" \n"), wantErr: true},
		{name: "too long", reply: sayText(strings.Repeat("长", 201)), wantErr: true},
		{name: "secret", reply: sayText("vmess://abc"), wantErr: true},
		{name: "model error", reply: `{"error":"no"}`, status: http.StatusInternalServerError, wantErr: true},
		{name: "edited meanwhile", reply: sayText("合并后"), edit: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			model := newFakeModel(t, tt.reply)
			if tt.status != 0 {
				model.status = tt.status
			}
			s := chatService(t, model)
			if err := s.SetMemoryEnabled(ctx, true); err != nil {
				t.Fatal(err)
			}
			if _, err := s.SaveMemory(ctx, "", "原文"); err != nil {
				t.Fatal(err)
			}
			want := "原文"
			if tt.edit {
				want = "改过了"
				edit = func() { _, _ = s.SaveMemory(ctx, "原文", want) }
				s.cfg.HTTP = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
					edit()
					return http.DefaultTransport.RoundTrip(r)
				})}
			}
			if err := s.tidy(ctx); (err != nil) != tt.wantErr {
				t.Errorf("tidy = %v", err)
			}
			if m, _ := s.Memory(ctx); m.Text != want || m.CanRestore || !m.TidiedAt.IsZero() {
				t.Errorf("memory = %+v, want %q untouched", m, want)
			}
		})
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
