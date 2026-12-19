package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/faillog"
	"github.com/KnifelfStudio/cantabox/internal/secret"
)

type memStore struct {
	mu        sync.Mutex
	settings  *Settings
	reminders map[string]Reminder
	saves     int // SaveReminders 的次数
}

func (m *memStore) Settings(context.Context) (Settings, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.settings == nil {
		return Settings{}, false, nil
	}
	// 走一遍 JSON：与真实存储一样，读出来的是一份拷贝。
	b, _ := json.Marshal(m.settings)
	var s Settings
	return s, true, json.Unmarshal(b, &s)
}

func (m *memStore) SaveSettings(_ context.Context, s Settings) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.settings = &s
	return nil
}

func (m *memStore) Reminders(context.Context) (map[string]Reminder, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]Reminder{}
	for k, v := range m.reminders {
		out[k] = v
	}
	return out, nil
}

func (m *memStore) SaveReminders(_ context.Context, r map[string]Reminder) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reminders, m.saves = r, m.saves+1
	return nil
}

// fakeChannel 记下发出的消息；err 非 nil 时发送失败，block 非 nil 时等它关闭。
type fakeChannel struct {
	mu    sync.Mutex
	sent  []Message
	err   error
	block chan struct{}
}

func (c *fakeChannel) Send(ctx context.Context, m Message) error {
	if c.block != nil {
		select {
		case <-c.block:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return c.err
	}
	c.sent = append(c.sent, m)
	return nil
}

func (c *fakeChannel) titles() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for _, m := range c.sent {
		out = append(out, m.Title)
	}
	return out
}

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time          { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) Advance(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

type fixture struct {
	svc   *Service
	store *memStore
	ch    *fakeChannel
	clock *fakeClock
	logs  *bytes.Buffer
	usage map[Kind]float64
	items []Deadline
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	box, err := secret.New(bytes.Repeat([]byte{3}, secret.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{store: &memStore{}, ch: &fakeChannel{}, clock: &fakeClock{t: t0}, logs: &bytes.Buffer{}, usage: map[Kind]float64{}}
	spec := ChannelSpec{
		ID: "fake", Name: "Fake",
		Fields: []Field{{ID: "token", Label: "Token", Secret: true, Required: true}, {ID: "to", Label: "To", Required: true}},
		New: func(v map[string]string) (Channel, error) {
			if strings.HasPrefix(v["token"], "bad") {
				return nil, &InputError{Msg: "token format"}
			}
			return f.ch, nil
		},
	}
	f.svc, err = NewService(Config{
		Store: f.store, Secrets: box, Channels: []ChannelSpec{spec}, Now: f.clock.Now, Loc: time.UTC,
		Log:       slog.New(slog.NewTextHandler(f.logs, nil)),
		Usage:     func() map[Kind]float64 { return f.usage },
		Deadlines: func(context.Context) ([]Deadline, error) { return f.items, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// enable 保存一份启用的设置。
func (f *fixture) enable(t *testing.T, mutate ...func(*Input)) {
	t.Helper()
	in := Input{Enabled: true, Channel: "fake", Config: map[string]string{"token": "tok-SECRET", "to": "me"}, CooldownMinutes: 30, Recovery: true}
	for _, m := range mutate {
		m(&in)
	}
	if _, err := f.svc.Update(context.Background(), in); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) flush() {
	f.svc.flush(context.Background(), faillog.New(slog.New(slog.NewTextHandler(io.Discard, nil)), "", ""))
}

func TestEmitDropsOldestWhenFull(t *testing.T) {
	f := newFixture(t)
	for i := range queueSize + 6 {
		f.svc.Emit(Event{Kind: KindBackupFailed, Title: string(rune('A' + i%26))})
	}
	if len(f.svc.queue) != queueSize || f.svc.status.Dropped != 6 || f.svc.queue[0].Title != "G" {
		t.Errorf("queue %d dropped %d first %q", len(f.svc.queue), f.svc.status.Dropped, f.svc.queue[0].Title)
	}
	if !f.svc.queue[0].At.Equal(t0) {
		t.Errorf("At = %v, want the emit time", f.svc.queue[0].At)
	}
}

// 通道卡住时 Emit 照样立即返回：调用方是核心的监督协程、证书事件的消费协程。
func TestEmitDoesNotBlockOnASlowChannel(t *testing.T) {
	f := newFixture(t)
	f.enable(t)
	f.ch.block = make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); f.svc.Run(ctx) }()
	start := time.Now()
	for i := range 500 {
		f.svc.Emit(Event{Kind: KindBackupFailed, Key: string(rune(i))})
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("500 emits took %v with a stuck channel", d)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(flushTimeout + 2*time.Second):
		t.Fatal("Run did not return after the flush timeout")
	}
	close(f.ch.block)
}

func TestFlushCooldownAndRecovery(t *testing.T) {
	f := newFixture(t)
	f.enable(t)
	cpu := func(recovered bool) Event { return Event{Kind: KindCPU, Title: "cpu", Recovered: recovered} }
	steps := []struct {
		advance time.Duration
		ev      Event
		sent    string // 发出的标题，空表示没发
	}{
		{0, cpu(false), "【告警】cpu"},
		{10 * time.Minute, cpu(false), ""}, // 冷却中
		{0, Event{Kind: KindDisk, Title: "disk", Severity: SeverityCritical}, "【严重】disk"},
		{time.Minute, cpu(true), "【恢复】cpu"},
		{time.Minute, cpu(false), "【告警】cpu"},                            // 恢复清掉了冷却
		{0, Event{Kind: KindMemory, Title: "mem", Recovered: true}, ""}, // 没告警过的恢复不发
		{31 * time.Minute, cpu(false), "【告警】cpu"},
	}
	for i, s := range steps {
		f.clock.Advance(s.advance)
		before := len(f.ch.titles())
		f.svc.Emit(s.ev)
		f.flush()
		got := f.ch.titles()
		switch {
		case s.sent == "" && len(got) != before:
			t.Fatalf("step %d: sent %q, want nothing", i, got[len(got)-1])
		case s.sent != "" && (len(got) != before+1 || got[len(got)-1] != s.sent):
			t.Fatalf("step %d: sent %v, want %q", i, got[before:], s.sent)
		}
	}
	if st := f.svc.status; st.Sent != 5 || st.Suppressed != 1 || st.LastError != "" {
		t.Errorf("status = %+v", st)
	}
	// 消息带着事件的时间。
	if body := f.ch.sent[0].Body; !strings.Contains(body, "2026-11-01 12:00:00") {
		t.Errorf("body = %q", body)
	}
}

func TestFlushRespectsSwitches(t *testing.T) {
	f := newFixture(t)
	f.svc.Emit(Event{Kind: KindCPU, Title: "never saved"})
	f.flush()
	f.enable(t, func(in *Input) {
		in.Rules = map[Kind]Rule{KindBackupFailed: {Enabled: false}}
		in.Recovery = false
	})
	f.svc.Emit(Event{Kind: KindBackupFailed, Title: "disabled kind"})
	f.svc.Emit(Event{Kind: KindCPU, Title: "on"})
	f.svc.Emit(Event{Kind: KindCPU, Title: "back", Recovered: true}) // 不发恢复，但冷却清掉了
	f.svc.Emit(Event{Kind: KindCPU, Title: "again"})
	f.flush()
	if got := strings.Join(f.ch.titles(), ","); got != "【告警】on,【告警】again" {
		t.Errorf("sent %s", got)
	}
	f.enable(t, func(in *Input) { in.Enabled = false })
	f.svc.Emit(Event{Kind: KindDisk, Title: "off"})
	f.flush()
	if n := len(f.ch.titles()); n != 2 {
		t.Errorf("sent while disabled: %v", f.ch.titles())
	}
}

// 发送失败记进状态（不含凭据）、不占冷却：同一件事下一次还会试。
func TestFlushFailure(t *testing.T) {
	f := newFixture(t)
	f.enable(t)
	f.ch.err = errors.New("telegram: 400 Bad Request: chat not found")
	f.svc.Emit(Event{Kind: KindBackupFailed, Title: "b"})
	f.flush()
	if st := f.svc.status; st.LastError != f.ch.err.Error() || !st.LastErrorAt.Equal(t0) || st.Sent != 0 {
		t.Errorf("status = %+v", st)
	}
	f.ch.err = nil
	f.svc.Emit(Event{Kind: KindBackupFailed, Title: "b"})
	f.flush()
	if st := f.svc.status; len(f.ch.titles()) != 1 || st.LastError != "" || st.Sent != 1 {
		t.Errorf("after recovery: sent %v status %+v", f.ch.titles(), st)
	}
}

// 发送失败的告警按退避重试，通道恢复后补发；次数用完放弃；恢复通知不重试。
func TestFailedAlertIsRetried(t *testing.T) {
	f := newFixture(t)
	f.enable(t)
	f.ch.err = errors.New("network down")
	f.svc.Emit(Event{Kind: KindBackupFailed, Title: "b"})
	f.flush()
	if f.svc.requeueDue() {
		t.Fatal("retry released before its backoff elapsed")
	}
	f.ch.err = nil
	f.clock.Advance(retryStep)
	if !f.svc.requeueDue() {
		t.Fatal("retry not released after the backoff")
	}
	f.flush()
	if got := f.ch.titles(); len(got) != 1 {
		t.Errorf("sent %v, want the alert delivered once after the channel came back", got)
	}

	f.ch.err = errors.New("still down")
	f.svc.Emit(Event{Kind: KindBackupFailed, Key: "k", Title: "c"})
	f.flush()
	for range maxTries {
		f.clock.Advance(maxTries * retryStep)
		if f.svc.requeueDue() {
			f.flush()
		}
	}
	if f.svc.requeueDue() || len(f.svc.retry) != 0 || f.svc.status.Dropped != 1 {
		t.Errorf("retry=%d dropped=%d, want the alert dropped after %d failed tries", len(f.svc.retry), f.svc.status.Dropped, maxTries)
	}
}

func TestUpdateNoEcho(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	base := Input{Enabled: true, Channel: "fake", Config: map[string]string{"token": "tok-SECRET", "to": "me"}, CooldownMinutes: 30, Recovery: true}

	// 没保存过：缺省设置，没有凭据。
	v, err := f.svc.Get(ctx)
	if err != nil || v.Configured || v.Enabled || v.Channel != "fake" || v.CooldownMinutes != 30 || !v.Recovery || !v.Rules[KindCPU].Enabled || v.Rules[KindCPU].Threshold[0] != 90 {
		t.Fatalf("default view = %+v, %v", v, err)
	}

	// 格式不对的一律拒绝。
	for _, bad := range []func(*Input){
		func(in *Input) { in.Config = map[string]string{"token": "bad-1", "to": "me"} },
		func(in *Input) { in.Config = map[string]string{"token": "a b", "to": "me"} },
		func(in *Input) { in.Config = map[string]string{"to": "me"} },
		func(in *Input) { in.Config["extra"] = "x" },
		func(in *Input) { in.Channel = "smtp" },
		func(in *Input) { in.CooldownMinutes = 0 },
		func(in *Input) { in.Rules = map[Kind]Rule{"nope": {}} },
		func(in *Input) { in.Rules = map[Kind]Rule{KindCPU: {Enabled: true, Threshold: []int{101}}} },
		func(in *Input) { in.Rules = map[Kind]Rule{KindCPU: {Enabled: true, Threshold: []int{80, 90}}} },
		func(in *Input) { in.Rules = map[Kind]Rule{KindCore: {Enabled: true, Threshold: []int{1}}} },
		func(in *Input) {
			in.Rules = map[Kind]Rule{KindCertExpiring: {Enabled: true, Threshold: []int{1, 2, 3, 4, 5, 6}}}
		},
	} {
		in := base
		in.Config = map[string]string{"token": "tok-SECRET", "to": "me"}
		bad(&in)
		var ie *InputError
		if _, err := f.svc.Update(ctx, in); !errors.As(err, &ie) {
			t.Errorf("Update(%+v) = %v, want an input error", in, err)
		} else if strings.Contains(err.Error(), "bad-1") {
			t.Errorf("the value is in the error: %v", err)
		}
	}

	// 响应里没有秘密字段的值。
	v, err = f.svc.Update(ctx, base)
	if err != nil || !v.Configured || !v.Set["token"] || v.Config["to"] != "me" || v.Config["token"] != "" {
		t.Fatalf("save = %+v, %v", v, err)
	}
	if b, _ := json.Marshal(v); strings.Contains(string(b), "SECRET") {
		t.Errorf("a secret is in the view: %s", b)
	}
	if f.store.settings == nil || strings.Contains(string(mustJSON(t, f.store.settings)), "SECRET") {
		t.Errorf("the stored settings hold the token in clear: %s", mustJSON(t, f.store.settings))
	}

	// 只改开关、阈值、冷却，秘密字段留空保持原值。阈值去重并从大到小排。
	rulesOnly := base
	rulesOnly.Config = map[string]string{"to": "me"}
	rulesOnly.CooldownMinutes, rulesOnly.Recovery, rulesOnly.Enabled = 5, false, false
	rulesOnly.Rules = map[Kind]Rule{KindCPU: {Enabled: false, Threshold: []int{70}}, KindCertExpiring: {Enabled: true, Threshold: []int{3, 30, 3, 10}}}
	v, err = f.svc.Update(ctx, rulesOnly)
	if err != nil || v.Enabled || v.CooldownMinutes != 5 || v.Recovery || v.Rules[KindCPU].Enabled || v.Rules[KindCPU].Threshold[0] != 70 ||
		fmt.Sprint(v.Rules[KindCertExpiring].Threshold) != "[30 10 3]" || !v.Rules[KindMemory].Enabled || !v.Set["token"] {
		t.Fatalf("rules-only update = %+v, %v", v, err)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestTestMessage(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	if err := f.svc.Test(ctx); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("Test before saving = %v", err)
	}
	f.enable(t, func(in *Input) { in.Enabled = false }) // 关着也能测试
	if err := f.svc.Test(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.ch.titles(); len(got) != 1 || got[0] != "【测试】cantabox 通知" {
		t.Errorf("sent %v", got)
	}
	var soon *TooSoonError
	f.clock.Advance(30 * time.Second)
	if err := f.svc.Test(ctx); !errors.As(err, &soon) || soon.RetryAfter != 30*time.Second {
		t.Errorf("second test within a minute = %v", err)
	}
	f.clock.Advance(30 * time.Second)
	f.ch.err = errors.New("telegram: 401 Unauthorized")
	var se *SendError
	if err := f.svc.Test(ctx); !errors.As(err, &se) || se.Error() != "telegram: 401 Unauthorized" {
		t.Errorf("failing test = %v", err)
	}
	if st := f.svc.status; st.LastError != "telegram: 401 Unauthorized" || st.Sent != 1 {
		t.Errorf("status = %+v", st)
	}
}

func TestCheckResources(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.enable(t, func(in *Input) {
		in.Rules = map[Kind]Rule{KindMemory: {Enabled: false}, KindDisk: {Enabled: true, Threshold: []int{1}}}
	})
	tick := func(cpu, mem, disk float64) {
		f.usage = map[Kind]float64{KindCPU: cpu, KindMemory: mem, KindDisk: disk}
		f.svc.checkResources(ctx)
		f.clock.Advance(resourceEvery)
	}
	for range 6 { // 0–50 秒：还不到一分钟
		tick(95, 99, 0.6)
	}
	if len(f.svc.queue) != 0 {
		t.Fatalf("alerted before a minute: %+v", f.svc.queue)
	}
	tick(95, 99, 0.6) // 第 60 秒
	if len(f.svc.queue) != 1 || f.svc.queue[0].Kind != KindCPU || !strings.Contains(f.svc.queue[0].Body, "95%") {
		t.Fatalf("queue = %+v, want one CPU alert (memory is switched off, disk 0.6%% is under 1%%)", f.svc.queue)
	}
	f.svc.queue = nil
	for range 7 {
		tick(50, 99, 2) // 磁盘超过 1%；CPU 低于 80%
	}
	var kinds []string
	for _, ev := range f.svc.queue {
		k := string(ev.Kind)
		if ev.Recovered {
			k += "/recovered"
		}
		kinds = append(kinds, k)
	}
	if strings.Join(kinds, " ") != "resource.cpu/recovered resource.disk" {
		t.Errorf("events = %v", kinds)
	}
	// 读不出来的一项不算任何一侧。
	f.svc.queue = nil
	for range 10 {
		f.usage = map[Kind]float64{}
		f.svc.checkResources(ctx)
		f.clock.Advance(resourceEvery)
	}
	if len(f.svc.queue) != 0 {
		t.Errorf("events without readings: %+v", f.svc.queue)
	}
}

func TestCheckDeadlines(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.items = []Deadline{
		{Kind: KindCertExpiring, ID: "3", Name: "证书 a.example.com", At: t0.Add(5*day + time.Hour)},
		{Kind: KindUserExpiring, ID: "7", Name: "用户 bob", At: t0.Add(30 * day)},
	}
	if err := f.svc.checkDeadlines(ctx); err != nil || len(f.svc.queue) != 0 || f.store.saves != 0 {
		t.Fatalf("while disabled: err %v queue %v saves %d", err, f.svc.queue, f.store.saves)
	}
	f.enable(t)
	if err := f.svc.checkDeadlines(ctx); err != nil {
		t.Fatal(err)
	}
	if len(f.svc.queue) != 1 || f.svc.queue[0].Title != "证书将到期" || !strings.Contains(f.svc.queue[0].Body, "a.example.com 将于 2026-11-06 13:00 到期，还剩 5 天") {
		t.Fatalf("queue = %+v", f.svc.queue)
	}
	if r := f.store.reminders["cert.expiring:3"]; r.Days != 7 {
		t.Errorf("reminders = %+v", f.store.reminders)
	}
	// 再查一次、"重启"之后再查：不重复，也不重复写库。
	f.svc.queue = nil
	if err := f.svc.checkDeadlines(ctx); err != nil || len(f.svc.queue) != 0 || f.store.saves != 1 {
		t.Errorf("second check: err %v queue %v saves %d", err, f.svc.queue, f.store.saves)
	}
	restarted, _ := NewService(f.svc.cfg)
	if err := restarted.checkDeadlines(ctx); err != nil || len(restarted.queue) != 0 {
		t.Errorf("after a restart: err %v queue %v", err, restarted.queue)
	}
	// 过期了：再提醒一次，严重级别。
	f.clock.Advance(6 * day)
	if err := f.svc.checkDeadlines(ctx); err != nil || len(f.svc.queue) != 1 || f.svc.queue[0].Severity != SeverityCritical || !strings.Contains(f.svc.queue[0].Body, "已于") {
		t.Errorf("expired: err %v queue %+v", err, f.svc.queue)
	}
}

// 面板关闭时把队列里剩下的发完（限时）。
func TestRunFlushesOnShutdown(t *testing.T) {
	f := newFixture(t)
	f.enable(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Run 一开始就看到取消：只剩关闭前的那次 flush
	f.svc.Emit(Event{Kind: KindBackupFailed, Title: "last words"})
	f.svc.Run(ctx)
	if got := f.ch.titles(); len(got) != 1 || got[0] != "【告警】last words" {
		t.Errorf("sent %v", got)
	}
}

// Credential 给 Telegram Bot 复用通道的 Token：不论通知是否启用；没保存、通道不对、字段没设置、解不开都是 ErrNotConfigured。
func TestCredential(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	if _, err := f.svc.Credential(ctx, "fake", "token"); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("before saving = %v", err)
	}
	f.enable(t, func(in *Input) { in.Enabled = false })
	for _, tt := range []struct {
		channel, field, want string
		ok                   bool
	}{
		{"fake", "token", "tok-SECRET", true},
		{"fake", "to", "me", true},
		{"other", "token", "", false},
		{"fake", "missing", "", false},
	} {
		got, err := f.svc.Credential(ctx, tt.channel, tt.field)
		if got != tt.want || (err == nil) != tt.ok || (err != nil && !errors.Is(err, ErrNotConfigured)) {
			t.Errorf("Credential(%s, %s) = %q, %v", tt.channel, tt.field, got, err)
		}
	}
	f.store.settings.Sealed = []byte("garbage") // 主密钥换了
	if _, err := f.svc.Credential(ctx, "fake", "token"); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("undecryptable = %v", err)
	}
}
