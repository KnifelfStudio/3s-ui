package app

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/health"
	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/store"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

// 要检查的入站：只有启用的；Naive、Snell 还要有生效的用户（否则核心不会监听它，不是故障）；QUIC 协议查 UDP。
func TestHealthTargets(t *testing.T) {
	ctx := context.Background()
	s := newInboundStack(t, "")
	ins := store.NewInbounds(s.db)
	mk := func(name string, p inbound.Protocol, port int, enabled bool) inbound.Inbound {
		in, err := ins.Create(ctx, inbound.Inbound{Name: name, Protocol: p, Port: port, Enabled: enabled, CreatedAt: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		return in
	}
	mk("vless", inbound.VLESS, 20001, true)
	mk("off", inbound.Trojan, 20002, false)
	mk("hy2", inbound.Hysteria2, 20003, true)
	mk("snell-bare", inbound.Snell, 20007, true) // 没有用户，核心不会监听它
	naiveBare := mk("naive-bare", inbound.Naive, 20004, true)
	naiveUsed := mk("naive-used", inbound.Naive, 20005, true)
	naiveSusp := mk("naive-suspended", inbound.Naive, 20006, true)

	users := store.NewUsers(s.db)
	u, err := users.Create(ctx, user.User{Name: "alice", Enabled: true, SubToken: "t1", CreatedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	susp, err := users.Create(ctx, user.User{Name: "bob", Enabled: true, SubToken: "t2", CreatedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, "UPDATE users SET suspended = 'quota' WHERE id = ?", susp.ID); err != nil {
		t.Fatal(err)
	}
	for _, b := range []struct{ user, inbound int64 }{{u.ID, naiveUsed.ID}, {susp.ID, naiveSusp.ID}} {
		if err := users.Bind(ctx, b.user, b.inbound, user.Credential{Password: "p"}); err != nil {
			t.Fatal(err)
		}
	}
	_ = naiveBare

	got, err := healthTargets(s.db)(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	nets := map[string]string{}
	for _, tg := range got {
		names = append(names, tg.Name)
		nets[tg.Name] = tg.Network
	}
	if want := []string{"vless", "hy2", "naive-used"}; len(names) != len(want) || names[0] != want[0] || names[1] != want[1] || names[2] != want[2] {
		t.Errorf("targets = %v, want %v", names, want)
	}
	if nets["vless"] != "tcp" || nets["hy2"] != "udp" {
		t.Errorf("networks = %v", nets)
	}
}

// 对真实核心与真实的 socket 表：核心监听的入站是 ok，没人监听的是 not_listening，被别的进程占着的是
// occupied_by_other（这时核心进程的 socket 表里没有它）；核心停了就不检查。
func TestHealthAgainstRealSingBox(t *testing.T) {
	ctx := context.Background()
	s := newInboundStack(t, realSingBox(t))
	if err := s.mgr.Start(ctx); err != nil {
		t.Fatalf("start core: %v", err)
	}
	main, err := s.svc.Create(ctx, inbound.Inbound{Name: "main", Protocol: inbound.VLESS})
	if err != nil {
		t.Fatal(err)
	}
	other, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	var idle int
	if l, err := net.Listen("tcp", "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	} else {
		idle = l.Addr().(*net.TCPAddr).Port
		l.Close()
	}
	extra := []health.Target{
		{ID: 900, Name: "idle", Protocol: "vless", Port: idle, Network: "tcp"},
		{ID: 901, Name: "taken", Protocol: "vless", Port: other.Addr().(*net.TCPAddr).Port, Network: "tcp"},
	}
	real := healthTargets(s.db)
	svc, err := health.New(health.Config{
		Targets: func(ctx context.Context) ([]health.Target, error) {
			ts, err := real(ctx)
			return append(ts, extra...), err
		},
		Core: healthCore(s.mgr), Net: health.HostNet{}, Grace: time.Nanosecond, MinManual: time.Nanosecond,
	})
	if err != nil {
		t.Fatal(err)
	}

	waitUntil(t, func() bool {
		rep, err := svc.Refresh(ctx)
		return err == nil && rep.Available
	})
	rep := svc.Report()
	got := map[int64]health.State{}
	for _, r := range rep.Results {
		got[r.ID] = r.State
	}
	if got[main.ID] != health.StateOK || got[900] != health.StateNotListening || got[901] != health.StateOccupied {
		t.Errorf("states = %v (main %d), want ok / not_listening / occupied_by_other", got, main.ID)
	}

	if err := s.mgr.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	rep, err = svc.Refresh(ctx)
	if err != nil || rep.Available || rep.Reason != health.ReasonNotRunning {
		t.Errorf("after stopping the core: %+v, %v", rep, err)
	}
}
