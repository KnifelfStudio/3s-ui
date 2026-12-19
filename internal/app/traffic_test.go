package app

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/core"
	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/store"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

func TestEnsureStatsPort(t *testing.T) {
	ctx := context.Background()
	s := newInboundStack(t, "")
	settings := store.NewSettings(s.db)

	port, err := ensureStatsPort(ctx, s.db, 28080)
	if err != nil {
		t.Fatal(err)
	}
	if port < randomPortLow || port > randomPortHigh || port == 28080 {
		t.Fatalf("port = %d, want one in %d-%d other than the panel's", port, randomPortLow, randomPortHigh)
	}
	if v, _ := settings.Get(ctx, core.SettingStatsPort); v != fmt.Sprint(port) {
		t.Errorf("stored %q, want %d", v, port)
	}
	// 已存的端口空闲就一直沿用：端口变了配置就变了，核心要白白重启。
	if again, err := ensureStatsPort(ctx, s.db, 28080); err != nil || again != port {
		t.Errorf("second call = %d, %v; want the stored %d", again, err, port)
	}

	// 已存的端口被别的程序占了：重新选一个并更新。
	ln := listenOn(t, port)
	defer ln.Close()
	next, err := ensureStatsPort(ctx, s.db, 28080)
	if err != nil || next == port {
		t.Fatalf("with the stored port busy: %d, %v", next, err)
	}
	if v, _ := settings.Get(ctx, core.SettingStatsPort); v != fmt.Sprint(next) {
		t.Errorf("stored %q after re-picking, want %d", v, next)
	}

	// 与面板端口或已有入站撞上同样重选。
	if _, err := s.svc.Create(ctx, inbound.Inbound{Name: "x", Protocol: inbound.VMess, Port: next}); err != nil {
		t.Fatal(err)
	}
	if p, err := ensureStatsPort(ctx, s.db, 28080); err != nil || p == next {
		t.Errorf("with an inbound on the stored port: %d, %v", p, err)
	}
	if err := settings.Set(ctx, core.SettingStatsPort, "28080"); err != nil {
		t.Fatal(err)
	}
	if p, err := ensureStatsPort(ctx, s.db, 28080); err != nil || p == 28080 {
		t.Errorf("with the panel port stored: %d, %v", p, err)
	}
}

// 验收：真实核心 + 真实客户端，用户经入站产生的流量被采集器读出并累计；核心重启后继续累加而不是归零或重复。
func TestTrafficEndToEndAgainstRealSingBox(t *testing.T) {
	ctx := context.Background()
	bin := realSingBox(t)
	s := newInboundStack(t, bin)
	if _, err := ensureStatsPort(ctx, s.db, 28080); err != nil {
		t.Fatal(err)
	}
	if err := s.mgr.Start(ctx); err != nil {
		t.Fatalf("start core: %v", err)
	}
	if !s.mgr.Status(ctx).Features.V2RayAPI {
		t.Skip("the sing-box at .tools was built without with_v2ray_api (run `make core`)")
	}

	users, err := newUserService(s.db, s.mgr, nil)
	if err != nil {
		t.Fatal(err)
	}
	in, err := s.svc.Create(ctx, inbound.Inbound{Name: "m", Protocol: inbound.VMess})
	if err != nil {
		t.Fatal(err)
	}
	u, err := users.Create(ctx, user.Input{Name: "alice", InboundIDs: []int64{in.ID}})
	if err != nil {
		t.Fatal(err)
	}
	bindings, err := store.NewUsers(s.db).ActiveBindings(ctx)
	if err != nil || len(bindings) != 1 {
		t.Fatalf("bindings = %+v, %v", bindings, err)
	}
	dialEventually(t, fmt.Sprintf("127.0.0.1:%d", in.Port))

	// 客户端：本地 mixed 入站 → 面板创建的 VMess 入站，用那个用户的 uuid。
	clientPort := freeTCPPort(t)
	clientCfg := fmt.Sprintf(`{"log":{"level":"warn"},
 "inbounds":[{"type":"mixed","tag":"in","listen":"127.0.0.1","listen_port":%d}],
 "outbounds":[{"type":"vmess","tag":"out","server":"127.0.0.1","server_port":%d,"uuid":%q,"security":"auto"}]}`,
		clientPort, in.Port, bindings[0].UUID)
	cfgPath := filepath.Join(t.TempDir(), "client.json")
	if err := os.WriteFile(cfgPath, []byte(clientCfg), 0o600); err != nil {
		t.Fatal(err)
	}
	client := exec.Command(bin, "run", "-c", cfgPath)
	if err := client.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Process.Kill(); _ = client.Wait() }()
	dialEventually(t, fmt.Sprintf("127.0.0.1:%d", clientPort))

	const payload = 300 << 10
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(make([]byte, payload))
	}))
	defer origin.Close()
	proxy, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", clientPort))
	hc := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}, Timeout: 10 * time.Second}
	fetch := func() {
		t.Helper()
		resp, err := hc.Get(origin.URL)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if n, err := io.Copy(io.Discard, resp.Body); err != nil || n != payload {
			t.Fatalf("read %d bytes, %v; want %d", n, err, payload)
		}
	}

	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	collector, svc, err := newTraffic(s.db, s.mgr, log)
	if err != nil {
		t.Fatal(err)
	}
	down := func() int64 {
		t.Helper()
		if err := collector.Tick(ctx); err != nil {
			t.Fatalf("Tick: %v", err)
		}
		rep, err := svc.Report(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !rep.Available {
			t.Fatalf("report unavailable: %+v", rep)
		}
		for _, tot := range rep.Users {
			if tot.UserID == u.ID {
				return tot.Down
			}
		}
		return 0
	}

	fetch()
	first := down()
	if first < payload {
		t.Fatalf("total down after one fetch = %d, want >= %d", first, payload)
	}
	fetch()
	second := down()
	if second < first+payload {
		t.Fatalf("total down after two fetches = %d, want >= %d", second, first+payload)
	}
	if idle := down(); idle != second {
		t.Errorf("total grew from %d to %d with no traffic: a read was counted twice", second, idle)
	}

	// 核心重启后计数器归零：累计值不能倒退，新流量照常加上。
	if err := s.mgr.Restart(ctx); err != nil {
		t.Fatal(err)
	}
	dialEventually(t, fmt.Sprintf("127.0.0.1:%d", in.Port))
	if after := down(); after != second {
		t.Fatalf("total changed across a restart with no traffic: %d -> %d", second, after)
	}
	fetch()
	if third := down(); third < second+payload {
		t.Errorf("total down after restart + one fetch = %d, want >= %d", third, second+payload)
	}
}

func listenOn(t *testing.T, port int) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	return ln
}

func freeTCPPort(t *testing.T) int {
	t.Helper()
	ln := listenOn(t, 0)
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}
