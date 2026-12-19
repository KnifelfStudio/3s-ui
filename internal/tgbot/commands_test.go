package tgbot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/KnifelfStudio/cantabox/internal/sysinfo"
	"github.com/KnifelfStudio/cantabox/internal/telegram"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

// 假数据里故意带着订阅令牌：回复里绝不能出现它（以及任何凭据样的东西）。
const subSecret = "SUBTOKEN-SECRET-abc123"

type fakeUsers struct {
	mu     sync.Mutex
	users  []user.User
	setErr error
	sets   []string // "id:enabled"
}

func newFakeUsers() *fakeUsers {
	expires := t0.Add(50 * time.Hour)
	return &fakeUsers{users: []user.User{
		{ID: 1, Name: "alice", Enabled: true, QuotaBytes: 10 << 30, Used: 1536 << 20, ResetDay: 1, SubToken: subSecret + "1", State: user.StateActive, ExpiresAt: &expires},
		{ID: 2, Name: "Bob", Enabled: true, QuotaBytes: 1 << 30, Used: 1 << 30, SubToken: subSecret + "2", State: user.StateExhausted},
		{ID: 3, Name: "张 三", Enabled: false, SubToken: subSecret + "3", State: user.StateDisabled, Used: 300 << 20},
	}}
}

func (f *fakeUsers) List(context.Context) ([]user.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]user.User(nil), f.users...), nil
}

func (f *fakeUsers) SetEnabled(_ context.Context, id int64, enabled bool) (user.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sets = append(f.sets, fmt.Sprintf("%d:%v", id, enabled))
	if f.setErr != nil {
		return user.User{}, f.setErr
	}
	for i := range f.users {
		if f.users[i].ID == id {
			f.users[i].Enabled = enabled
			f.users[i].State = user.StateActive
			if !enabled {
				f.users[i].State = user.StateDisabled
			}
			return f.users[i], nil
		}
	}
	return user.User{}, user.ErrNotFound
}

func (f *fakeUsers) enabled(id int64) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, u := range f.users {
		if u.ID == id {
			return u.Enabled
		}
	}
	return false
}

type fakeSystem struct {
	snap sysinfo.Snapshot
	err  error
}

func (f fakeSystem) Snapshot() (sysinfo.Snapshot, error) { return f.snap, f.err }

type fakeCore struct{ st CoreStatus }

func (f fakeCore) Status(context.Context) CoreStatus { return f.st }

type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) Now() time.Time          { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *testClock) Advance(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

func newTestBot(users *fakeUsers, clock *testClock, logs *bytes.Buffer) *bot {
	return &bot{
		users: users,
		system: fakeSystem{snap: sysinfo.Snapshot{CPUPercent: 12.4, Memory: sysinfo.Usage{Used: 1 << 30, Total: 4 << 30}, Disk: sysinfo.Usage{Used: 10 << 30, Total: 40 << 30},
			RxRate: 1536, TxRate: 2 << 20, Uptime: 76 * time.Hour, Unavailable: []sysinfo.Metric{sysinfo.MetricNetwork}}},
		core:  fakeCore{st: CoreStatus{State: "running", Version: "1.14.4", Uptime: 2 * time.Hour, Stats: true}},
		now:   clock.Now,
		loc:   time.UTC,
		code:  func() string { return "0420" },
		log:   slog.New(slog.NewTextHandler(logs, nil)),
		limit: limiter{}, confirms: confirms{},
	}
}

func TestParse(t *testing.T) {
	tests := []struct {
		in, cmd, arg string
		ok           bool
	}{
		{"/status", "status", "", true},
		{"  /Status  ", "status", "", true},
		{"/status@my_cbx_bot", "status", "", true},
		{"/traffic@my_cbx_bot   张 三  ", "traffic", "张 三", true},
		{"/disable\talice", "disable", "alice", true},
		{"/disable  alice  bob ", "disable", "alice  bob", true},
		{"/", "", "", true},
		{"/@bot", "", "", true},
		{"/stat-us", "", "", true},
		{"/" + strings.Repeat("a", 33), "", "", true},
		{"status", "", "", false},
		{"hello /status", "", "", false},
	}
	for _, tt := range tests {
		cmd, arg, ok := parse(tt.in)
		if cmd != tt.cmd || arg != tt.arg || ok != tt.ok {
			t.Errorf("parse(%q) = %q, %q, %v, want %q, %q, %v", tt.in, cmd, arg, ok, tt.cmd, tt.arg, tt.ok)
		}
	}
}

// 一个白名单里的 chat 依次发命令（每条之间隔 3.1 秒，躲开每分钟 20 条的限频），看回复与副作用。
func TestHandle(t *testing.T) {
	ctx := context.Background()
	users := newFakeUsers()
	clock := &testClock{t: t0}
	var logs bytes.Buffer
	b := newTestBot(users, clock, &logs)
	var replies []string
	say := func(chat int64, text string) string {
		clock.Advance(3100 * time.Millisecond)
		r := b.handle(ctx, chat, text)
		replies = append(replies, r)
		return r
	}
	expect := func(chat int64, text string, want ...string) {
		t.Helper()
		got := say(chat, text)
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Errorf("%q → %q, want it to contain %q", text, got, w)
			}
		}
	}

	expect(1, "/start", "/status", "/disable 用户名", "/confirm")
	expect(1, "/help@bot", "/traffic 用户名")
	expect(1, "hello", "/help")
	expect(1, "/reboot", "没有这个命令")
	expect(1, "/status "+strings.Repeat("x", maxIncoming), "太长")
	expect(1, "/status", "CPU：12%", "内存：1 GB / 4 GB，25%", "磁盘：10 GB / 40 GB，25%", "网络：读取失败", "开机：3 天 4 小时", "sing-box：运行中 1.14.4，已运行 2 小时")
	expect(1, "/core", "sing-box：运行中", "版本：1.14.4", "流量统计：可用", "已运行：2 小时")
	expect(1, "/users", "用户（3）", "alice：正常", "Bob：流量用尽", "张 三：已停用")
	expect(1, "/traffic", "本周期流量（3）", "alice：1.5 GB / 10 GB，15%（正常）", "Bob：1 GB / 1 GB，100%（流量用尽）", "张 三：300 MB / 不限（已停用）")
	expect(1, "/traffic alice", "用户「alice」", "状态：正常", "本周期已用：1.5 GB / 10 GB，15%", "到期：2026-11-23 14:00（还剩 2 天 1 小时）", "流量重置：每月 1 日")
	expect(1, "/traffic 张 三", "用户「张 三」", "到期：永不过期", "流量重置：不重置")
	expect(1, "/traffic bob", "没有名为「bob」的用户（区分大小写）")
	expect(1, "/traffic "+strings.Repeat("长", 65), "1–64")
	expect(1, "/disable", "用法：/disable 用户名")
	expect(1, "/enable alice", "已经是启用状态")
	expect(1, "/disable 张 三", "已经是停用状态")
	expect(1, "/confirm 0420", "没有待确认的操作")

	// 停用：先给确认码，别的 chat 拿这个码确认不了，自己确认后才真正调用 SetEnabled。
	expect(1, "/disable alice", "将停用用户「alice」", "30 秒内发送 /confirm 0420 确认")
	if len(users.sets) != 0 {
		t.Fatalf("SetEnabled before confirming: %v", users.sets)
	}
	expect(2, "/confirm 0420", "没有待确认的操作")
	expect(1, "/confirm", "用法")
	expect(1, "/confirm 0420", "已停用用户「alice」", "当前状态：已停用")
	if users.enabled(1) || fmt.Sprint(users.sets) != "[1:false]" {
		t.Errorf("after confirming: sets %v", users.sets)
	}
	expect(1, "/confirm 0420", "没有待确认的操作") // 一次性

	// 错码：作废，不能再猜。过期：同样作废。
	expect(1, "/enable alice", "将启用用户「alice」", "仍是暂停的")
	expect(1, "/confirm 1111", "确认码不对，操作已取消")
	expect(1, "/confirm 0420", "没有待确认的操作")
	expect(1, "/enable alice", "将启用用户「alice」")
	clock.Advance(confirmTTL)
	expect(1, "/confirm 0420", "确认码已过期")
	if users.enabled(1) || len(users.sets) != 1 {
		t.Errorf("a wrong or expired code changed something: %v", users.sets)
	}

	// SetEnabled 失败：原因简要说明，内部细节只进日志。
	for _, tt := range []struct {
		err  error
		want string
	}{
		{user.ErrNotFound, "已经不存在了"},
		{errors.New("sing-box rejected the configuration: FATAL /data/core/config.json: bad"), "没能启用用户「alice」，没有做任何改动"},
		{errors.New("database is locked: SELECT * FROM users"), "没有做任何改动"},
	} {
		users.setErr = tt.err
		expect(1, "/enable alice", "将启用")
		got := say(1, "/confirm 0420")
		if !strings.Contains(got, tt.want) || strings.Contains(got, "/data/") || strings.Contains(got, "SELECT") {
			t.Errorf("SetEnabled error %v → %q", tt.err, got)
		}
	}

	// 限频：一秒内第二条静默丢弃。
	if r := b.handle(ctx, 1, "/status"); r != "" {
		t.Errorf("rate-limited command answered: %q", r)
	}

	for _, r := range replies {
		if strings.Contains(r, subSecret) || strings.Contains(r, "/sub/") {
			t.Errorf("a reply leaks a subscription token: %q", r)
		}
		if n := len(utf16.Encode([]rune(r))); n > telegram.MaxText {
			t.Errorf("reply has %d UTF-16 units", n)
		}
	}
}

// 用户多到一条消息放不下时截断并说明，整条不超过 Telegram 的上限。
func TestListIsClipped(t *testing.T) {
	users := &fakeUsers{}
	for i := range 400 {
		users.users = append(users.users, user.User{ID: int64(i + 1), Name: fmt.Sprintf("用户%03d-%s", i, strings.Repeat("名", 20)), Enabled: true, State: user.StateActive, SubToken: subSecret})
	}
	clock := &testClock{t: t0}
	b := newTestBot(users, clock, &bytes.Buffer{})
	for _, cmd := range []string{"/users", "/traffic"} {
		clock.Advance(2 * time.Second)
		r := b.handle(context.Background(), 1, cmd)
		if n := len(utf16.Encode([]rune(r))); n > telegram.MaxText || !strings.Contains(r, "个用户没有列出") {
			t.Errorf("%s: %d units, tail %q", cmd, n, r[max(0, len(r)-120):])
		}
	}
}

func TestStatusWhenMetricsAreMissing(t *testing.T) {
	clock := &testClock{t: t0}
	b := newTestBot(newFakeUsers(), clock, &bytes.Buffer{})
	b.core = fakeCore{st: CoreStatus{State: "failed", Restarts: 5, LastError: "exit status 1", Version: "1.14.4"}}
	for _, tt := range []struct {
		err  error
		want string
	}{{sysinfo.ErrNotReady, "还在采集第一轮数据"}, {sysinfo.ErrUnavailable, "读取失败"}} {
		b.system = fakeSystem{err: tt.err}
		clock.Advance(2 * time.Second)
		if r := b.handle(context.Background(), 1, "/status"); !strings.Contains(r, tt.want) || !strings.Contains(r, "sing-box：已失败") {
			t.Errorf("%v → %q", tt.err, r)
		}
	}
	clock.Advance(2 * time.Second)
	if r := b.handle(context.Background(), 1, "/core"); !strings.Contains(r, "自动重启：5 次") || !strings.Contains(r, "最近的错误：exit status 1") || !strings.Contains(r, "手动启动") {
		t.Errorf("/core → %q", r)
	}
}

func TestFormat(t *testing.T) {
	for n, want := range map[int64]string{0: "0 B", 512: "512 B", 1024: "1 KB", 1536: "1.5 KB", 5 << 30: "5 GB", -1: "0 B"} {
		if got := formatBytes(n); got != want {
			t.Errorf("formatBytes(%d) = %q, want %q", n, got, want)
		}
	}
	for d, want := range map[time.Duration]string{0: "0 秒", 8 * time.Second: "8 秒", 312 * time.Second: "5 分 12 秒", 76*time.Hour + 5*time.Minute: "3 天 4 小时", 72*time.Hour + 5*time.Minute: "3 天 5 分"} {
		if got := formatDuration(d); got != want {
			t.Errorf("formatDuration(%v) = %q, want %q", d, got, want)
		}
	}
}
