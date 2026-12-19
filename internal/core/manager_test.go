package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/store"
)

// fixture 把真实的 SQLite、真实的 Supervisor 与假核心接在一起；
// 配置内容由测试通过 set 指定，Manager 看到的是一个"数据库生成的配置"。
type fixture struct {
	t   *testing.T
	db  *store.DB
	sup *Supervisor
	mgr *Manager
	bin string
	dir string // 核心目录

	mu  sync.Mutex
	cfg []byte
}

func newFixture(t *testing.T, health HealthCheck, wrap func(Process) Process) *fixture {
	t.Helper()
	return newFixtureWith(t, health, wrap, SupervisorConfig{})
}

func newFixtureWith(t *testing.T, health HealthCheck, wrap func(Process) Process, supCfg SupervisorConfig) *fixture {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Init(ctx); err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, db: db, bin: fakeBinary(t), dir: filepath.Join(t.TempDir(), "core")}
	if err := store.NewSettings(db).Set(ctx, SettingBinaryPath, f.bin); err != nil {
		t.Fatal(err)
	}
	if supCfg.StopGrace == 0 {
		supCfg.StopGrace = 200 * time.Millisecond
	}
	f.sup = NewSupervisor(supCfg)
	var proc Process = f.sup
	if wrap != nil {
		proc = wrap(proc)
	}
	f.mgr, err = NewManager(Options{Dir: f.dir, DB: db, Builder: builderFunc(f.build), Process: proc, Health: health})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = f.mgr.Stop(context.Background())
		_ = db.Close()
	})
	return f
}

var testHealth = HealthCheck{Window: 3 * time.Second}

type builderFunc func(ctx context.Context, q store.Querier, f Features) ([]byte, error)

func (b builderFunc) Build(ctx context.Context, q store.Querier, f Features) ([]byte, error) {
	return b(ctx, q, f)
}

func (f *fixture) build(context.Context, store.Querier, Features) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cfg, nil
}

// set 指定下一次生成的配置。
func (f *fixture) set(o fakeOpts) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cfg = fakeConfig(o)
	return f.cfg
}

// startWith 以给定配置启动核心并等到运行。
func (f *fixture) startWith(o fakeOpts) []byte {
	f.t.Helper()
	cfg := f.set(o)
	if err := f.mgr.Start(context.Background()); err != nil {
		f.t.Fatalf("Start: %v", err)
	}
	if st := f.mgr.Status(context.Background()); st.State != StateRunning {
		f.t.Fatalf("after Start state = %v, want running", st.State)
	}
	return cfg
}

func (f *fixture) file(name string) []byte {
	f.t.Helper()
	b, err := os.ReadFile(filepath.Join(f.dir, name))
	if err != nil {
		return nil
	}
	return b
}

// lastMarker 返回运行中的核心最近一次声明的配置标记，即它当前跑的是哪份配置。
func (f *fixture) lastMarker() string {
	logs := f.sup.Logs()
	for i := len(logs) - 1; i >= 0; i-- {
		if _, m, ok := strings.Cut(logs[i], "config marker="); ok {
			return m
		}
	}
	return ""
}

func (f *fixture) listDir() []string {
	entries, err := os.ReadDir(f.dir)
	if err != nil {
		f.t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names
}

func TestApplyCheckFailureLeavesEverythingUntouched(t *testing.T) {
	f := newFixture(t, testHealth, nil)
	v1 := f.startWith(fakeOpts{Marker: "v1"})
	before := f.mgr.Status(context.Background())

	f.set(fakeOpts{Marker: "v2", CheckFail: "unknown outbound type: nope"})
	err := f.mgr.Apply(context.Background(), f.db)

	var ce *CheckError
	if !errors.As(err, &ce) || !strings.Contains(ce.Output, "unknown outbound type: nope") {
		t.Fatalf("Apply = %v, want *CheckError carrying sing-box's message", err)
	}
	if got := f.file(liveName); string(got) != string(v1) {
		t.Errorf("live config changed to %q", got)
	}
	if got := f.listDir(); strings.Join(got, ",") != liveName {
		t.Errorf("core dir = %v, want only the live config (candidate discarded, no backup made)", got)
	}
	after := f.mgr.Status(context.Background())
	if after.State != StateRunning || after.PID != before.PID {
		t.Errorf("process was touched: before %+v, after %+v", before, after)
	}
}

func TestApplySuccessReplacesConfigAndKeepsBackup(t *testing.T) {
	f := newFixture(t, testHealth, nil)
	v1 := f.startWith(fakeOpts{Marker: "v1"})
	pid := f.mgr.Status(context.Background()).PID

	v2 := f.set(fakeOpts{Marker: "v2"})
	if err := f.mgr.Apply(context.Background(), f.db); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	if got := f.file(liveName); string(got) != string(v2) {
		t.Errorf("live = %q, want the new config", got)
	}
	if got := f.file(backupName); string(got) != string(v1) {
		t.Errorf("backup = %q, want the previous config", got)
	}
	if got := f.listDir(); strings.Join(got, ",") != liveName+","+backupName {
		t.Errorf("core dir = %v, want exactly live + backup (no temp or candidate files)", got)
	}
	st := f.mgr.Status(context.Background())
	if st.State != StateRunning || st.PID == pid || f.lastMarker() != "v2" {
		t.Errorf("status %+v marker %q (old pid %d), want a restarted core running v2", st, f.lastMarker(), pid)
	}
	if st.Version != "9.9.9-fake" {
		t.Errorf("version = %q", st.Version)
	}
}

func TestApplyActivationFailureRollsBack(t *testing.T) {
	tests := []struct {
		name    string
		health  HealthCheck
		bad     fakeOpts
		wantMsg string
	}{
		{
			name:    "core exits at startup",
			health:  testHealth,
			bad:     fakeOpts{Marker: "bad", NoReady: true, ExitAfterMS: intp(0), ExitCode: 1},
			wantMsg: "crashing on demand",
		},
		{
			name:    "core never reports ready",
			health:  testHealth, // 窗口留足：回滚时旧配置的核心也要在同样的窗口内就绪，race 下假核心启动要 1 秒左右
			bad:     fakeOpts{Marker: "bad", NoReady: true},
			wantMsg: "no ready signal",
		},
		{
			name:    "core dies right after ready, inside the settle window",
			health:  HealthCheck{Window: 3 * time.Second, Settle: time.Second},
			bad:     fakeOpts{Marker: "bad", ExitAfterMS: intp(100), ExitCode: 1},
			wantMsg: "crashing on demand",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, tt.health, nil)
			v1 := f.startWith(fakeOpts{Marker: "v1"})

			f.set(tt.bad)
			err := f.mgr.Apply(context.Background(), f.db)

			var ae *ActivationError
			if !errors.As(err, &ae) {
				t.Fatalf("Apply = %v, want *ActivationError", err)
			}
			if !ae.Restored || ae.RestoreErr != nil {
				t.Errorf("error = %+v, want restored cleanly", ae)
			}
			if !strings.Contains(err.Error(), tt.wantMsg) {
				t.Errorf("error %q does not carry the failure reason %q", err, tt.wantMsg)
			}
			if got := f.file(liveName); string(got) != string(v1) {
				t.Errorf("live = %q, want the previous config restored", got)
			}
			st := f.mgr.Status(context.Background())
			if st.State != StateRunning || f.lastMarker() != "v1" {
				t.Errorf("status %+v marker %q, want the previous config running again", st, f.lastMarker())
			}
		})
	}
}

func TestStartFailureWithoutPreviousConfigRemovesIt(t *testing.T) {
	f := newFixture(t, testHealth, nil)
	f.set(fakeOpts{NoReady: true, ExitAfterMS: intp(0), ExitCode: 1})

	err := f.mgr.Start(context.Background())

	var ae *ActivationError
	if !errors.As(err, &ae) {
		t.Fatalf("Start = %v, want *ActivationError", err)
	}
	if got := f.file(liveName); got != nil {
		t.Errorf("live config %q survived a failed first start", got)
	}
	if st := f.mgr.Status(context.Background()); st.State != StateStopped {
		t.Errorf("state = %v, want stopped", st.State)
	}
}

// flakyProcess 在第 failFrom 次及之后的 Start 失败，用来制造"恢复旧配置时又失败"。
type flakyProcess struct {
	Process
	starts   int
	failFrom int
}

func (p *flakyProcess) Start(spec Spec) error {
	p.starts++
	if p.starts >= p.failFrom {
		return errors.New("injected start failure")
	}
	return p.Process.Start(spec)
}

func TestApplyReportsWhenRollbackAlsoFails(t *testing.T) {
	f := newFixture(t, testHealth, func(p Process) Process { return &flakyProcess{Process: p, failFrom: 2} })
	v1 := f.startWith(fakeOpts{Marker: "v1"})

	f.set(fakeOpts{Marker: "v2"})
	err := f.mgr.Apply(context.Background(), f.db)

	var ae *ActivationError
	if !errors.As(err, &ae) || ae.Restored || ae.RestoreErr == nil {
		t.Fatalf("Apply = %v (%+v), want *ActivationError with RestoreErr", err, ae)
	}
	if !strings.Contains(err.Error(), "restoring the previous configuration also failed") {
		t.Errorf("error %q should say the rollback failed too", err)
	}
	// 配置文件仍然被恢复了——下次手动启动时用的是上一份可用配置。
	if got := f.file(liveName); string(got) != string(v1) {
		t.Errorf("live = %q, want the previous config on disk", got)
	}
}

func TestApplyUnchangedConfigDoesNotRestart(t *testing.T) {
	f := newFixture(t, testHealth, nil)
	f.startWith(fakeOpts{Marker: "v1"})
	pid := f.mgr.Status(context.Background()).PID

	if err := f.mgr.Apply(context.Background(), f.db); err != nil {
		t.Fatal(err)
	}
	if st := f.mgr.Status(context.Background()); st.PID != pid {
		t.Errorf("pid changed %d -> %d: an unchanged config must not drop connections", pid, st.PID)
	}
	if got := f.listDir(); strings.Join(got, ",") != liveName {
		t.Errorf("core dir = %v, want no candidate/backup leftovers", got)
	}
}

func TestApplyAfterStopOnlyUpdatesConfig(t *testing.T) {
	f := newFixture(t, testHealth, nil)
	f.startWith(fakeOpts{Marker: "v1"})
	if err := f.mgr.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}

	v2 := f.set(fakeOpts{Marker: "v2"})
	if err := f.mgr.Apply(context.Background(), f.db); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if st := f.mgr.Status(context.Background()); st.State != StateStopped {
		t.Errorf("Apply revived a core the admin stopped: %+v", st)
	}
	if got := f.file(liveName); string(got) != string(v2) {
		t.Errorf("live = %q, want the validated new config on disk", got)
	}

	if err := f.mgr.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.lastMarker() != "v2" {
		t.Errorf("Start ran %q, want v2", f.lastMarker())
	}
}

func TestApplyCallsAreSerialized(t *testing.T) {
	f := newFixture(t, testHealth, nil)
	f.startWith(fakeOpts{})
	var inflight, maxSeen atomic.Int32
	f.mgr.opts.Builder = builderFunc(func(ctx context.Context, q store.Querier, _ Features) ([]byte, error) {
		n := inflight.Add(1)
		for { // 记录同时进入 Builder 的最大个数
			m := maxSeen.Load()
			if n <= m || maxSeen.CompareAndSwap(m, n) {
				break
			}
		}
		for range 20 {
			runtime.Gosched() // 给别的 Apply 抢进来的机会；串行化正确时它们进不来
		}
		inflight.Add(-1)
		return fakeConfig(fakeOpts{}), nil
	})

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- f.mgr.Apply(context.Background(), f.db)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("Apply: %v", err)
		}
	}
	if got := maxSeen.Load(); got != 1 {
		t.Errorf("%d Apply calls ran concurrently, want 1", got)
	}
}

func TestApplyHonorsContext(t *testing.T) {
	t.Run("already cancelled", func(t *testing.T) {
		f := newFixture(t, testHealth, nil)
		v1 := f.startWith(fakeOpts{Marker: "v1"})
		f.set(fakeOpts{Marker: "v2"})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := f.mgr.Apply(ctx, f.db); !errors.Is(err, context.Canceled) {
			t.Fatalf("Apply = %v, want context.Canceled", err)
		}
		if got := f.file(liveName); string(got) != string(v1) {
			t.Errorf("live changed to %q", got)
		}
	})

	t.Run("cancelled while waiting for another Apply", func(t *testing.T) {
		f := newFixture(t, testHealth, nil)
		f.startWith(fakeOpts{})
		entered, release := make(chan struct{}), make(chan struct{})
		var once sync.Once
		f.mgr.opts.Builder = builderFunc(func(context.Context, store.Querier, Features) ([]byte, error) {
			once.Do(func() { close(entered); <-release })
			return fakeConfig(fakeOpts{}), nil
		})
		first := make(chan error, 1)
		go func() { first <- f.mgr.Apply(context.Background(), f.db) }()
		<-entered // 第一个 Apply 已持有串行锁

		ctx, cancel := context.WithCancel(context.Background())
		second := make(chan error, 1)
		go func() { second <- f.mgr.Apply(ctx, f.db) }()
		cancel()
		if err := <-second; !errors.Is(err, context.Canceled) {
			t.Errorf("waiting Apply = %v, want context.Canceled", err)
		}
		close(release)
		if err := <-first; err != nil {
			t.Errorf("first Apply = %v", err)
		}
	})

	t.Run("cancelled during the health check still rolls back", func(t *testing.T) {
		f := newFixture(t, HealthCheck{Window: 10 * time.Second}, nil)
		v1 := f.startWith(fakeOpts{Marker: "v1"})
		f.set(fakeOpts{Marker: "v2", NoReady: true})

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		result := make(chan error, 1)
		go func() { result <- f.mgr.Apply(ctx, f.db) }()
		waitFor(t, "the new core to be launched", func() bool { return f.lastMarker() == "v2" })
		cancel()

		err := <-result
		var ae *ActivationError
		if !errors.As(err, &ae) || !errors.Is(err, context.Canceled) || !ae.Restored {
			t.Fatalf("Apply = %v, want a restored *ActivationError wrapping context.Canceled", err)
		}
		if got := f.file(liveName); string(got) != string(v1) {
			t.Errorf("live = %q, want the previous config", got)
		}
		if st := f.mgr.Status(context.Background()); st.State != StateRunning || f.lastMarker() != "v1" {
			t.Errorf("status %+v marker %q, want v1 running again despite the cancelled request", st, f.lastMarker())
		}
	})
}

func TestBinaryNotInstalled(t *testing.T) {
	f := newFixture(t, testHealth, nil)
	ctx := context.Background()
	missing := filepath.Join(t.TempDir(), "nope", "sing-box")
	if err := store.NewSettings(f.db).Set(ctx, SettingBinaryPath, missing); err != nil {
		t.Fatal(err)
	}
	f.set(fakeOpts{})

	if st := f.mgr.Status(ctx); st.State != StateNotInstalled {
		t.Errorf("state = %v, want not_installed", st.State)
	}
	for name, err := range map[string]error{
		"Start":   f.mgr.Start(ctx),
		"Restart": f.mgr.Restart(ctx),
		"Apply":   f.mgr.Apply(ctx, f.db),
	} {
		if !errors.Is(err, ErrNotInstalled) {
			t.Errorf("%s = %v, want ErrNotInstalled", name, err)
		}
	}
	if got := f.listDir(); len(got) != 0 {
		t.Errorf("core dir = %v, want nothing written without a core", got)
	}

	// 装上之后状态变成 stopped，可以启动。
	if err := store.NewSettings(f.db).Set(ctx, SettingBinaryPath, f.bin); err != nil {
		t.Fatal(err)
	}
	if st := f.mgr.Status(ctx); st.State != StateStopped {
		t.Errorf("after install state = %v, want stopped", st.State)
	}
	if err := f.mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
}

func TestDefaultBinaryPathIsInsideCoreDir(t *testing.T) {
	f := newFixture(t, testHealth, nil)
	ctx := context.Background()
	if _, err := f.db.ExecContext(ctx, "DELETE FROM settings WHERE key = ?", SettingBinaryPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(f.bin, filepath.Join(f.dir, defaultBinaryName)); err != nil {
		t.Fatal(err)
	}
	if st := f.mgr.Status(ctx); st.State != StateStopped || st.Version != "9.9.9-fake" {
		t.Errorf("status = %+v, want the default <dir>/sing-box to be found", st)
	}
}

func TestStartStopRestartLifecycle(t *testing.T) {
	f := newFixture(t, testHealth, nil)
	ctx := context.Background()
	v1 := f.startWith(fakeOpts{Marker: "v1"})
	if got := f.file(liveName); string(got) != string(v1) {
		t.Errorf("Start wrote %q, want the config built from the database", got)
	}
	st := f.mgr.Status(ctx)
	if err := f.mgr.Start(ctx); err != nil || f.mgr.Status(ctx).PID != st.PID {
		t.Errorf("Start on a running core must be a no-op (err %v)", err)
	}

	if err := f.mgr.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if st := f.mgr.Status(ctx); st.State != StateStopped || st.PID != 0 {
		t.Errorf("after Stop: %+v", st)
	}

	if err := f.mgr.Restart(ctx); err != nil {
		t.Fatal(err)
	}
	st2 := f.mgr.Status(ctx)
	if st2.State != StateRunning || st2.PID == 0 {
		t.Errorf("after Restart: %+v", st2)
	}
	if err := f.mgr.Restart(ctx); err != nil || f.mgr.Status(ctx).PID == st2.PID {
		t.Errorf("Restart on a running core must replace the process (err %v)", err)
	}
}

func TestStartFallsBackToLastKnownGoodConfig(t *testing.T) {
	f := newFixture(t, testHealth, nil)
	ctx := context.Background()
	v1 := f.startWith(fakeOpts{Marker: "v1"})
	if err := f.mgr.Stop(ctx); err != nil {
		t.Fatal(err)
	}

	// 例如核心换了版本，数据库生成的配置不再被接受。
	f.set(fakeOpts{Marker: "v2", CheckFail: "field removed in this version"})
	err := f.mgr.Start(ctx)

	var ce *CheckError
	if !errors.As(err, &ce) {
		t.Fatalf("Start = %v, want the *CheckError reported", err)
	}
	st := f.mgr.Status(ctx)
	if st.State != StateRunning || f.lastMarker() != "v1" {
		t.Errorf("status %+v marker %q, want the last known good config running", st, f.lastMarker())
	}
	if !strings.Contains(st.LastError, "field removed in this version") {
		t.Errorf("LastError = %q, want the reason the database config was refused", st.LastError)
	}
	if got := f.file(liveName); string(got) != string(v1) {
		t.Errorf("live = %q, want it untouched", got)
	}

	// 数据库配置修好之后，成功的同步会清掉这条错误。
	f.set(fakeOpts{Marker: "v3"})
	if err := f.mgr.Apply(ctx, f.db); err != nil {
		t.Fatal(err)
	}
	if st := f.mgr.Status(ctx); st.LastError != "" {
		t.Errorf("LastError = %q after a successful Apply, want cleared", st.LastError)
	}
}

// Apply 在 store.WithTx 里运行：Builder 读得到未提交的改动，失败则数据库改动一并回滚。
func TestApplyInsideTransaction(t *testing.T) {
	const key = "test.marker"
	ctx := context.Background()

	newTxFixture := func(t *testing.T) *fixture {
		f := newFixture(t, testHealth, nil)
		if err := store.NewSettings(f.db).Set(ctx, key, "v1"); err != nil {
			t.Fatal(err)
		}
		// 配置内容取自"调用方事务里的设置值"，据此证明 Builder 读的是同一个事务。
		f.mgr.opts.Builder = builderFunc(func(ctx context.Context, q store.Querier, _ Features) ([]byte, error) {
			v, err := store.NewSettings(q).Get(ctx, key)
			if err != nil {
				return nil, err
			}
			switch v {
			case "bad-check":
				return fakeConfig(fakeOpts{CheckFail: "rejected " + v}), nil
			case "bad-start":
				return fakeConfig(fakeOpts{Marker: v, NoReady: true, ExitAfterMS: intp(0), ExitCode: 1}), nil
			}
			return fakeConfig(fakeOpts{Marker: v}), nil
		})
		if err := f.mgr.Start(ctx); err != nil {
			t.Fatal(err)
		}
		return f
	}
	change := func(f *fixture, v string) error {
		return f.db.WithTx(ctx, func(tx store.Querier) error {
			if err := store.NewSettings(tx).Set(ctx, key, v); err != nil {
				return err
			}
			return f.mgr.Apply(ctx, tx)
		})
	}
	committed := func(f *fixture) string {
		v, err := store.NewSettings(f.db).Get(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}

	t.Run("success commits and the core sees the uncommitted value", func(t *testing.T) {
		f := newTxFixture(t)
		if err := change(f, "v2"); err != nil {
			t.Fatal(err)
		}
		if got := committed(f); got != "v2" {
			t.Errorf("committed = %q, want v2", got)
		}
		if f.lastMarker() != "v2" {
			t.Errorf("core runs %q, want v2", f.lastMarker())
		}
	})

	tests := []struct {
		name    string
		value   string
		wantErr func(error) bool
	}{
		{"check failure", "bad-check", func(err error) bool { var e *CheckError; return errors.As(err, &e) }},
		{"activation failure", "bad-start", func(err error) bool { var e *ActivationError; return errors.As(err, &e) }},
	}
	for _, tt := range tests {
		t.Run(tt.name+" rolls the database back", func(t *testing.T) {
			f := newTxFixture(t)
			err := change(f, tt.value)
			if err == nil || !tt.wantErr(err) {
				t.Fatalf("change = %v, want a typed core error", err)
			}
			if got := committed(f); got != "v1" {
				t.Errorf("committed = %q after a failed Apply, want the row rolled back to v1", got)
			}
			if st := f.mgr.Status(ctx); st.State != StateRunning || f.lastMarker() != "v1" {
				t.Errorf("status %+v marker %q, want v1 still running", st, f.lastMarker())
			}
		})
	}
}

func TestParseVersion(t *testing.T) {
	tests := []struct{ name, out, want string }{
		{"release", "sing-box version 1.14.4\n\nEnvironment: go1.26.10 darwin/arm64\nTags: with_quic\n", "1.14.4"},
		{"pre-release", "sing-box version 1.13.0-rc.2\n", "1.13.0-rc.2"},
		{"no newline", "sing-box version 1.2.3", "1.2.3"},
		{"unknown format is kept as is", "something else 9\n", "something else 9"},
		{"empty", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := parseVersion(tt.out); got != tt.want {
				t.Errorf("parseVersion = %q, want %q", got, tt.want)
			}
		})
	}
}
