package app

import (
	"context"
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/agent"
	"github.com/KnifelfStudio/cantabox/internal/cert"
	"github.com/KnifelfStudio/cantabox/internal/httpapi"
	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/logbuf"
	"github.com/KnifelfStudio/cantabox/internal/settings"
	"github.com/KnifelfStudio/cantabox/internal/store"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

func TestAgentPanel(t *testing.T) {
	ctx := context.Background()
	s := newInboundStack(t, "")
	src := newDiagSource(t, s) // 复用它组装好的设置与证书服务
	if _, err := store.NewInbounds(s.db).Create(ctx, inbound.Inbound{Name: "a", Protocol: inbound.VMess, Port: 20001, NodeAddress: "own.example.com", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	u, err := store.NewUsers(s.db).Create(ctx, user.User{Name: "alice", SubToken: "tok", CreatedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.NewCerts(s.db).Create(ctx, cert.Cert{Domain: "*.cert.example.com", Names: []string{"*.cert.example.com"}, Source: cert.SourceCustom, Status: cert.StatusIssued, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	kv := store.NewSettings(s.db)
	for k, v := range map[string]string{settings.KeyNodeAddress: "node.example.com", settings.KeyDomain: "panel.example.com"} {
		if err := kv.Set(ctx, k, v); err != nil {
			t.Fatal(err)
		}
	}
	panelLogs := logbuf.NewRing(8, 1)
	panelLogs.Add(logbuf.Entry{Level: logbuf.LevelWarn, Text: "hello"})
	p := agentPanel{
		db: s.db, settings: src.settings, certs: src.certs, panelLogs: panelLogs, coreLogs: logbuf.NewRing(8, 1),
		localAddrs: func(context.Context) ([]netip.Addr, bool) {
			return []netip.Addr{netip.MustParseAddr("203.0.113.7")}, true
		},
	}
	got, err := p.Private(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.Users[u.ID] != "alice" || len(got.Local) != 1 {
		t.Errorf("private = %+v", got)
	}
	for _, want := range []string{"panel.example.com", "node.example.com", "own.example.com", "*.cert.example.com"} {
		if !slices.Contains(got.Hosts, want) {
			t.Errorf("hosts %v lack %q", got.Hosts, want)
		}
	}
	if got := p.Logs("panel", 10, logbuf.LevelTrace); len(got) != 1 || got[0].Text != "hello" {
		t.Errorf("panel logs = %v", got)
	}
	if got := p.Logs("core", 10, logbuf.LevelTrace); len(got) != 0 {
		t.Errorf("core logs = %v", got)
	}
	if got := p.Logs("x", 10, logbuf.LevelTrace); got != nil {
		t.Errorf("unknown source = %v", got)
	}
}

type blockingAgent struct{ httpapi.AgentService }

func (blockingAgent) Chat(ctx context.Context, _ string, _ []agent.Message, _ func(agent.Event) error) error {
	<-ctx.Done()
	return ctx.Err()
}

// 面板要停下时进行中的对话随之结束，否则 Shutdown 等超时，重启变成报错退出。
func TestAgentStopsWithPanel(t *testing.T) {
	stop, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- agentUntilStopped{AgentService: blockingAgent{}, stop: stop}.Chat(context.Background(), "", nil, nil)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("chat still running after the panel started to stop")
	}
}
