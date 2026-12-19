package core

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime/pprof"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/logbuf"
)

// fakeClock 让重启退避不真的等待：Sleep 只记录请求的时长并推进假时间，
// 这样"窗口内的重启次数"的判断也跟着假时间走。
type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	delays []time.Duration
}

func newFakeClock() *fakeClock { return &fakeClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.delays = append(c.delays, d)
	c.now = c.now.Add(d)
	return nil
}

func (c *fakeClock) recorded() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]time.Duration(nil), c.delays...)
}

// startFake 用假核心和给定的 fake 配置拉起 Supervisor，测试结束时确保停掉。
func startFake(t *testing.T, sup *Supervisor, bin string, o fakeOpts) Spec {
	t.Helper()
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfg, fakeConfig(o), 0o600); err != nil {
		t.Fatal(err)
	}
	spec := Spec{Binary: bin, Args: []string{"run", "-c", cfg}, Dir: dir}
	if err := sup.Start(spec); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = sup.Stop(context.Background()) })
	return spec
}

// assertNoSupervisorGoroutines 断言没有遗留监督 / 读输出 / 回收进程的 goroutine。
func assertNoSupervisorGoroutines(t *testing.T) {
	t.Helper()
	waitFor(t, "supervisor goroutines to exit", func() bool {
		var buf bytes.Buffer
		_ = pprof.Lookup("goroutine").WriteTo(&buf, 2)
		for _, g := range strings.Split(buf.String(), "\n\n") {
			if strings.Contains(g, "core.(*Supervisor).supervise") ||
				strings.Contains(g, "core.(*Supervisor).pump") ||
				strings.Contains(g, "core.(*Supervisor).watch") {
				return false
			}
		}
		return true
	})
}

func TestRestartPolicyNext(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	policy := RestartPolicy{Max: 3, Window: 10 * time.Minute, BaseDelay: time.Second, MaxDelay: 5 * time.Second}

	tests := []struct {
		name       string
		policy     RestartPolicy
		history    []time.Time
		wantDelay  time.Duration
		wantOK     bool
		wantRecent int
	}{
		{"first crash", policy, nil, time.Second, true, 0},
		{"second crash doubles", policy, []time.Time{ago(time.Minute)}, 2 * time.Second, true, 1},
		{"third crash doubles again", policy, []time.Time{ago(2 * time.Minute), ago(time.Minute)}, 4 * time.Second, true, 2},
		{"limit reached", policy, []time.Time{ago(3 * time.Minute), ago(2 * time.Minute), ago(time.Minute)}, 0, false, 3},
		{
			"delay is capped",
			RestartPolicy{Max: 10, Window: time.Hour, BaseDelay: time.Second, MaxDelay: 3 * time.Second},
			[]time.Time{ago(3 * time.Minute), ago(2 * time.Minute), ago(time.Minute)},
			3 * time.Second, true, 3,
		},
		{
			"old restarts fall out of the window",
			policy,
			[]time.Time{ago(30 * time.Minute), ago(20 * time.Minute), ago(time.Minute)},
			2 * time.Second, true, 1,
		},
		{
			"exactly one window ago is already out",
			policy,
			[]time.Time{ago(10 * time.Minute), ago(10 * time.Minute), ago(10 * time.Minute)},
			time.Second, true, 0,
		},
		{
			"huge history does not overflow the delay",
			RestartPolicy{Max: 1000, Window: time.Hour, BaseDelay: time.Second, MaxDelay: 30 * time.Second},
			make70(now),
			30 * time.Second, true, 70,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recent, delay, ok := tt.policy.next(tt.history, now)
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tt.wantOK)
			}
			if len(recent) != tt.wantRecent {
				t.Errorf("recent = %d entries, want %d", len(recent), tt.wantRecent)
			}
			if ok && delay != tt.wantDelay {
				t.Errorf("delay = %v, want %v", delay, tt.wantDelay)
			}
		})
	}
}

func make70(now time.Time) []time.Time {
	h := make([]time.Time, 70)
	for i := range h {
		h[i] = now.Add(-time.Minute)
	}
	return h
}

func TestParseLogLine(t *testing.T) {
	tests := []struct {
		line      string
		prev      logbuf.Level
		wantLevel logbuf.Level
		wantText  string
	}{
		{"+0800 2026-11-22 00:00:55 INFO sing-box started (0.00s)", logbuf.LevelError, logbuf.LevelInfo, "sing-box started (0.00s)"},
		{"-0500 2026-11-22 00:00:56 DEBUG [1370520307 8ms] inbound/mixed[0]: connection closed", logbuf.LevelInfo, logbuf.LevelDebug, "[1370520307 8ms] inbound/mixed[0]: connection closed"},
		{"+0000 2026-11-22 00:00:56 TRACE x", logbuf.LevelInfo, logbuf.LevelTrace, "x"},
		{"+0800 2026-11-22 00:00:56 WARN y", logbuf.LevelInfo, logbuf.LevelWarn, "y"},
		{"+0800 2026-11-22 00:00:56 ERROR z", logbuf.LevelInfo, logbuf.LevelError, "z"},
		{"FATAL[0000] start service: bind: address already in use", logbuf.LevelInfo, logbuf.LevelError, "start service: bind: address already in use"},
		{"PANIC[0001] boom", logbuf.LevelInfo, logbuf.LevelError, "boom"},
		// 认不出前缀：原样保留，沿用上一行的级别（panic 的堆栈、续行）。
		{"goroutine 1 [running]:", logbuf.LevelError, logbuf.LevelError, "goroutine 1 [running]:"},
		{"INFORMATION is not a level", logbuf.LevelDebug, logbuf.LevelDebug, "INFORMATION is not a level"},
		{"fake core: config marker=one", logbuf.LevelInfo, logbuf.LevelInfo, "fake core: config marker=one"},
		{"", logbuf.LevelWarn, logbuf.LevelWarn, ""},
	}
	for _, tt := range tests {
		level, text := parseLogLine(tt.line, tt.prev)
		if level != tt.wantLevel || text != tt.wantText {
			t.Errorf("parseLogLine(%q) = %v, %q; want %v, %q", tt.line, level, text, tt.wantLevel, tt.wantText)
		}
	}
}

func TestSupervisorStartStop(t *testing.T) {
	sup := NewSupervisor(SupervisorConfig{})
	startFake(t, sup, fakeBinary(t), fakeOpts{Marker: "one"})

	if err := sup.WaitReady(context.Background(), 0); err != nil {
		t.Fatalf("WaitReady: %v", err)
	}
	st := sup.Status()
	if st.State != StateRunning || st.PID == 0 {
		t.Fatalf("status = %+v, want running with a pid", st)
	}
	if !strings.Contains(strings.Join(sup.Logs(), "\n"), "marker=one") {
		t.Errorf("logs = %v, want the core's output captured", sup.Logs())
	}
	if err := sup.Start(Spec{}); !errors.Is(err, ErrAlreadyRunning) {
		t.Errorf("second Start = %v, want ErrAlreadyRunning", err)
	}

	pid := st.PID
	if err := sup.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if st := sup.Status(); st.State != StateStopped || st.PID != 0 {
		t.Errorf("after Stop status = %+v, want stopped without pid", st)
	}
	if processAlive(pid) {
		t.Error("process still alive after Stop")
	}
	if err := sup.Stop(context.Background()); err != nil {
		t.Errorf("second Stop = %v, want no-op", err)
	}
	assertNoSupervisorGoroutines(t)
}

func TestSupervisorStartErrors(t *testing.T) {
	sup := NewSupervisor(SupervisorConfig{})
	err := sup.Start(Spec{Binary: filepath.Join(t.TempDir(), "missing"), Dir: t.TempDir()})
	if err == nil {
		t.Fatal("Start with a missing binary succeeded")
	}
	if st := sup.Status(); st.State != StateFailed || st.LastExit == "" {
		t.Errorf("status = %+v, want failed with the reason", st)
	}
	if err := sup.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if st := sup.Status(); st.State != StateStopped {
		t.Errorf("Stop should clear failed, got %v", st.State)
	}
}

func TestSupervisorCrashRestartsAutomatically(t *testing.T) {
	clock := newFakeClock()
	sup := NewSupervisor(SupervisorConfig{Now: clock.Now, Sleep: clock.Sleep})
	startFake(t, sup, fakeBinary(t), fakeOpts{})
	if err := sup.WaitReady(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	first := sup.Status().PID

	if err := syscall.Kill(first, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "restarted process to be running", func() bool {
		st := sup.Status()
		return st.State == StateRunning && st.PID != first
	})

	st := sup.Status()
	if st.Restarts != 1 {
		t.Errorf("restarts = %d, want 1", st.Restarts)
	}
	// 被信号杀死时，最后一行日志是无关的启动信息，不应混进退出原因。
	if st.LastExit != "signal: killed" {
		t.Errorf("last exit = %q, want just the kill signal", st.LastExit)
	}
	if got := clock.recorded(); len(got) != 1 || got[0] != time.Second {
		t.Errorf("backoff delays = %v, want [1s]", got)
	}
}

func TestSupervisorRestartLimitTripsToFailedThenExplicitStartRecovers(t *testing.T) {
	clock := newFakeClock()
	var (
		exitsMu sync.Mutex
		exits   []bool // 每次 OnExit 的 gaveUp
	)
	sup := NewSupervisor(SupervisorConfig{
		Now: clock.Now, Sleep: clock.Sleep,
		Restart: RestartPolicy{Max: 3, Window: 10 * time.Minute, BaseDelay: time.Second, MaxDelay: time.Minute},
		OnExit: func(reason string, gaveUp bool) {
			exitsMu.Lock()
			defer exitsMu.Unlock()
			if !strings.Contains(reason, "exit status 3") {
				t.Errorf("OnExit reason = %q", reason)
			}
			exits = append(exits, gaveUp)
		},
	})
	bin := fakeBinary(t)
	startFake(t, sup, bin, fakeOpts{ExitAfterMS: intp(0), ExitCode: 3}) // 每次启动都立刻崩溃

	waitFor(t, "crash loop to give up", func() bool { return sup.Status().State == StateFailed })

	st := sup.Status()
	if st.Restarts != 3 {
		t.Errorf("restarts = %d, want exactly the limit (3)", st.Restarts)
	}
	if st.PID != 0 {
		t.Errorf("failed status still reports pid %d", st.PID)
	}
	if !strings.Contains(st.LastExit, "giving up") || !strings.Contains(st.LastExit, "exit status 3") {
		t.Errorf("last exit = %q, want give-up note and the exit status", st.LastExit)
	}
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}
	if got := clock.recorded(); len(got) != len(want) || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Errorf("backoff delays = %v, want %v (exponential)", got, want)
	}
	assertNoSupervisorGoroutines(t) // failed 之后不能留着监督 goroutine
	// 告警的钩子：三次重启各一次，最后放弃一次。
	exitsMu.Lock()
	if want := []bool{false, false, false, true}; !slices.Equal(exits, want) {
		t.Errorf("OnExit calls = %v, want %v", exits, want)
	}
	exitsMu.Unlock()

	// 显式启动一份正常的配置：恢复运行，重启计数与上次的错误一并清零。
	startFake(t, sup, bin, fakeOpts{})
	if err := sup.WaitReady(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	if st := sup.Status(); st.State != StateRunning || st.Restarts != 0 || st.LastExit != "" {
		t.Errorf("after explicit start status = %+v, want a clean running state", st)
	}
	// 显式停止不是崩溃，不告警。
	if err := sup.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	exitsMu.Lock()
	if len(exits) != 4 {
		t.Errorf("Stop triggered OnExit: %v", exits)
	}
	exitsMu.Unlock()
}

func TestSupervisorStopKillsProcessGroup(t *testing.T) {
	tests := []struct {
		name string
		opts fakeOpts
	}{
		{"graceful exit still reaps the group", fakeOpts{}},
		{"ignores SIGTERM, forced kill takes the group", fakeOpts{IgnoreTerm: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sup := NewSupervisor(SupervisorConfig{StopGrace: 100 * time.Millisecond})
			pidFile := filepath.Join(t.TempDir(), "child.pid")
			tt.opts.ChildPIDFile = pidFile
			startFake(t, sup, fakeBinary(t), tt.opts)
			if err := sup.WaitReady(context.Background(), 0); err != nil {
				t.Fatal(err)
			}
			child := readPID(t, pidFile)
			if !processAlive(child) {
				t.Fatal("test setup: child is not running")
			}

			if err := sup.Stop(context.Background()); err != nil {
				t.Fatal(err)
			}
			// 子进程是孙辈：只有按进程组清理才会消失。它被杀后由 init 回收，可能晚一拍。
			waitFor(t, "grandchild to disappear", func() bool { return !processAlive(child) })
			assertNoSupervisorGoroutines(t)
		})
	}
}

func TestSupervisorWaitReady(t *testing.T) {
	tests := []struct {
		name        string
		opts        fakeOpts
		settle      time.Duration
		timeout     time.Duration // 0：不设
		cancelFirst bool
		wantErr     string // 空表示应成功
		wantIs      error
	}{
		{name: "ready and alive", opts: fakeOpts{}},
		{
			name:    "dies before ready",
			opts:    fakeOpts{NoReady: true, ExitAfterMS: intp(0), ExitCode: 1},
			wantErr: "exit status 1",
		},
		{
			name:    "dies shortly after ready, inside the settle window",
			opts:    fakeOpts{ExitAfterMS: intp(50), ExitCode: 1},
			settle:  2 * time.Second,
			wantErr: "fake core crashing on demand",
		},
		{
			name:    "never ready within the window",
			opts:    fakeOpts{NoReady: true},
			timeout: 100 * time.Millisecond,
			wantErr: "no ready signal",
			wantIs:  context.DeadlineExceeded,
		},
		{
			name:        "context cancelled",
			opts:        fakeOpts{NoReady: true},
			cancelFirst: true,
			wantErr:     "no ready signal",
			wantIs:      context.Canceled,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sup := NewSupervisor(SupervisorConfig{StopGrace: 100 * time.Millisecond})
			startFake(t, sup, fakeBinary(t), tt.opts)

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tt.timeout > 0 {
				ctx, cancel = context.WithTimeout(ctx, tt.timeout)
				defer cancel()
			}
			if tt.cancelFirst {
				cancel()
			}
			err := sup.WaitReady(ctx, tt.settle)

			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("WaitReady = %v, want nil", err)
				}
				return
			}
			var se *StartupError
			if !errors.As(err, &se) || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("WaitReady = %v, want *StartupError containing %q", err, tt.wantErr)
			}
			if tt.wantIs != nil && !errors.Is(err, tt.wantIs) {
				t.Errorf("errors.Is(%v, %v) = false", err, tt.wantIs)
			}
		})
	}
}

func TestReadyLine(t *testing.T) {
	tests := []struct {
		line string
		want bool
	}{
		{"INFO[0000] sing-box started (0.00s)", true},
		{"+0800 2026-11-19 20:55:08 INFO sing-box started (0.12s)", true},
		{"INFO[0000] sing-box started (12s)  ", true},
		{"INFO[0000] inbound/mixed[sing-box started]: tcp server started at 127.0.0.1:1", false},
		{"INFO[0000] sing-box started listening", false},
		{"INFO[0000] sing-box starting", false},
		{"", false},
	}
	for _, tt := range tests {
		if got := readyLine.MatchString(tt.line); got != tt.want {
			t.Errorf("readyLine.MatchString(%q) = %v, want %v", tt.line, got, tt.want)
		}
	}
}

func TestSupervisorOutputIsBoundedAndPipeKeepsDraining(t *testing.T) {
	sup := NewSupervisor(SupervisorConfig{})
	// 输出量远超缓冲区，且每行都超长：若管道没被读空，核心会卡在写日志上，永远到不了就绪。
	startFake(t, sup, fakeBinary(t), fakeOpts{NoiseLines: 3000, NoiseBytes: 3 * logbuf.MaxLineBytes})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := sup.WaitReady(ctx, 0); err != nil {
		t.Fatalf("WaitReady: %v", err)
	}
	logs := sup.Logs()
	if len(logs) != defaultLogLines {
		t.Errorf("kept %d lines, want exactly the cap %d", len(logs), defaultLogLines)
	}
	for _, l := range logs {
		if len(l) > logbuf.MaxLineBytes {
			t.Fatalf("a line has %d bytes, want at most %d", len(l), logbuf.MaxLineBytes)
		}
	}
	if !strings.Contains(logs[len(logs)-1], readyMarker) {
		t.Errorf("newest line = %q, want the ready line", logs[len(logs)-1])
	}
}
