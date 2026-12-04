package health

import (
	"context"
	"errors"
	"net"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"
)

func TestDecide(t *testing.T) {
	boom := errors.New("boom")
	tests := []struct {
		name string
		o    observation
		want State
	}{
		{"核心持有端口", observation{OwnerKnown: true, Owned: true}, StateOK},
		{"持有端口时不看探测结果", observation{OwnerKnown: true, Owned: true, Taken: false}, StateOK},
		{"没人监听", observation{OwnerKnown: true}, StateNotListening},
		{"读不出 socket 表但没人监听也是没监听", observation{}, StateNotListening},
		{"别的程序占着", observation{OwnerKnown: true, Taken: true}, StateOccupied},
		{"有人监听但读不出是谁", observation{Taken: true}, StateUnknown},
		{"探测出错", observation{OwnerKnown: true, TakenErr: boom}, StateUnknown},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tc.o.Target = Target{Port: 8443, Network: "tcp"}
			got, detail := decide(tc.o)
			if got != tc.want {
				t.Errorf("state = %q, want %q", got, tc.want)
			}
			if (got == StateOK) != (detail == "") {
				t.Errorf("detail = %q for state %q", detail, got)
			}
		})
	}
}

func TestReasonFor(t *testing.T) {
	g := 15 * time.Second
	tests := []struct {
		name string
		c    CoreInfo
		want string
	}{
		{"没装核心", CoreInfo{State: CoreNotInstalled}, ReasonNotInstalled},
		{"已停止", CoreInfo{State: CoreStopped}, ReasonNotRunning},
		{"启动或等待重启中", CoreInfo{State: CoreStarting, PID: 5}, ReasonStarting},
		{"刚启动，在宽限期内", CoreInfo{State: CoreRunning, PID: 5, Uptime: 3 * time.Second}, ReasonStarting},
		{"运行满宽限期", CoreInfo{State: CoreRunning, PID: 5, Uptime: g}, ""},
		{"运行但没有 pid", CoreInfo{State: CoreRunning, Uptime: time.Hour}, ReasonNotRunning},
	}
	for _, tc := range tests {
		if got := reasonFor(tc.c, g); got != tc.want {
			t.Errorf("%s: reason = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestTracker(t *testing.T) {
	type step struct {
		s               State
		alert, recovery bool
	}
	tests := []struct {
		name  string
		steps []step
	}{
		{"连续三次失败才告警，之后不再报", []step{{s: StateNotListening}, {s: StateNotListening}, {s: StateNotListening, alert: true}, {s: StateNotListening}, {s: StateOccupied}}},
		{"中间好一次就重新数", []step{{s: StateNotListening}, {s: StateNotListening}, {s: StateOK}, {s: StateNotListening}, {s: StateNotListening}, {s: StateNotListening, alert: true}}},
		{"告警过的好了才发恢复，且只发一次", []step{{s: StateNotListening}, {s: StateNotListening}, {s: StateNotListening, alert: true}, {s: StateOK, recovery: true}, {s: StateOK}}},
		{"没告警过的好了没有恢复", []step{{s: StateNotListening}, {s: StateOK}}},
		{"恢复之后再出事可以再告警", []step{{s: StateOccupied}, {s: StateOccupied}, {s: StateOccupied, alert: true}, {s: StateOK, recovery: true}, {s: StateOccupied}, {s: StateOccupied}, {s: StateOccupied, alert: true}}},
		{"unknown 不算失败也不算恢复", []step{{s: StateNotListening}, {s: StateUnknown}, {s: StateNotListening}, {s: StateNotListening, alert: true}, {s: StateUnknown}, {s: StateOK, recovery: true}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tr := newTracker(3)
			for i, st := range tc.steps {
				alert, rec := tr.step(1, st.s)
				if alert != st.alert || rec != st.recovery {
					t.Fatalf("step %d (%s): alert=%v recovered=%v, want %v %v", i, st.s, alert, rec, st.alert, st.recovery)
				}
			}
		})
	}
}

func TestTrackerPauseAndRetain(t *testing.T) {
	tr := newTracker(3)
	tr.step(1, StateNotListening)
	tr.step(1, StateNotListening)
	tr.pause() // 核心重启：之前的两次不能与之后的连起来
	if alert, _ := tr.step(1, StateNotListening); alert || tr.failures(1) != 1 {
		t.Errorf("failures after a pause = %d (alert %v), want 1", tr.failures(1), alert)
	}
	// 告警过之后暂停不撤销告警：核心回来端口好了才恢复。
	tr.step(1, StateNotListening)
	if alert, _ := tr.step(1, StateNotListening); !alert {
		t.Fatal("want an alert after three failures")
	}
	tr.pause()
	if _, rec := tr.step(1, StateOK); !rec {
		t.Error("want a recovery after the pause")
	}
	tr.step(2, StateNotListening)
	tr.retain([]int64{1})
	if tr.failures(2) != 0 {
		t.Error("inbound 2 should be forgotten once it is no longer checked")
	}
}

// --- Service ---

type fakeNet struct {
	mu       sync.Mutex
	owned    []Socket
	ownedErr error
	taken    map[string]bool // "tcp:8443"
	probed   []string
}

func (f *fakeNet) Owned(context.Context, int) ([]Socket, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.owned, f.ownedErr
}

func (f *fakeNet) Taken(_ context.Context, network, _ string, port int) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := network + ":" + strconv.Itoa(port)
	f.probed = append(f.probed, k)
	return f.taken[k], nil
}

func (f *fakeNet) set(owned ...Socket) {
	f.mu.Lock()
	f.owned = owned
	f.mu.Unlock()
}

type fixture struct {
	svc     *Service
	net     *fakeNet
	core    CoreInfo
	targets []Target
	changes []Change
	now     time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{
		net:     &fakeNet{taken: map[string]bool{}},
		core:    CoreInfo{State: CoreRunning, PID: 42, Uptime: time.Hour},
		targets: []Target{{ID: 1, Name: "vless", Protocol: "vless", Port: 8443, Network: "tcp"}, {ID: 2, Name: "hy2", Protocol: "hysteria2", Port: 8444, Network: "udp"}},
		now:     time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC),
	}
	svc, err := New(Config{
		Targets:  func(context.Context) ([]Target, error) { return f.targets, nil },
		Core:     func(context.Context) CoreInfo { return f.core },
		Net:      f.net,
		OnChange: func(c Change) { f.changes = append(f.changes, c) },
		Now:      func() time.Time { return f.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	f.svc = svc
	return f
}

func (f *fixture) tick() { f.svc.check(context.Background(), true) }

func states(r Report) map[int64]State {
	m := map[int64]State{}
	for _, x := range r.Results {
		m[x.ID] = x.State
	}
	return m
}

func TestServiceReportBeforeFirstCheck(t *testing.T) {
	f := newFixture(t)
	if r := f.svc.Report(); r.Available || r.Reason != ReasonPending || r.Results == nil {
		t.Errorf("report = %+v", r)
	}
}

func TestServiceAlertsAfterConsecutiveFailuresAndRecovers(t *testing.T) {
	f := newFixture(t)
	f.net.set(Socket{"tcp", 8443}, Socket{"udp", 8444})
	f.tick()
	if got := states(f.svc.Report()); got[1] != StateOK || got[2] != StateOK || len(f.net.probed) != 0 {
		t.Fatalf("healthy: %v, probed %v (owned sockets need no probing)", got, f.net.probed)
	}

	f.net.set(Socket{"udp", 8444}) // 8443 没人监听
	f.tick()
	f.tick()
	if len(f.changes) != 0 {
		t.Fatalf("alerted after two failures: %+v", f.changes)
	}
	f.tick()
	if len(f.changes) != 1 || f.changes[0].ID != 1 || f.changes[0].Recovered || f.changes[0].State != StateNotListening || f.changes[0].Failures != 3 {
		t.Fatalf("changes = %+v, want one alert for inbound 1", f.changes)
	}
	f.tick()
	if len(f.changes) != 1 {
		t.Errorf("the same outage alerted again: %+v", f.changes)
	}

	f.net.set(Socket{"tcp", 8443}, Socket{"udp", 8444})
	f.tick()
	if len(f.changes) != 2 || !f.changes[1].Recovered || f.changes[1].ID != 1 {
		t.Errorf("changes = %+v, want a recovery", f.changes)
	}
}

func TestServiceOccupiedByOther(t *testing.T) {
	f := newFixture(t)
	f.net.set(Socket{"udp", 8444})
	f.net.taken["tcp:8443"] = true
	f.tick()
	if got := states(f.svc.Report()); got[1] != StateOccupied {
		t.Errorf("states = %v", got)
	}
}

func TestServiceUnreadableSocketTable(t *testing.T) {
	f := newFixture(t)
	f.net.ownedErr = errors.New("permission denied")
	f.net.taken["tcp:8443"] = true
	f.tick()
	got := states(f.svc.Report())
	if got[1] != StateUnknown || got[2] != StateNotListening {
		t.Errorf("states = %v, want 8443 unknown (listening but owner unknown) and 8444 not_listening", got)
	}
	for i := 0; i < 5; i++ {
		f.tick()
	}
	// unknown 不会攒成告警；没人监听的那个照常告警。
	if len(f.changes) != 1 || f.changes[0].ID != 2 {
		t.Errorf("changes = %+v", f.changes)
	}
}

func TestServiceCoreGapResetsCountButKeepsAlert(t *testing.T) {
	f := newFixture(t)
	f.net.set()
	f.tick()
	f.tick()
	f.core = CoreInfo{State: CoreRunning, PID: 43, Uptime: 2 * time.Second} // 核心刚重启
	f.tick()
	if r := f.svc.Report(); r.Available || r.Reason != ReasonStarting || len(r.Results) != 0 {
		t.Errorf("report during the grace period = %+v", r)
	}
	f.core.Uptime = time.Minute
	f.tick()
	f.tick()
	if len(f.changes) != 0 {
		t.Fatalf("failures before and after the restart were added together: %+v", f.changes)
	}
	f.tick()
	if len(f.changes) != 2 {
		t.Fatalf("changes = %+v, want an alert for each inbound", f.changes)
	}

	// 核心停了：不检查、不恢复；回来后端口好了才恢复。
	f.core = CoreInfo{State: CoreStopped}
	f.tick()
	if r := f.svc.Report(); r.Reason != ReasonNotRunning {
		t.Errorf("reason = %q", r.Reason)
	}
	if len(f.changes) != 2 {
		t.Errorf("changes while the core is stopped: %+v", f.changes)
	}
	f.core = CoreInfo{State: CoreRunning, PID: 44, Uptime: time.Minute}
	f.net.set(Socket{"tcp", 8443}, Socket{"udp", 8444})
	f.tick()
	if len(f.changes) != 4 || !f.changes[2].Recovered || !f.changes[3].Recovered {
		t.Errorf("changes = %+v, want two recoveries", f.changes)
	}
}

func TestServiceDroppedInboundIsForgotten(t *testing.T) {
	f := newFixture(t)
	f.net.set()
	f.tick()
	f.tick()
	f.targets = f.targets[1:] // 入站 1 被停用
	f.tick()
	f.targets = append([]Target{{ID: 1, Name: "vless", Port: 8443, Network: "tcp"}}, f.targets...)
	f.tick() // 重新启用：从头数，不是第 3 次
	for _, c := range f.changes {
		if c.ID == 1 {
			t.Errorf("inbound 1 alerted although its failures were interrupted: %+v", c)
		}
	}
}

func TestServiceRefreshDoesNotCountAndIsRateLimited(t *testing.T) {
	f := newFixture(t)
	f.net.set()
	clock := f.now
	f.svc.cfg.Now = func() time.Time { return clock }
	for i := 0; i < 5; i++ {
		clock = clock.Add(time.Minute)
		if _, err := f.svc.Refresh(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.changes) != 0 {
		t.Errorf("manual refreshes raised alerts: %+v", f.changes)
	}
	if r := f.svc.Report(); !r.Available || states(r)[1] != StateNotListening {
		t.Errorf("manual refresh should update the report: %+v", r)
	}
	var soon *TooSoonError
	clock = clock.Add(time.Second)
	if _, err := f.svc.Refresh(context.Background()); !errors.As(err, &soon) || soon.RetryAfter <= 0 {
		t.Errorf("err = %v, want TooSoonError", err)
	}
}

func TestServiceTargetsErrorKeepsPreviousReport(t *testing.T) {
	f := newFixture(t)
	f.net.set(Socket{"tcp", 8443}, Socket{"udp", 8444})
	f.tick()
	f.svc.cfg.Targets = func(context.Context) ([]Target, error) { return nil, errors.New("db closed") }
	f.tick()
	if r := f.svc.Report(); !r.Available || len(r.Results) != 2 {
		t.Errorf("report = %+v", r)
	}
}

func TestNewRequiresDependencies(t *testing.T) {
	if _, err := New(Config{}); err == nil {
		t.Error("want an error")
	}
}

// --- HostNet：真实的回环监听 ---

func TestHostNetTCP(t *testing.T) {
	ln, err := net.Listen("tcp", "[::]:0")
	if err != nil {
		t.Skipf("no IPv6 listener: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	var h HostNet
	ctx := context.Background()

	if taken, err := h.Taken(ctx, "tcp", "", port); err != nil || !taken {
		t.Errorf("Taken on a listening port = %v, %v", taken, err)
	}
	socks, err := h.Owned(ctx, os.Getpid())
	if err != nil {
		t.Skipf("cannot read own sockets here: %v", err)
	}
	if !hasSocket(socks, "tcp", port) {
		t.Errorf("Owned = %v, want tcp %d", socks, port)
	}

	ln.Close()
	if taken, err := h.Taken(ctx, "tcp", "", port); err != nil || taken {
		t.Errorf("Taken after close = %v, %v", taken, err)
	}
	if socks, _ := h.Owned(ctx, os.Getpid()); hasSocket(socks, "tcp", port) {
		t.Errorf("Owned still lists the closed port: %v", socks)
	}
}

func TestHostNetUDP(t *testing.T) {
	pc, err := net.ListenPacket("udp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	port := pc.LocalAddr().(*net.UDPAddr).Port
	var h HostNet
	ctx := context.Background()

	if taken, err := h.Taken(ctx, "udp", "", port); err != nil || !taken {
		t.Errorf("Taken on a bound port = %v, %v", taken, err)
	}
	if socks, err := h.Owned(ctx, os.Getpid()); err == nil && !hasSocket(socks, "udp", port) {
		t.Errorf("Owned = %v, want udp %d", socks, port)
	}
	pc.Close()
	if taken, err := h.Taken(ctx, "udp", "", port); err != nil || taken {
		t.Errorf("Taken after close = %v, %v", taken, err)
	}
}

func hasSocket(list []Socket, network string, port int) bool {
	for _, s := range list {
		if s.Network == network && s.Port == port {
			return true
		}
	}
	return false
}

// 入站绑定了具体地址时，回环连不上它：探测要拨那个地址，不能把"回环上没人"当成"没有监听"。
func TestHostNetSpecificAddress(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.2:0")
	if err != nil {
		t.Skipf("no 127.0.0.2 here: %v", err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	var h HostNet
	ctx := context.Background()

	if taken, err := h.Taken(ctx, "tcp", "127.0.0.2", port); err != nil || !taken {
		t.Errorf("Taken on the bound address = %v, %v", taken, err)
	}
	if taken, err := h.Taken(ctx, "tcp", "", port); err != nil || taken {
		t.Errorf("Taken via loopback = %v, %v; the listener is not on 127.0.0.1", taken, err)
	}
	for _, unspecified := range []string{"0.0.0.0", "::"} {
		if specificHost(unspecified) != "" {
			t.Errorf("specificHost(%q) is not empty", unspecified)
		}
	}
	if got := specificHost("192.0.2.1"); got != "192.0.2.1" {
		t.Errorf("specificHost(192.0.2.1) = %q", got)
	}
}
