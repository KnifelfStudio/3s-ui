package logbuf

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// maxValueBytes 是缓冲区里单个属性值的上限：一个很长的错误原文不该挤掉同一行里的其他属性。
const maxValueBytes = 1024

// sensitiveKeys 是缓冲区里一律不记值的属性名（小写，按最后一段比较；另外以 _password、_token、_secret 结尾的也算）。
// 面板的约定是不把凭据写进日志，这是给日志页加的第二道保险：缓冲区经网页给出，而首次启动时
// 管理员的初始密码就是以 password 记进日志的（标准输出里照常有它，那是它唯一出现的地方）。
var sensitiveKeys = map[string]bool{
	"password": true, "passwd": true, "passphrase": true, "secret": true, "token": true,
	"authorization": true, "cookie": true, "set-cookie": true, "credential": true, "credentials": true,
	"private_key": true, "api_key": true,
}

func sensitive(key string) bool {
	key = strings.ToLower(key)
	return sensitiveKeys[key] || strings.HasSuffix(key, "_password") || strings.HasSuffix(key, "_token") || strings.HasSuffix(key, "_secret")
}

// Handler 把每条记录交给 next（标准输出），同时写进 Ring（日志页）。最低级别由 level 决定，
// 运行时改它（*slog.LevelVar）同时影响两边：next 应当用同一个 level 构造。
type Handler struct {
	next  slog.Handler
	ring  *Ring
	level slog.Leveler
	attrs string // WithAttrs 预先格式化好的属性（" k=v" 串）
	group string // WithGroup 累积的前缀，如 "a.b."
}

func NewHandler(next slog.Handler, ring *Ring, level slog.Leveler) *Handler {
	return &Handler{next: next, ring: ring, level: level}
}

func (h *Handler) Enabled(_ context.Context, l slog.Level) bool { return l >= h.level.Level() }

// Handle 先写缓冲区再交给 next；写缓冲区不会阻塞。缓冲区里的一行是"消息 k=v …"，时间与级别另存在 Entry 里。
func (h *Handler) Handle(ctx context.Context, r slog.Record) error {
	var b strings.Builder
	b.WriteString(r.Message)
	b.WriteString(h.attrs)
	r.Attrs(func(a slog.Attr) bool {
		appendAttr(&b, h.group, a)
		return true
	})
	h.ring.Add(Entry{Time: r.Time, Level: FromSlog(r.Level), Text: b.String()})
	if !h.next.Enabled(ctx, r.Level) {
		return nil
	}
	return h.next.Handle(ctx, r)
}

func (h *Handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	var b strings.Builder
	for _, a := range attrs {
		appendAttr(&b, h.group, a)
	}
	c := *h
	c.next, c.attrs = h.next.WithAttrs(attrs), h.attrs+b.String()
	return &c
}

func (h *Handler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	c := *h
	c.next, c.group = h.next.WithGroup(name), h.group+name+"."
	return &c
}

// appendAttr 按 slog.TextHandler 的样子写 " key=value"（组展开成带点的键），值过长截断，敏感的键不记值。
func appendAttr(b *strings.Builder, prefix string, a slog.Attr) {
	v := a.Value.Resolve()
	if v.Kind() == slog.KindGroup {
		if a.Key != "" {
			prefix += a.Key + "."
		}
		for _, ga := range v.Group() {
			appendAttr(b, prefix, ga)
		}
		return
	}
	if a.Key == "" {
		return // slog 的约定：空键的属性忽略
	}
	b.WriteByte(' ')
	b.WriteString(prefix + a.Key)
	b.WriteByte('=')
	if sensitive(a.Key) {
		b.WriteString("[redacted]")
		return
	}
	s := v.String()
	if len(s) > maxValueBytes {
		cut := maxValueBytes
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut] + "…"
	}
	if needsQuote(s) {
		s = strconv.Quote(s)
	}
	b.WriteString(s)
}

func needsQuote(s string) bool {
	if s == "" {
		return true
	}
	for _, r := range s {
		if r == ' ' || r == '=' || r == '"' || !unicode.IsPrint(r) {
			return true
		}
	}
	return false
}
