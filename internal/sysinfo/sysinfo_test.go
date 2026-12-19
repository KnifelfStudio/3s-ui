package sysinfo

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func nets(kv ...any) map[string]NetCounter {
	m := map[string]NetCounter{}
	for i := 0; i < len(kv); i += 3 {
		m[kv[i].(string)] = NetCounter{Rx: uint64(kv[i+1].(int)), Tx: uint64(kv[i+2].(int))}
	}
	return m
}

func TestCompute(t *testing.T) {
	const gib = 1 << 30
	tests := []struct {
		name      string
		prev, cur Reading
		dt        time.Duration
		want      Snapshot
	}{
		{
			name: "cpu 与网络速率按相邻读数相减",
			prev: Reading{CPUBusy: 100, CPUTotal: 400, Net: nets("eth0", 1000, 500)},
			cur:  Reading{CPUBusy: 101, CPUTotal: 404, Net: nets("eth0", 3000, 1500), MemUsed: gib, MemTotal: 4 * gib, DiskUsed: 10, DiskTotal: 40, Uptime: time.Hour},
			dt:   2 * time.Second,
			want: Snapshot{
				CPUPercent: 25, RxRate: 1000, TxRate: 500, RxTotal: 3000, TxTotal: 1500,
				Memory: Usage{gib, 4 * gib}, Disk: Usage{10, 40}, Uptime: time.Hour,
			},
		},
		{
			name: "速率按秒折算，不是按采样周期",
			prev: Reading{Net: nets("eth0", 0, 0)},
			cur:  Reading{Net: nets("eth0", 1500, 0)},
			dt:   3 * time.Second,
			want: Snapshot{RxRate: 500, RxTotal: 1500},
		},
		{
			name: "多块网卡的速率与累计各自相减再求和",
			prev: Reading{Net: nets("eth0", 1000, 0, "eth1", 5000, 100)},
			cur:  Reading{Net: nets("eth0", 3000, 0, "eth1", 5400, 300)},
			dt:   time.Second,
			want: Snapshot{RxRate: 2400, TxRate: 200, RxTotal: 8400, TxTotal: 300},
		},
		{
			name: "累计值变小按零处理，而不是回绕成巨大的数",
			prev: Reading{Net: nets("eth0", 5000, 5000), CPUBusy: 50, CPUTotal: 100},
			cur:  Reading{Net: nets("eth0", 100, 5000), CPUBusy: 10, CPUTotal: 20},
			dt:   time.Second,
			want: Snapshot{RxTotal: 100, TxTotal: 5000},
		},
		{
			// 先求和再相减的话，wg0 的 10 GB 一消失，总数就比上次小，整个周期的速率被当成 0。
			name: "一块网卡消失不影响其他网卡的速率",
			prev: Reading{Net: nets("eth0", 1000, 0, "wg0", 10_000_000_000, 0)},
			cur:  Reading{Net: nets("eth0", 3000, 0)},
			dt:   time.Second,
			want: Snapshot{RxRate: 2000, RxTotal: 3000},
		},
		{
			// 新出现的网卡没有基线：这一轮不算增量（它可能带着已有的累计值），下一轮起正常。
			name: "新出现的网卡这一轮按零处理，不拖偏其他网卡",
			prev: Reading{Net: nets("eth0", 1000, 0)},
			cur:  Reading{Net: nets("eth0", 2000, 0, "eth1", 7_000_000, 0)},
			dt:   time.Second,
			want: Snapshot{RxRate: 1000, RxTotal: 7_002_000},
		},
		{
			name: "一块网卡的计数器变小只影响它自己",
			prev: Reading{Net: nets("eth0", 1000, 0, "eth1", 9000, 0)},
			cur:  Reading{Net: nets("eth0", 1600, 0, "eth1", 50, 0)},
			dt:   time.Second,
			want: Snapshot{RxRate: 600, RxTotal: 1650},
		},
		{
			name: "cpu 时间没有前进（两次读数撞在同一个时钟刻度）不除零",
			prev: Reading{CPUBusy: 10, CPUTotal: 100},
			cur:  Reading{CPUBusy: 10, CPUTotal: 100},
			dt:   time.Second,
			want: Snapshot{},
		},
		{
			name: "cpu 满载封顶 100",
			prev: Reading{CPUBusy: 0, CPUTotal: 0},
			cur:  Reading{CPUBusy: 8, CPUTotal: 4}, // 读数抖动导致忙碌时间大于总时间
			dt:   time.Second,
			want: Snapshot{CPUPercent: 100},
		},
		{
			// 内存读不出来只影响内存：其余指标照常，不可用的那项是零值并被列出。
			name: "某一类指标读不出来只影响它自己",
			prev: Reading{CPUBusy: 100, CPUTotal: 400, Net: nets("eth0", 1000, 0)},
			cur: Reading{
				CPUBusy: 101, CPUTotal: 404, Net: nets("eth0", 3000, 0), Uptime: time.Hour, DiskUsed: 10, DiskTotal: 40,
				Failed: map[Metric]error{MetricMemory: errors.New("boom")},
			},
			dt:   2 * time.Second,
			want: Snapshot{CPUPercent: 25, RxRate: 1000, RxTotal: 3000, Uptime: time.Hour, Disk: Usage{10, 40}, Unavailable: []Metric{MetricMemory}},
		},
		{
			// 网络要两次读数相减：上一次没读出来，这一次的累计值也没有基线，速率与累计都不可用，下一轮才恢复。
			name: "增量类指标上一次读不出来，这一次也不可用",
			prev: Reading{CPUBusy: 100, CPUTotal: 400, Failed: map[Metric]error{MetricNetwork: errors.New("boom"), MetricCPU: errors.New("boom")}},
			cur:  Reading{CPUBusy: 101, CPUTotal: 404, Net: nets("eth0", 3000, 0), MemUsed: 5, MemTotal: 9},
			dt:   2 * time.Second,
			want: Snapshot{Memory: Usage{5, 9}, Unavailable: []Metric{MetricCPU, MetricNetwork}},
		},
		{
			// 上一次读不出来的内存、磁盘、运行时间不影响这一次：它们不依赖基线。
			name: "瞬时类指标上一次读不出来不影响这一次",
			prev: Reading{Failed: map[Metric]error{MetricMemory: errors.New("boom")}},
			cur:  Reading{MemUsed: 5, MemTotal: 9},
			dt:   time.Second,
			want: Snapshot{Memory: Usage{5, 9}},
		},
		{
			name: "时间间隔为零不除零",
			prev: Reading{Net: nets("eth0", 0, 0)},
			cur:  Reading{Net: nets("eth0", 1000, 0)},
			dt:   0,
			want: Snapshot{RxTotal: 1000},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := compute(tc.prev, tc.cur, tc.dt); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("compute = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestSelectNICs(t *testing.T) {
	phys := func(names ...string) func(string) bool {
		return func(n string) bool { return slices.Contains(names, n) }
	}
	tests := []struct {
		name     string
		nics     []string
		physical func(string) bool
		want     []string
	}{
		{
			name:     "有物理网卡时只算物理网卡：Podman、libvirt、隧道、VLAN 子接口都是同一份流量的副本",
			nics:     []string{"lo", "eth0", "podman0", "cni-podman0", "virbr0", "wg0", "eth0.100", "tailscale0", "br-1a2b3c", "veth9f"},
			physical: phys("eth0"),
			want:     []string{"eth0"},
		},
		{
			name:     "多块物理网卡都算",
			nics:     []string{"lo", "ens3", "ens4", "docker0"},
			physical: phys("ens3", "ens4"),
			want:     []string{"ens3", "ens4"},
		},
		{
			name:     "没有物理网卡（LXC、OpenVZ）时退回名字规则，不显示成 0",
			nics:     []string{"lo", "eth0", "docker0", "veth12"},
			physical: phys(),
			want:     []string{"eth0"},
		},
		{
			name:     "没有 sysfs（macOS 开发机）同样走名字规则",
			nics:     []string{"lo0", "en0", "en1", "utun0"},
			physical: phys(),
			want:     []string{"en0", "en1", "utun0"},
		},
		{name: "没有任何网卡", nics: nil, physical: phys(), want: nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := selectNICs(tc.nics, tc.physical); !slices.Equal(got, tc.want) {
				t.Errorf("selectNICs = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestVirtualName(t *testing.T) {
	for name, want := range map[string]bool{
		"eth0": false, "ens3": false, "enp0s31f6": false, "wlan0": false, "en0": false, "wg0": false,
		"lo": true, "lo0": true, "docker0": true, "veth3a1b2c": true, "br-9f8e7d6c5b4a": true,
		"podman0": true, "cni-podman0": true, "cni0": true, "virbr0": true, "flannel.1": true, "cali1234abcd": true,
	} {
		if got := virtualName(name); got != want {
			t.Errorf("virtualName(%q) = %v, want %v", name, got, want)
		}
	}
}

type fakeSource struct {
	readings []Reading
	err      error
	calls    int
}

func (f *fakeSource) Read(context.Context) (Reading, error) {
	if f.err != nil {
		return Reading{}, f.err
	}
	r := f.readings[min(f.calls, len(f.readings)-1)]
	f.calls++
	return r, nil
}

func TestSamplerTick(t *testing.T) {
	src := &fakeSource{readings: []Reading{
		{Net: nets("eth0", 1000, 0), CPUBusy: 0, CPUTotal: 0},
		{Net: nets("eth0", 3000, 0), CPUBusy: 1, CPUTotal: 4},
		{Net: nets("eth0", 11000, 0), CPUBusy: 3, CPUTotal: 8},
	}}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s, err := NewSampler(SamplerConfig{Source: src, Now: func() time.Time { return now }, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// 只有一次读数，算不出速率。
	if err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Snapshot(); !errors.Is(err, ErrNotReady) {
		t.Fatalf("after one reading: err = %v, want ErrNotReady", err)
	}

	now = now.Add(2 * time.Second)
	if err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	snap, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if snap.RxRate != 1000 || snap.CPUPercent != 25 {
		t.Errorf("after two readings: %+v, want rx 1000 B/s and cpu 25%%", snap)
	}

	// 读不出来时不再给出旧数字。
	boom := errors.New("boom")
	src.err = boom
	now = now.Add(2 * time.Second)
	if err := s.Tick(ctx); !errors.Is(err, boom) {
		t.Fatalf("Tick = %v, want boom", err)
	}
	// 既是 ErrUnavailable（API 据此映射 503），也保留原始原因（给日志用）。
	if _, err := s.Snapshot(); !errors.Is(err, ErrUnavailable) || !errors.Is(err, boom) {
		t.Errorf("while failing: err = %v, want ErrUnavailable wrapping boom", err)
	}
	src.err = nil
	now = now.Add(2 * time.Second)
	if err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	snap, err = s.Snapshot()
	if err != nil {
		t.Fatalf("after recovery: %v", err)
	}
	// 基线仍是失败之前的第二次读数，间隔是 4 秒：8000 字节 → 2000 B/s；忙碌多了 2、总量多了 4 → 50%。
	if snap.RxRate != 2000 || snap.CPUPercent != 50 {
		t.Errorf("after recovery: %+v, want rx 2000 B/s and cpu 50%%", snap)
	}
}

func TestSamplerPartialFailure(t *testing.T) {
	src := &fakeSource{readings: []Reading{
		{MemUsed: 1, MemTotal: 2},
		{MemUsed: 1, MemTotal: 2, Failed: map[Metric]error{MetricNetwork: errors.New("no /proc/net/dev")}},
	}}
	s, err := NewSampler(SamplerConfig{Source: src, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	// 错误只用来记日志（带上是哪一项）；快照照常给出，Snapshot 不报错。
	err = s.Tick(ctx)
	if err == nil || !strings.Contains(err.Error(), "network: no /proc/net/dev") {
		t.Fatalf("Tick = %v, want an error naming the failed metric", err)
	}
	snap, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot with a partial failure: %v", err)
	}
	if snap.Memory != (Usage{1, 2}) || !slices.Equal(snap.Unavailable, []Metric{MetricNetwork}) {
		t.Errorf("snapshot = %+v, want memory kept and network unavailable", snap)
	}
}

type funcSource func(ctx context.Context) (Reading, error)

func (f funcSource) Read(ctx context.Context) (Reading, error) { return f(ctx) }

// lockedBuffer 让采样 goroutine 写日志、测试 goroutine 读日志不竞争。
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// startSampler 在后台跑 Run，返回取消函数和"Run 已返回"的信号。
func startSampler(t *testing.T, src Source, every time.Duration, log io.Writer) (stop func(), done <-chan struct{}) {
	t.Helper()
	s, err := NewSampler(SamplerConfig{Source: src, Every: every, Log: slog.New(slog.NewTextHandler(log, nil))})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan struct{})
	go func() { defer close(ch); s.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-ch })
	return cancel, ch
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestSamplerRun(t *testing.T) {
	t.Run("启动时立即采样一次，不等第一个间隔", func(t *testing.T) {
		var n atomic.Int32
		startSampler(t, funcSource(func(context.Context) (Reading, error) { n.Add(1); return Reading{}, nil }), time.Hour, io.Discard)
		waitFor(t, "the first reading", func() bool { return n.Load() >= 1 })
	})

	t.Run("按间隔持续采样，取消后停止", func(t *testing.T) {
		var n atomic.Int32
		stop, done := startSampler(t, funcSource(func(context.Context) (Reading, error) { n.Add(1); return Reading{}, nil }), time.Millisecond, io.Discard)
		waitFor(t, "several readings", func() bool { return n.Load() >= 3 })
		stop()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("Run did not return after cancel")
		}
		after := n.Load()
		time.Sleep(20 * time.Millisecond)
		if got := n.Load(); got != after {
			t.Errorf("readings continued after Run returned: %d -> %d", after, got)
		}
	})

	t.Run("同一种失败只记一次日志", func(t *testing.T) {
		var n atomic.Int32
		var log lockedBuffer
		stop, done := startSampler(t, funcSource(func(context.Context) (Reading, error) {
			n.Add(1)
			return Reading{}, errors.New("no /proc")
		}), time.Millisecond, &log)
		waitFor(t, "repeated failures", func() bool { return n.Load() >= 5 })
		stop()
		<-done
		if got := strings.Count(log.String(), "read host metrics"); got != 1 {
			t.Errorf("failure logged %d times, want once:\n%s", got, log.String())
		}
	})

	t.Run("关闭时被取消的读取不当故障记日志", func(t *testing.T) {
		started := make(chan struct{})
		var log lockedBuffer
		stop, done := startSampler(t, funcSource(func(ctx context.Context) (Reading, error) {
			close(started)
			<-ctx.Done()
			return Reading{}, ctx.Err() // gopsutil 在 ctx 被取消时就是这样返回的
		}), time.Hour, &log)
		<-started
		stop()
		<-done
		if out := log.String(); out != "" {
			t.Errorf("shutdown must not log a failure, got:\n%s", out)
		}
	})
}

func TestNewSamplerRequiresSource(t *testing.T) {
	if _, err := NewSampler(SamplerConfig{}); err == nil {
		t.Error("NewSampler without Source should fail")
	}
}

// 真实主机上读一次：采集的各项必须有合理的值。在 CI 与开发机（Linux/macOS）上都应通过。
func TestHostSource(t *testing.T) {
	r, err := HostSource{DataDir: t.TempDir()}.Read(context.Background())
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if r.CPUTotal <= 0 || r.MemTotal == 0 || r.DiskTotal == 0 || r.Uptime <= 0 {
		t.Errorf("implausible reading: %+v", r)
	}
	if r.MemUsed > r.MemTotal || r.DiskUsed > r.DiskTotal {
		t.Errorf("used exceeds total: %+v", r)
	}
}

// 受限环境里常常只有个别接口读不到：这里用一个不存在的数据目录让"磁盘"读不出来，其余照常。
func TestHostSourcePartialFailure(t *testing.T) {
	r, err := HostSource{DataDir: "/nonexistent/cantabox-sysinfo-test"}.Read(context.Background())
	if err != nil {
		t.Fatalf("Read must not fail as a whole when only one metric is unreadable: %v", err)
	}
	if r.Failed[MetricDisk] == nil || len(r.Failed) != 1 {
		t.Fatalf("Failed = %v, want only the disk", r.Failed)
	}
	if r.CPUTotal <= 0 || r.MemTotal == 0 || r.Uptime <= 0 {
		t.Errorf("the other metrics must still be read: %+v", r)
	}
}
