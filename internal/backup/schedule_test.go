package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/secret"
)

func TestNextRun(t *testing.T) {
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	on := Schedule{Enabled: true, EveryHours: 24}
	tests := []struct {
		name string
		s    Schedule
		last time.Time
		want time.Time
		ok   bool
	}{
		{"disabled", Schedule{EveryHours: 24}, now.Add(-48 * time.Hour), time.Time{}, false},
		{"never ran: now", on, time.Time{}, now, true},
		{"not due yet", on, now.Add(-2 * time.Hour), now.Add(22 * time.Hour), true},
		{"exactly due", on, now.Add(-24 * time.Hour), now, true},
		{"missed while stopped: now", on, now.Add(-100 * time.Hour), now, true},
		{"every hour", Schedule{Enabled: true, EveryHours: 1}, now.Add(-30 * time.Minute), now.Add(30 * time.Minute), true},
		{"small clock step back: still waits", on, now.Add(30 * time.Minute), now.Add(24*time.Hour + 30*time.Minute), true},
		{"clock reset far back: now", on, now.Add(5 * time.Hour), now, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := NextRun(tt.s, tt.last, now)
			if !got.Equal(tt.want) || ok != tt.ok {
				t.Errorf("NextRun = %v %v, want %v %v", got, ok, tt.want, tt.ok)
			}
		})
	}
}

// memStore 是内存里的 ScheduleStore；schedule 为 nil 表示没保存过。
type memStore struct {
	mu       sync.Mutex
	schedule *Schedule
	status   Status
}

func (m *memStore) Schedule(context.Context) (Schedule, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.schedule == nil {
		return Schedule{}, false, nil
	}
	return *m.schedule, true, nil
}

func (m *memStore) SaveSchedule(_ context.Context, s Schedule) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.schedule = &s
	return nil
}

func (m *memStore) Status(context.Context) (Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status, nil
}

func (m *memStore) SaveStatus(_ context.Context, s Status) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.status = s
	return nil
}

// memTarget 把文件存在内存里；failPut 非空时上传失败。
type memTarget struct {
	mu      sync.Mutex
	files   map[string][]byte
	failPut error
	values  map[string]string // 最近一次 New 收到的字段值
}

func (m *memTarget) Put(_ context.Context, name string, r io.ReadSeeker, size int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failPut != nil {
		return m.failPut
	}
	b, err := io.ReadAll(io.LimitReader(r, size))
	if err != nil {
		return err
	}
	m.files[name] = b
	return nil
}

func (m *memTarget) List(context.Context) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Sorted(maps.Keys(m.files)), nil
}

func (m *memTarget) Delete(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.files, name)
	return nil
}

func (m *memTarget) names() []string {
	n, _ := m.List(context.Background())
	return n
}

// 两种假目标共用一份文件：mem 在本机（可以不加密），far 是远端（必须设口令）。
func memSpecs(tg *memTarget) []TargetSpec {
	newTarget := func(v map[string]string) (Target, error) {
		if v["where"] == "bad" {
			return nil, &InputError{Msg: "bad where"}
		}
		tg.values = v
		return tg, nil
	}
	return []TargetSpec{
		{ID: "mem", Name: "Mem", Fields: []TargetField{{ID: "where", Label: "Where", Required: true}}, New: newTarget},
		{ID: "far", Name: "Far", Remote: true, Fields: []TargetField{
			{ID: "where", Label: "Where", Required: true},
			{ID: "token", Label: "Token", Secret: true, Required: true},
		}, New: newTarget},
	}
}

type testScheduler struct {
	*Scheduler
	store    *memStore
	target   *memTarget
	now      *time.Time
	failures []error
}

func newTestScheduler(t *testing.T, store *memStore, target *memTarget, now *time.Time) *testScheduler {
	t.Helper()
	svc := newTestService(t, sourceData(t), fakeDB{"db"})
	box, err := secret.New(bytes.Repeat([]byte{3}, secret.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	ts := &testScheduler{store: store, target: target, now: now}
	s, err := NewScheduler(SchedulerConfig{
		Service: svc.Service, Store: store, Secrets: box, Targets: memSpecs(target),
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: func() time.Time { return *now },
		OnFailure: func(err error) { ts.failures = append(ts.failures, err) },
	})
	if err != nil {
		t.Fatal(err)
	}
	ts.Scheduler = s
	return ts
}

func (ts *testScheduler) save(t *testing.T, in ScheduleInput) ScheduleView {
	t.Helper()
	v, err := ts.Update(context.Background(), in)
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	return v
}

func TestUpdateValidation(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	ts := newTestScheduler(t, &memStore{}, &memTarget{files: map[string][]byte{}}, &now)
	ok := ScheduleInput{Enabled: true, EveryHours: 24, Keep: 7, Target: "mem", Config: map[string]string{"where": "here"}}
	with := func(f func(*ScheduleInput)) ScheduleInput {
		in := ok
		in.Config = maps.Clone(ok.Config)
		f(&in)
		return in
	}
	tests := []struct {
		name string
		in   ScheduleInput
		msg  string
	}{
		{"every 0", with(func(in *ScheduleInput) { in.EveryHours = 0 }), "every_hours"},
		{"every too large", with(func(in *ScheduleInput) { in.EveryHours = 169 }), "every_hours"},
		{"keep 0", with(func(in *ScheduleInput) { in.Keep = 0 }), "keep"},
		{"keep too large", with(func(in *ScheduleInput) { in.Keep = 366 }), "keep"},
		{"unknown target", with(func(in *ScheduleInput) { in.Target = "ftp" }), "unknown target"},
		{"missing field", with(func(in *ScheduleInput) { in.Config = nil }), "where is required"},
		{"target rejects the values", with(func(in *ScheduleInput) { in.Config["where"] = "bad" }), "bad where"},
		{"short passphrase", with(func(in *ScheduleInput) { in.Passphrase = "short" }), "at least"},
		{"set and clear", with(func(in *ScheduleInput) { in.Passphrase = "long enough"; in.ClearPassphrase = true }), "not both"},
		{"remote without a passphrase", ScheduleInput{EveryHours: 24, Keep: 7, Target: "far", Config: map[string]string{"where": "x", "token": "t"}}, "passphrase is required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ts.Update(context.Background(), tt.in)
			var ie *InputError
			if !errors.As(err, &ie) || !strings.Contains(err.Error(), tt.msg) {
				t.Errorf("err = %v, want an input error about %q", err, tt.msg)
			}
		})
	}
	if ts.store.schedule != nil {
		t.Error("an invalid schedule was saved")
	}
}

// 口令与秘密字段只写不读：视图里只有"是否已设置"，存库的是密文。
func TestScheduleViewHidesSecrets(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	ts := newTestScheduler(t, &memStore{}, &memTarget{files: map[string][]byte{}}, &now)
	v := ts.save(t, ScheduleInput{Enabled: true, EveryHours: 24, Keep: 7, Target: "far", Config: map[string]string{"where": "x", "token": "tok-SECRET"}, Passphrase: "pass-SECRET"})
	if !v.Configured || !v.PassphraseSet || !v.Set["token"] || v.Schedule.Sealed != nil || v.Schedule.Config["where"] != "x" {
		t.Errorf("view = %+v", v)
	}
	b, _ := json.Marshal(v)
	stored, _ := json.Marshal(ts.store.schedule)
	for _, s := range []string{string(b), string(stored)} {
		if strings.Contains(s, "SECRET") {
			t.Errorf("a secret is visible: %s", s)
		}
	}
	if !v.NextRun.Equal(now) {
		t.Errorf("NextRun = %v, want now (never ran)", v.NextRun)
	}

	// 换了目标：旧目标的秘密不带过去，口令保留。
	v = ts.save(t, ScheduleInput{EveryHours: 24, Keep: 7, Target: "mem", Config: map[string]string{"where": "y"}})
	if !v.PassphraseSet || len(v.Set) != 0 || !v.NextRun.IsZero() {
		t.Errorf("after switching targets: %+v", v)
	}
	// 本机目标可以清除口令。
	v = ts.save(t, ScheduleInput{EveryHours: 24, Keep: 7, Target: "mem", Config: map[string]string{"where": "y"}, ClearPassphrase: true})
	if v.PassphraseSet {
		t.Error("the passphrase was not cleared")
	}
}

// 到点执行、按份数清理、失败记录、错过补跑、重启后不重复。
func TestSchedulerTick(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	store := &memStore{}
	target := &memTarget{files: map[string][]byte{"notes.txt": []byte("keep"), "cantabox-backup-20250101-000000.tar.gz": []byte("manual export")}}
	ts := newTestScheduler(t, store, target, &now)

	// 保存过但停用：不执行。
	ts.save(t, ScheduleInput{EveryHours: 6, Keep: 2, Target: "far", Config: map[string]string{"where": "x", "token": "t"}, Passphrase: "long enough"})
	if ran, err := ts.tick(ctx); ran || err != nil {
		t.Fatalf("disabled tick = %v %v", ran, err)
	}
	ts.save(t, ScheduleInput{Enabled: true, EveryHours: 6, Keep: 2, Target: "far", Config: map[string]string{"where": "x"}})

	// 没跑过：立即执行，文件加密、名字带 UTC 时间。
	if ran, err := ts.tick(ctx); !ran || err != nil {
		t.Fatalf("first tick = %v %v", ran, err)
	}
	first := scheduledName(now, true)
	if !slices.Contains(target.names(), first) || !encrypted(target.files[first]) {
		t.Fatalf("files = %v", target.names())
	}
	if target.values["token"] != "t" {
		t.Errorf("the target got %v", target.values)
	}
	st := store.status
	if !st.LastRunAt.Equal(now) || !st.LastOKAt.Equal(now) || st.LastError != "" || st.LastFile != first || st.LastSize != int64(len(target.files[first])) || st.Files != 1 {
		t.Errorf("status = %+v", st)
	}

	// 没到点：不执行。
	now = now.Add(5 * time.Hour)
	if ran, _ := ts.tick(ctx); ran {
		t.Fatal("ran before it was due")
	}
	// 到点：执行，并只留最新 2 份，别的文件不动。
	for i := range 3 {
		now = now.Add(6 * time.Hour)
		if ran, err := ts.tick(ctx); !ran || err != nil {
			t.Fatalf("tick %d = %v %v", i, ran, err)
		}
	}
	want := []string{"cantabox-backup-20250101-000000.tar.gz", scheduledName(now.Add(-6*time.Hour), true), scheduledName(now, true), "notes.txt"}
	if got := target.names(); !slices.Equal(got, want) {
		t.Errorf("after pruning: %v, want %v", got, want)
	}
	if store.status.Files != 2 {
		t.Errorf("Files = %d", store.status.Files)
	}

	// 失败：记 LastError、交给 OnFailure，保留上一次成功的信息，不清理。
	okAt, okFile := store.status.LastOKAt, store.status.LastFile
	target.failPut = errors.New("disk full")
	now = now.Add(6 * time.Hour)
	if ran, err := ts.tick(ctx); !ran || err == nil {
		t.Fatalf("failing tick = %v %v", ran, err)
	}
	st = store.status
	if !strings.Contains(st.LastError, "disk full") || !st.LastRunAt.Equal(now) || !st.LastOKAt.Equal(okAt) || st.LastFile != okFile || len(ts.failures) != 1 {
		t.Errorf("after a failure: %+v, failures %v", st, ts.failures)
	}
	// 失败也算一次：下一次从它起算，不会每一轮都重试。
	if ran, _ := ts.tick(ctx); ran {
		t.Error("retried right after a failure")
	}
	target.failPut = nil

	// 面板停了两天再启动：新的 Scheduler 读到存库的状态，补跑一次；再"重启"一次不会重复。
	now = now.Add(48 * time.Hour)
	ts2 := newTestScheduler(t, store, target, &now)
	if ran, err := ts2.tick(ctx); !ran || err != nil {
		t.Fatalf("catch-up tick = %v %v", ran, err)
	}
	ts3 := newTestScheduler(t, store, target, &now)
	if ran, _ := ts3.tick(ctx); ran {
		t.Error("a restart ran the backup again")
	}
	if store.status.LastError != "" {
		t.Errorf("LastError after recovery = %q", store.status.LastError)
	}
}

// 不加密的本机目标：文件是 .tar.gz；口令解不开（主密钥换了）时远端目标拒绝上传明文。
func TestSchedulerPassphraseRules(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	store := &memStore{}
	target := &memTarget{files: map[string][]byte{}}
	ts := newTestScheduler(t, store, target, &now)
	ts.save(t, ScheduleInput{Enabled: true, EveryHours: 24, Keep: 3, Target: "mem", Config: map[string]string{"where": "x"}})
	if _, err := ts.tick(ctx); err != nil {
		t.Fatal(err)
	}
	if name := scheduledName(now, false); encrypted(target.files[name]) || len(target.files[name]) == 0 {
		t.Errorf("files = %v", target.names())
	}

	ts.save(t, ScheduleInput{Enabled: true, EveryHours: 24, Keep: 3, Target: "far", Config: map[string]string{"where": "x", "token": "t"}, Passphrase: "long enough"})
	other, _ := secret.New(bytes.Repeat([]byte{4}, secret.KeySize))
	ts.cfg.Secrets = other // 换了主密钥：存库的口令与凭据打不开
	if v, err := ts.Get(ctx); err != nil || v.PassphraseSet || v.Set["token"] {
		t.Errorf("view with an unreadable secret = %+v %v", v, err)
	}
	now = now.Add(25 * time.Hour)
	if ran, err := ts.tick(ctx); !ran || err == nil || !strings.Contains(err.Error(), "passphrase") {
		t.Errorf("tick = %v %v", ran, err)
	}
	if len(target.names()) != 1 {
		t.Errorf("an unencrypted backup went to a remote target: %v", target.names())
	}
}

// 立即备份经 Run 的协程执行：不论是否启用；进行中再点是 ErrRunning；没保存过计划不能点。
func TestRunNow(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	store := &memStore{}
	target := &memTarget{files: map[string][]byte{}}
	ts := newTestScheduler(t, store, target, &now)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); ts.Run(ctx) }()
	defer func() { cancel(); <-done }()

	var ie *InputError
	if err := ts.RunNow(ctx); !errors.As(err, &ie) {
		t.Fatalf("RunNow without a schedule = %v", err)
	}
	ts.save(t, ScheduleInput{EveryHours: 24, Keep: 3, Target: "mem", Config: map[string]string{"where": "x"}})
	if err := ts.RunNow(ctx); err != nil {
		t.Fatal(err)
	}
	if err := ts.RunNow(ctx); !errors.Is(err, ErrRunning) {
		t.Errorf("second RunNow = %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for ts.running.Load() {
		if time.Now().After(deadline) {
			t.Fatal("the backup did not finish")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if store.status.LastFile != scheduledName(now, false) || len(target.names()) != 1 {
		t.Errorf("status = %+v, files %v", store.status, target.names())
	}
}
