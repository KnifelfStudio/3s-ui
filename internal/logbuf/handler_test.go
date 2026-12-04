package logbuf

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

func newLogger(lv slog.Leveler) (*slog.Logger, *Ring, *bytes.Buffer) {
	var out bytes.Buffer
	ring := NewRing(100, 1)
	next := slog.NewTextHandler(&out, &slog.HandlerOptions{Level: lv})
	return slog.New(NewHandler(next, ring, lv)), ring, &out
}

func TestHandlerFormatsIntoRing(t *testing.T) {
	long := strings.Repeat("é", maxValueBytes) // 两字节一个字符：截断点要落在字符边界上
	tests := []struct {
		name string
		log  func(l *slog.Logger)
		want string
	}{
		{"message only", func(l *slog.Logger) { l.Info("hello") }, "hello"},
		{"attrs", func(l *slog.Logger) { l.Info("started", "port", 8080, "ok", true) }, "started port=8080 ok=true"},
		{"quoting", func(l *slog.Logger) { l.Info("m", "err", errors.New("a b=c"), "empty", "") }, `m err="a b=c" empty=""`},
		{"newline stays on one line", func(l *slog.Logger) { l.Info("m", "v", "x\ny") }, `m v="x\ny"`},
		{"with attrs and group", func(l *slog.Logger) { l.With("mod", "core").WithGroup("g").Info("m", "k", 1) }, "m mod=core g.k=1"},
		{"group value", func(l *slog.Logger) { l.Info("m", slog.Group("req", "method", "GET")) }, "m req.method=GET"},
		{"redacted", func(l *slog.Logger) {
			l.Info("initial admin", "username", "admin", "password", "hunter2", "Authorization", "Bearer x", "bot_token", "1:abc", "tokens_revoked", 2)
		}, "initial admin username=admin password=[redacted] Authorization=[redacted] bot_token=[redacted] tokens_revoked=2"},
		{"long value truncated", func(l *slog.Logger) { l.Info("m", "v", long) }, "m v=" + strings.Repeat("é", maxValueBytes/2) + "…"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l, ring, out := newLogger(slog.LevelInfo)
			tt.log(l)
			got, _ := ring.Tail(1, LevelTrace)
			if len(got) != 1 || got[0].Text != tt.want {
				t.Fatalf("ring = %q\nwant  %q", texts(got), tt.want)
			}
			if got[0].Level != LevelInfo || got[0].Time.IsZero() {
				t.Errorf("entry = %+v, want info with a time", got[0])
			}
			if out.Len() == 0 {
				t.Error("the record did not reach the next handler")
			}
		})
	}
	// 标准输出（next）不受缓冲区的脱敏影响：初始密码只在那里出现一次，是有意的。
	l, _, out := newLogger(slog.LevelInfo)
	l.Info("initial admin", "password", "hunter2")
	if !strings.Contains(out.String(), "hunter2") {
		t.Errorf("stdout lost the value: %q", out)
	}
}

func TestHandlerLevelVar(t *testing.T) {
	lv := new(slog.LevelVar)
	l, ring, out := newLogger(lv)
	steps := []struct {
		set  slog.Level
		log  slog.Level
		want bool
	}{
		{slog.LevelInfo, slog.LevelDebug, false},
		{slog.LevelInfo, slog.LevelInfo, true},
		{slog.LevelDebug, slog.LevelDebug, true},
		{slog.LevelWarn, slog.LevelInfo, false},
		{slog.LevelWarn, slog.LevelError, true},
	}
	for i, s := range steps {
		lv.Set(s.set)
		_, before := ring.Tail(0, LevelTrace)
		outBefore := out.Len()
		l.Log(t.Context(), s.log, "m")
		_, after := ring.Tail(0, LevelTrace)
		if gotRing, gotOut := after > before, out.Len() > outBefore; gotRing != s.want || gotOut != s.want {
			t.Errorf("step %d: level %v, log %v: ring %v, stdout %v; want %v for both", i, s.set, s.log, gotRing, gotOut, s.want)
		}
	}
	got, _ := ring.Tail(10, LevelTrace)
	if len(got) != 3 || got[1].Level != LevelDebug || got[2].Level != LevelError {
		t.Errorf("levels in ring = %+v", got)
	}
}

func TestLevels(t *testing.T) {
	for _, tt := range []struct {
		in   string
		want Level
		ok   bool
	}{
		{"trace", LevelTrace, true}, {"DEBUG", LevelDebug, true}, {" info ", LevelInfo, true}, {"warn", LevelWarn, true},
		{"error", LevelError, true}, {"warning", 0, false}, {"fatal", 0, false}, {"", 0, false},
	} {
		got, err := ParseLevel(tt.in)
		if (err == nil) != tt.ok || (tt.ok && got != tt.want) {
			t.Errorf("ParseLevel(%q) = %v, %v", tt.in, got, err)
		}
		if err != nil && !errors.Is(err, ErrInvalidLevel) {
			t.Errorf("ParseLevel(%q) error %v is not ErrInvalidLevel", tt.in, err)
		}
		if tt.ok && got.String() != strings.TrimSpace(strings.ToLower(tt.in)) {
			t.Errorf("%v.String() = %q", got, got.String())
		}
	}
	for _, tt := range []struct {
		in   slog.Level
		want Level
	}{{slog.LevelDebug - 4, LevelTrace}, {slog.LevelDebug, LevelDebug}, {slog.LevelInfo, LevelInfo}, {slog.LevelInfo + 1, LevelInfo}, {slog.LevelWarn, LevelWarn}, {slog.LevelError, LevelError}, {slog.LevelError + 4, LevelError}} {
		if got := FromSlog(tt.in); got != tt.want {
			t.Errorf("FromSlog(%v) = %v, want %v", tt.in, got, tt.want)
		}
	}
	for _, l := range []Level{LevelDebug, LevelInfo, LevelWarn, LevelError} {
		if s, err := l.Slog(); err != nil || FromSlog(s) != l {
			t.Errorf("%v.Slog() = %v, %v", l, s, err)
		}
	}
	if _, err := LevelTrace.Slog(); !errors.Is(err, ErrInvalidLevel) {
		t.Errorf("trace.Slog() = %v, want ErrInvalidLevel", err)
	}
}

func TestClean(t *testing.T) {
	tests := []struct{ in, want string }{
		{"plain", "plain"},
		{"\x1b[36mINFO\x1b[0m started", "INFO started"},
		{"\x1b[1;31mbold red\x1b[m", "bold red"},
		{"\x1b]0;title\x07after", "after"},
		{"\x1b]8;;http://x\x1b\\link", "link"},
		{"cr\r\nlf", "crlf"},
		{"tab\tkept", "tab\tkept"},
		{"bell\x07 del\x7f", "bell del"},
		{"bad \xff utf8", "bad � utf8"},
		{"unterminated \x1b[31", "unterminated "},
		{"trailing esc\x1b", "trailing esc"},
		{"中文", "中文"},
	}
	for _, tt := range tests {
		if got := Clean(tt.in); got != tt.want {
			t.Errorf("Clean(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
	// 截断落在字符边界上。
	s := Clean(strings.Repeat("中", MaxLineBytes))
	if len(s) > MaxLineBytes || !strings.HasPrefix(strings.Repeat("中", MaxLineBytes), s) {
		t.Errorf("truncated to %d bytes, not on a rune boundary", len(s))
	}
}
