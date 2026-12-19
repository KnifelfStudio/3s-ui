package tgbot

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/telegram"
)

var t0 = time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)

func TestScreen(t *testing.T) {
	const me = 42
	private := func(mut ...func(*telegram.Message)) telegram.Update {
		m := &telegram.Message{From: &telegram.User{ID: me}, Chat: telegram.Chat{ID: me, Type: "private"}, Text: "/status"}
		for _, f := range mut {
			f(m)
		}
		return telegram.Update{UpdateID: 1, Message: m}
	}
	tests := []struct {
		name    string
		u       telegram.Update
		allowed []int64
		want    verdict
	}{
		{"allowed private text", private(), []int64{7, me}, accept},
		{"not a message (edited_message, callback…)", telegram.Update{UpdateID: 1}, []int64{me}, ignore},
		{"stranger in private", private(func(m *telegram.Message) { m.From.ID, m.Chat.ID = 99, 99 }), []int64{me}, stranger},
		{"empty allowlist lets nobody in", private(), nil, stranger},
		{"allowed user in a group", private(func(m *telegram.Message) { m.Chat = telegram.Chat{ID: -100123, Type: "group"} }), []int64{me, -100123}, ignore},
		{"supergroup", private(func(m *telegram.Message) { m.Chat.Type = "supergroup" }), []int64{me}, ignore},
		{"channel post", private(func(m *telegram.Message) { m.Chat.Type, m.From = "channel", nil }), []int64{me}, ignore},
		{"sender differs from the chat", private(func(m *telegram.Message) { m.From.ID = 7 }), []int64{7, me}, ignore},
		{"no sender", private(func(m *telegram.Message) { m.From = nil }), []int64{me}, ignore},
		{"sent by a bot", private(func(m *telegram.Message) { m.From.IsBot = true }), []int64{me}, ignore},
		{"forwarded (forward_origin)", private(func(m *telegram.Message) { m.ForwardOrigin = &struct{}{} }), []int64{me}, ignore},
		{"forwarded (forward_date)", private(func(m *telegram.Message) { m.ForwardDate = 1 }), []int64{me}, ignore},
		{"edited", private(func(m *telegram.Message) { m.EditDate = 1 }), []int64{me}, ignore},
		{"via an inline bot", private(func(m *telegram.Message) { m.ViaBot = &telegram.User{ID: 5, IsBot: true} }), []int64{me}, ignore},
		{"no text (sticker, photo)", private(func(m *telegram.Message) { m.Text = "" }), []int64{me}, ignore},
	}
	for _, tt := range tests {
		if got := screen(tt.u, tt.allowed); got != tt.want {
			t.Errorf("%s: screen = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestLimiter(t *testing.T) {
	l := limiter{}
	at := func(d time.Duration) time.Time { return t0.Add(d) }
	steps := []struct {
		chat int64
		at   time.Duration
		want bool
	}{
		{1, 0, true},
		{1, 500 * time.Millisecond, false}, // 一秒内第二条
		{2, 500 * time.Millisecond, true},  // 别的 chat 不受影响
		{1, time.Second, true},
	}
	for i, s := range steps {
		if got := l.allow(s.chat, at(s.at)); got != s.want {
			t.Fatalf("step %d: allow = %v, want %v", i, got, s.want)
		}
	}
	// 每分钟至多 20 条：从 1s 起每秒一条，到第 20 条为止都放行，第 21 条被拒，等最早的一条满一分钟后再放行。
	l = limiter{}
	for i := range 20 {
		if !l.allow(1, at(time.Duration(i)*time.Second)) {
			t.Fatalf("message %d rejected", i)
		}
	}
	if l.allow(1, at(20*time.Second)) || l.allow(1, at(59*time.Second)) {
		t.Error("the 21st message within a minute was allowed")
	}
	if !l.allow(1, at(60*time.Second)) {
		t.Error("rejected after the oldest one left the window")
	}
	// 时钟被调回：不至于一直拒绝。
	if !l.allow(1, at(-time.Hour)) {
		t.Error("rejected after the clock went back")
	}
}

func TestConfirms(t *testing.T) {
	c := confirms{}
	p := pending{code: "1234", userID: 3, name: "bob", expires: t0.Add(confirmTTL)}
	tests := []struct {
		name  string
		setup func()
		chat  int64
		code  string
		at    time.Duration
		want  outcome
	}{
		{"nothing pending", func() {}, 1, "1234", 0, noPending},
		{"right code", func() { c.open(1, p) }, 1, "1234", 29 * time.Second, confirmed},
		{"only once", func() {}, 1, "1234", 0, noPending},
		{"expired", func() { c.open(1, p) }, 1, "1234", confirmTTL, expired},
		{"wrong code cancels", func() { c.open(1, p) }, 1, "4321", 0, wrongCode},
		{"no second guess", func() {}, 1, "1234", 0, noPending},
		{"bound to the chat", func() { c.open(1, p) }, 2, "1234", 0, noPending},
		{"still there for its own chat", func() {}, 1, "1234", 0, confirmed},
		{"a new request replaces the old", func() { c.open(1, p); q := p; q.code, q.userID = "5678", 4; c.open(1, q) }, 1, "1234", 0, wrongCode},
	}
	for _, tt := range tests {
		tt.setup()
		got, res := c.take(tt.chat, tt.code, t0.Add(tt.at))
		if res != tt.want || (res == confirmed) != (got.userID != 0) {
			t.Errorf("%s: take = %+v, %v, want %v", tt.name, got, res, tt.want)
		}
	}
	// 替换之后的新操作用新码确认，目标是新的用户。
	q := p
	q.code, q.userID = "5678", 4
	c.open(1, p)
	c.open(1, q)
	if got, res := c.take(1, "5678", t0); res != confirmed || got.userID != 4 {
		t.Errorf("replaced = %+v, %v", got, res)
	}
}

func TestNewCode(t *testing.T) {
	seen := map[string]bool{}
	for range 200 {
		c := newCode()
		var n int
		if _, err := fmt.Sscanf(c, "%04d", &n); err != nil || len(c) != 4 {
			t.Fatalf("code %q", c)
		}
		seen[c] = true
	}
	if len(seen) < 100 {
		t.Errorf("only %d distinct codes in 200", len(seen))
	}
}

func TestNormalizeIDs(t *testing.T) {
	tests := []struct {
		in   []int64
		want []int64
		ok   bool
	}{
		{nil, []int64{}, true},
		{[]int64{42, 7, 42}, []int64{7, 42}, true},
		{[]int64{1, 2, 3, 4, 5}, []int64{1, 2, 3, 4, 5}, true},
		{[]int64{1, 2, 3, 4, 5, 6}, nil, false},
		{[]int64{0}, nil, false},
		{[]int64{-100123}, nil, false}, // 群组
		{[]int64{1 << 53}, nil, false}, // 超出 JS 安全整数
	}
	for _, tt := range tests {
		got, err := normalizeIDs(tt.in)
		var ie *InputError
		if (err == nil) != tt.ok || (err != nil && !errors.As(err, &ie)) || (tt.ok && fmt.Sprint(got) != fmt.Sprint(tt.want)) {
			t.Errorf("normalizeIDs(%v) = %v, %v", tt.in, got, err)
		}
	}
}
