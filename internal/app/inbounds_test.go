package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/config"
	"github.com/KnifelfStudio/cantabox/internal/core"
	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/portfwd"
	"github.com/KnifelfStudio/cantabox/internal/rules"
	"github.com/KnifelfStudio/cantabox/internal/settings"
	"github.com/KnifelfStudio/cantabox/internal/store"
)

type inboundStack struct {
	svc   *inbound.Service
	mgr   *core.Manager
	cfg   config.Config
	db    *store.DB
	users *core.ConnUsers // 接在核心输出上，在线连接的测试用它认用户
}

// newInboundStack 组装真实的 store、core.Manager（Supervisor 守护真实进程）与入站 service。
// bin 非空时把它设为核心二进制，空则保持"未安装"。
func newInboundStack(t *testing.T, bin string) *inboundStack {
	t.Helper()
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	cfg := config.Config{Listen: "127.0.0.1:28080", DataDir: filepath.Join(t.TempDir(), "data")}
	db, err := openStore(ctx, cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if bin != "" {
		if err := store.NewSettings(db).Set(ctx, core.SettingBinaryPath, bin); err != nil {
			t.Fatal(err)
		}
	}
	users := core.NewConnUsers()
	mgr, err := newCoreManager(db, cfg, rules.Cache{}, nil, nil, users.Observe, nil, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mgr.Stop(context.Background()) })
	svc, err := newInboundService(db, mgr, noForwards{}, []int{28080}, false)
	if err != nil {
		t.Fatal(err)
	}
	return &inboundStack{svc: svc, mgr: mgr, cfg: cfg, db: db, users: users}
}

func realSingBox(t *testing.T) string {
	t.Helper()
	path, err := filepath.Abs("../../.tools/sing-box/sing-box")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Skipf("real sing-box not found at %s; skipping the test that runs it", path)
	}
	return path
}

// 没装核心也能管理入站：改库照常成功，只是没有东西可应用。
func TestInboundsWithoutCore(t *testing.T) {
	ctx := context.Background()
	s := newInboundStack(t, "")
	created, err := s.svc.Create(ctx, inbound.Inbound{Name: "main", Protocol: inbound.VLESS})
	if err != nil {
		t.Fatalf("Create without a core binary: %v", err)
	}
	if got, err := s.svc.Get(ctx, created.ID); err != nil || got.Name != "main" {
		t.Errorf("Get = %+v, %v", got, err)
	}
	if err := s.svc.Delete(ctx, created.ID); err != nil {
		t.Errorf("Delete: %v", err)
	}
}

// 面板自己的端口不能被入站占用。
func TestInboundCannotUsePanelPort(t *testing.T) {
	s := newInboundStack(t, "")
	_, err := s.svc.Create(context.Background(), inbound.Inbound{Name: "x", Protocol: inbound.VMess, Port: 28080})
	var ce *inbound.ConflictError
	if !errors.As(err, &ce) {
		t.Fatalf("err = %v, want a ConflictError for the panel port", err)
	}
}

// 设置里保存了新的面板端口（重启后生效）之后，入站也不能占它，否则重启后面板起不来。
func TestInboundCannotUseSavedPanelPort(t *testing.T) {
	s := newInboundStack(t, "")
	ctx := context.Background()
	if err := store.NewSettings(s.db).Set(ctx, settings.KeyPort, "28081"); err != nil {
		t.Fatal(err)
	}
	_, err := s.svc.Create(ctx, inbound.Inbound{Name: "x", Protocol: inbound.VMess, Port: 28081})
	var ce *inbound.ConflictError
	if !errors.As(err, &ce) {
		t.Fatalf("err = %v, want a ConflictError for the saved panel port", err)
	}
}

// 面板端口由 -listen / PANEL_LISTEN 锁定时，设置里保存的端口不会生效，入站可以用它。
func TestLockedPanelPortIgnoresSavedPort(t *testing.T) {
	s := newInboundStack(t, "")
	ctx := context.Background()
	if err := store.NewSettings(s.db).Set(ctx, settings.KeyPort, "28081"); err != nil {
		t.Fatal(err)
	}
	svc, err := newInboundService(s.db, s.mgr, noForwards{}, []int{28080}, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Create(ctx, inbound.Inbound{Name: "x", Protocol: inbound.VMess, Port: 28081}); err != nil {
		t.Fatalf("Create on a port the locked panel will never use: %v", err)
	}
}

func dialEventually(t *testing.T, addr string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			_ = c.Close()
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("nothing is listening on %s: %v", addr, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// 验收：只填名称就能创建出一个可用入站，并真的生效到 sing-box；停用与删除也一样生效。
func TestInboundLifecycleAgainstRealSingBox(t *testing.T) {
	ctx := context.Background()
	s := newInboundStack(t, realSingBox(t))
	if err := s.mgr.Start(ctx); err != nil {
		t.Fatalf("start core: %v", err)
	}

	created, err := s.svc.Create(ctx, inbound.Inbound{Name: "main", Protocol: inbound.VLESS})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	addr := fmt.Sprintf("127.0.0.1:%d", created.Port)
	dialEventually(t, addr)
	live, err := os.ReadFile(filepath.Join(s.cfg.DataDir, "core", "config.json"))
	if err != nil || !strings.Contains(string(live), fmt.Sprintf(`"listen_port": %d`, created.Port)) {
		t.Errorf("live config lacks the new inbound (err %v):\n%s", err, live)
	}

	// 停用：端口不再监听，但仍被占用。
	if _, err := s.svc.SetEnabled(ctx, created.ID, false); err != nil {
		t.Fatal(err)
	}
	waitClosed(t, addr)
	if _, err := s.svc.Create(ctx, inbound.Inbound{Name: "other", Protocol: inbound.VMess, Port: created.Port}); err == nil {
		t.Error("a disabled inbound must keep its port reserved")
	}

	if _, err := s.svc.SetEnabled(ctx, created.ID, true); err != nil {
		t.Fatal(err)
	}
	dialEventually(t, addr)
	if err := s.svc.Delete(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	waitClosed(t, addr)
}

func waitClosed(t *testing.T, addr string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err != nil {
			return
		}
		_ = c.Close()
		if time.Now().After(deadline) {
			t.Fatalf("%s is still listening", addr)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// 端口被本机别的进程占着时，sing-box 起不来：入站不能留在数据库里，核心要回到原来的配置继续运行。
func TestInboundOnBusyPortRollsBack(t *testing.T) {
	ctx := context.Background()
	s := newInboundStack(t, realSingBox(t))
	if err := s.mgr.Start(ctx); err != nil {
		t.Fatalf("start core: %v", err)
	}
	good, err := s.svc.Create(ctx, inbound.Inbound{Name: "good", Protocol: inbound.VLESS})
	if err != nil {
		t.Fatal(err)
	}

	busy, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	busyPort := busy.Addr().(*net.TCPAddr).Port

	_, err = s.svc.Create(ctx, inbound.Inbound{Name: "clash", Protocol: inbound.VMess, Port: busyPort})
	var ae *core.ActivationError
	if !errors.As(err, &ae) || !ae.Restored {
		t.Fatalf("err = %v, want an ActivationError with the old configuration restored", err)
	}
	all, _ := s.svc.List(ctx)
	if len(all) != 1 || all[0].ID != good.ID {
		t.Errorf("inbounds after a failed create = %+v, want only the good one", all)
	}
	if st := s.mgr.Status(ctx); st.State != core.StateRunning {
		t.Errorf("core state = %v, want running on the previous configuration", st.State)
	}
	dialEventually(t, fmt.Sprintf("127.0.0.1:%d", good.Port))
}

// noForwards 是不碰内核的 forwarder。
type noForwards struct{}

func (noForwards) Sync(context.Context, []portfwd.Rule) error { return nil }

func TestForwardRulesOnlyForEnabledInboundsWithRanges(t *testing.T) {
	hy := func(port int, enabled bool, ranges string) inbound.Inbound {
		return inbound.Inbound{Port: port, Enabled: enabled, Options: inbound.Options{PortRange: ranges}}
	}
	got := forwardRules([]inbound.Inbound{
		hy(443, true, "20000-30000,40000-40100"),
		hy(444, false, "50000-50100"), // 停用的入站不转发
		hy(445, true, ""),             // 没配端口跳跃
	})
	want := []portfwd.Rule{{Ports: [][2]int{{20000, 30000}, {40000, 40100}}, To: 443}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("rules = %+v, want %+v", got, want)
	}
}

// recordForwards 记下每次同步的规则，最后一次就是内核里此刻的状态。
type recordForwards struct{ last []portfwd.Rule }

func (r *recordForwards) Sync(_ context.Context, rules []portfwd.Rule) error {
	r.last = rules
	return nil
}

// 入站写入在转发同步之后失败（核心拒绝新配置）、库回滚时，内核里的转发要跟着改回已提交的状态。
func TestInTxRestoresForwardsOnRollback(t *testing.T) {
	ctx := context.Background()
	s := newInboundStack(t, "")
	fwd := &recordForwards{}
	tx := inboundTx{db: s.db, core: s.mgr, fwd: fwd}
	boom := errors.New("core rejected the config")
	err := tx.InTx(ctx, func(st inbound.Store, apply func(context.Context) error) error {
		if _, err := st.Create(ctx, inbound.Inbound{Name: "hy", Protocol: inbound.Hysteria2, Port: 30443, Enabled: true,
			Options: inbound.Options{PortRange: "40000-40100"}}); err != nil {
			return err
		}
		if err := apply(ctx); err != nil {
			return err
		}
		if len(fwd.last) != 1 {
			t.Fatalf("forwards inside the transaction = %+v, want the new range", fwd.last)
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("InTx = %v, want %v", err, boom)
	}
	if len(fwd.last) != 0 {
		t.Errorf("forwards after rollback = %+v, want none (the database has no inbound)", fwd.last)
	}
}
