package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/diag"
	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/store"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

func newDiagSource(t *testing.T, s *inboundStack) diagSource {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	hs, err := newHealth(s.db, s.mgr, nil, log)
	if err != nil {
		t.Fatal(err)
	}
	https, err := newPanelHTTPS(s.db, log)
	if err != nil {
		t.Fatal(err)
	}
	st, err := newSettingsService(s.db, settingsRuntime{panelHTTPS: https, activePort: 28080})
	if err != nil {
		t.Fatal(err)
	}
	box, err := newSecretBox(s.cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	certs, magic, err := newCertService(s.db, s.cfg.DataDir, box, nil, nil, nil, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(magic.Close)
	if _, err := newDiag(s.db, s.mgr, hs, https, st, certs); err != nil {
		t.Fatal(err)
	}
	return diagSource{db: s.db, core: s.mgr, health: hs, https: https, settings: st, certs: certs}
}

func TestDiagSource(t *testing.T) {
	ctx := context.Background()
	s := newInboundStack(t, "")
	src := newDiagSource(t, s)
	ins := store.NewInbounds(s.db)
	for _, in := range []inbound.Inbound{
		{Name: "on", Protocol: inbound.VMess, Port: 20001, Enabled: true},
		{Name: "own", Protocol: inbound.Trojan, Port: 20002, Enabled: true, NodeAddress: "own.example.com", TLS: inbound.TLS{Mode: inbound.TLSCert}},
		{Name: "off", Protocol: inbound.VMess, Port: 20003},
		{Name: "naive", Protocol: inbound.Naive, Port: 20004, Enabled: true},
	} {
		in.CreatedAt = time.Now()
		if _, err := ins.Create(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	// 用回环地址访问面板、设置里什么都没填：节点地址取不到，但体检照常进行。
	got, err := src.Load(ctx, "127.0.0.1:28080")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Inbounds) != 3 || got.Inbounds[0].In.Name != "on" || got.Inbounds[1].In.Name != "own" {
		t.Fatalf("inbounds = %+v", got.Inbounds)
	}
	if got.Inbounds[0].Host != "" || got.Inbounds[1].Host != "own.example.com" || got.Inbounds[1].SNI != "own.example.com" {
		t.Errorf("hosts = %q, %q (sni %q)", got.Inbounds[0].Host, got.Inbounds[1].Host, got.Inbounds[1].SNI)
	}
	// 没有用户的 Naive 核心不会监听，其余照常。
	if got.Inbounds[0].Idle || !got.Inbounds[2].Idle {
		t.Errorf("idle = %v, %v", got.Inbounds[0].Idle, got.Inbounds[2].Idle)
	}
	// 没装核心：每个入站都说核心没在运行，而不是"暂时无法判断"。
	for _, in := range got.Inbounds {
		if in.Listen != "core_down" {
			t.Errorf("%s: listen = %q, want core_down", in.In.Name, in.Listen)
		}
	}
	if got.Panel.Port != 28080 || got.Panel.HTTPS != "off" || got.Panel.Domain != "" {
		t.Errorf("panel = %+v", got.Panel)
	}
}

func TestDiagProberSkips(t *testing.T) {
	ctx := context.Background()
	s := newInboundStack(t, "")
	p := diagProber{db: s.db, core: s.mgr, url: probeURL}
	in, err := s.svc.Create(ctx, inbound.Inbound{Name: "m", Protocol: inbound.VMess})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Probe(ctx, in, "127.0.0.1"); !errors.Is(err, diag.ErrNoUser) {
		t.Errorf("without a user: %v", err)
	}
	naive := inbound.Inbound{ID: 99, Protocol: inbound.Naive}
	if err := p.Probe(ctx, naive, "127.0.0.1"); !errors.Is(err, diag.ErrUnsupported) {
		t.Errorf("naive: %v", err)
	}
	users, err := newUserService(s.db, s.mgr, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := users.Create(ctx, user.Input{Name: "alice", InboundIDs: []int64{in.ID}}); err != nil {
		t.Fatal(err)
	}
	if err := p.Probe(ctx, in, "127.0.0.1"); !errors.Is(err, diag.ErrNoCore) {
		t.Errorf("without a core: %v", err)
	}
}

// 真实核心走一遍：服务端监听入站，客户端配置由 Prober 生成，经节点访问到本机的一个 HTTP 服务。
func TestDiagProbeThroughRealSingBox(t *testing.T) {
	ctx := context.Background()
	s := newInboundStack(t, realSingBox(t))
	if err := s.mgr.Start(ctx); err != nil {
		t.Fatalf("start core: %v", err)
	}
	in, err := s.svc.Create(ctx, inbound.Inbound{Name: "m", Protocol: inbound.VMess})
	if err != nil {
		t.Fatal(err)
	}
	users, err := newUserService(s.db, s.mgr, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := users.Create(ctx, user.Input{Name: "alice", InboundIDs: []int64{in.ID}}); err != nil {
		t.Fatal(err)
	}
	hit := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		select {
		case hit <- struct{}{}:
		default:
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	loaded, err := newDiagSource(t, s).Load(ctx, "")
	if err != nil || len(loaded.Inbounds) != 1 || loaded.Inbounds[0].Listen == "core_down" {
		t.Errorf("with a running core: %+v, %v", loaded.Inbounds, err)
	}
	p := diagProber{db: s.db, core: s.mgr, url: srv.URL}
	if err := p.Probe(ctx, in, "127.0.0.1"); err != nil {
		t.Fatalf("Probe = %v", err)
	}
	select {
	case <-hit:
	default:
		t.Fatal("the request never arrived")
	}
}

type blockingDiag struct{ started chan struct{} }

func (b blockingDiag) Run(ctx context.Context, _ string) (diag.Report, error) {
	close(b.started)
	<-ctx.Done()
	return diag.Report{}, ctx.Err()
}

// 面板要停下（重启、SIGTERM）时进行中的体检跟着结束，Shutdown 才不会等到超时。
func TestDiagStopsWithThePanel(t *testing.T) {
	stop, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := blockingDiag{started: make(chan struct{})}
	done := make(chan error, 1)
	go func() {
		_, err := untilStopped{stop: stop, diag: b}.Run(context.Background(), "")
		done <- err
	}()
	<-b.started
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("diagnostics outlived the panel")
	}
}
