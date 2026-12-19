package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/auth"
	"github.com/KnifelfStudio/cantabox/internal/config"
	"github.com/KnifelfStudio/cantabox/internal/core"
	"github.com/KnifelfStudio/cantabox/internal/rules"
	"github.com/KnifelfStudio/cantabox/internal/settings"
	"github.com/KnifelfStudio/cantabox/internal/store"
	"github.com/KnifelfStudio/cantabox/internal/turnstile"
)

// 首次启动自动建目录、建库并建表；重启再跑一遍也照样能开。
func TestOpenStoreCreatesSchema(t *testing.T) {
	ctx := context.Background()
	cfg := config.Config{DataDir: filepath.Join(t.TempDir(), "nested", "data")}

	for i := 0; i < 2; i++ {
		db, err := openStore(ctx, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
		if err != nil {
			t.Fatalf("openStore %d: %v", i, err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}

	info, err := os.Stat(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o700 {
		t.Errorf("data dir perm = %o, want 700", perm)
	}
	if _, err := os.Stat(filepath.Join(cfg.DataDir, "panel.db")); err != nil {
		t.Errorf("panel.db: %v", err)
	}
}

// testStack 打开一个全新的数据目录，返回 store、settings 与 auth 服务。
func testStack(t *testing.T, log *slog.Logger) (*store.DB, *store.Settings, *auth.Service) {
	t.Helper()
	db, err := openStore(context.Background(), config.Config{DataDir: filepath.Join(t.TempDir(), "data")}, log)
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db, store.NewSettings(db), newAuthService(db, log)
}

var (
	passwordInLog  = regexp.MustCompile(`password=(\S+)`)
	panelPathInLog = regexp.MustCompile(`panel_path=/(\S+)/`)
)

// 首次启动生成路径和管理员，并把凭据写进日志；之后的启动既不重新生成，也不再出现密码和路径。
func TestBootstrapShowsCredentialsOnce(t *testing.T) {
	ctx := context.Background()
	var first, second bytes.Buffer
	_, settings, svc := testStack(t, slog.New(slog.NewTextHandler(io.Discard, nil)))

	path1, err := bootstrap(ctx, settings, svc, slog.New(slog.NewTextHandler(&first, nil)))
	if err != nil {
		t.Fatalf("first bootstrap: %v", err)
	}
	path2, err := bootstrap(ctx, settings, svc, slog.New(slog.NewTextHandler(&second, nil)))
	if err != nil {
		t.Fatalf("second bootstrap: %v", err)
	}

	if path1 != path2 {
		t.Errorf("panel path changed between starts: %q -> %q", path1, path2)
	}
	if path1 != defaultPanelPath {
		t.Errorf("panel path = %q, want %q", path1, defaultPanelPath)
	}

	pw := passwordInLog.FindStringSubmatch(first.String())
	pathLogged := panelPathInLog.FindStringSubmatch(first.String())
	if pw == nil || pathLogged == nil {
		t.Fatalf("first start did not log credentials: %s", first.String())
	}
	if pathLogged[1] != path1 || !strings.Contains(first.String(), "username=admin") {
		t.Errorf("first start logged the wrong path/username: %s", first.String())
	}
	if _, err := svc.Login(ctx, netip.MustParseAddr("192.0.2.1"), "admin", pw[1], ""); err != nil {
		t.Errorf("the logged password does not work: %v", err)
	}

	for _, secret := range []string{pw[1], path1, "password"} {
		if strings.Contains(second.String(), secret) {
			t.Errorf("second start logged %q: %s", secret, second.String())
		}
	}
}

// 面板监听：-listen / PANEL_LISTEN 显式指定的原样用（且设置里的端口被锁住）；没指定就监听所有地址，端口取设置里的（缺省 9527）。
func TestPanelListen(t *testing.T) {
	tests := []struct {
		name       string
		stored     string // settings 里的 panel.port；空表示没设置
		explicit   string
		wantAddr   string
		wantPort   int
		wantLocked bool
		wantErr    bool
	}{
		{name: "default", wantAddr: "0.0.0.0:9527", wantPort: 9527},
		{name: "stored port", stored: "8080", wantAddr: "0.0.0.0:8080", wantPort: 8080},
		{name: "explicit wins", stored: "8080", explicit: "127.0.0.1:9000", wantAddr: "127.0.0.1:9000", wantPort: 9000, wantLocked: true},
		{name: "explicit is used even if the stored port is garbage", stored: "maybe", explicit: "127.0.0.1:9000", wantAddr: "127.0.0.1:9000", wantPort: 9000, wantLocked: true},
		{name: "garbage refuses to start", stored: "maybe", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			_, kv, _ := testStack(t, slog.New(slog.NewTextHandler(io.Discard, nil)))
			if tt.stored != "" {
				if err := kv.Set(ctx, settings.KeyPort, tt.stored); err != nil {
					t.Fatal(err)
				}
			}
			addr, port, locked, err := panelListen(ctx, kv, tt.explicit)
			if (err != nil) != tt.wantErr || addr != tt.wantAddr || port != tt.wantPort || locked != tt.wantLocked {
				t.Errorf("panelListen() = %q, %d, %v, %v; want %q, %d, %v, err=%v", addr, port, locked, err, tt.wantAddr, tt.wantPort, tt.wantLocked, tt.wantErr)
			}
		})
	}
}

func TestResetAdmin(t *testing.T) {
	ctx := context.Background()
	cfg := config.Config{DataDir: filepath.Join(t.TempDir(), "data")}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ip := netip.MustParseAddr("192.0.2.1")

	reset := func() (path, user, pass string) {
		t.Helper()
		var out bytes.Buffer
		if err := ResetAdmin(ctx, cfg, log, &out); err != nil {
			t.Fatalf("ResetAdmin: %v", err)
		}
		m := regexp.MustCompile(`panel path: /(\S+)/\nusername:   (\S+)\npassword:   (\S+)\n`).FindStringSubmatch(out.String())
		if m == nil {
			t.Fatalf("unexpected output: %q", out.String())
		}
		return m[1], m[2], m[3]
	}
	login := func(user, pass string) error {
		t.Helper()
		db, _, svc := reopen(t, cfg, log)
		defer db.Close()
		_, err := svc.Login(ctx, ip, user, pass, "")
		return err
	}

	// 全新数据目录：没有管理员也能用它建出来（面板路径同时生成）。
	path1, user, pass1 := reset()
	if user != "admin" || path1 == "" {
		t.Fatalf("fresh reset printed path %q user %q", path1, user)
	}
	if err := login(user, pass1); err != nil {
		t.Fatalf("login after first reset: %v", err)
	}

	// 再重置一次：路径和用户名不变，密码换新，旧密码作废。
	path2, user2, pass2 := reset()
	if path2 != path1 || user2 != user {
		t.Errorf("reset changed path/user: %q/%q -> %q/%q", path1, user, path2, user2)
	}
	if pass1 != auth.DefaultPassword || pass2 != auth.DefaultPassword {
		t.Errorf("reset passwords = %q, %q, want %q", pass1, pass2, auth.DefaultPassword)
	}
	if err := login(user, pass2); err != nil {
		t.Errorf("new password after reset: %v", err)
	}
}

func reopen(t *testing.T, cfg config.Config, log *slog.Logger) (*store.DB, *store.Settings, *auth.Service) {
	t.Helper()
	db, err := openStore(context.Background(), cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	return db, store.NewSettings(db), newAuthService(db, log)
}

// reset-admin 是丢了验证器之后的恢复路径：两步验证被关掉并告知操作者。它也是"怀疑被入侵"时的收尾，
// 所以所有 API Token 一并撤销（并告知撤销了几个），否则入侵者铸造的令牌会在重置之后继续有效。
func TestResetAdminDisablesTwoFactorAndRevokesTokens(t *testing.T) {
	ctx := context.Background()
	cfg := config.Config{DataDir: filepath.Join(t.TempDir(), "data")}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ip := netip.MustParseAddr("192.0.2.1")

	run := func() string {
		t.Helper()
		var out bytes.Buffer
		if err := ResetAdmin(ctx, cfg, log, &out); err != nil {
			t.Fatalf("ResetAdmin: %v", err)
		}
		return out.String()
	}
	first := run()
	if strings.Contains(first, "two-factor") {
		t.Errorf("reset mentioned two-factor although it was never on:\n%s", first)
	}
	if strings.Contains(first, "api tokens") {
		t.Errorf("reset mentioned API tokens although there were none:\n%s", first)
	}
	firstPass := regexp.MustCompile(`password:   (\S+)`).FindStringSubmatch(first)
	if firstPass == nil {
		t.Fatalf("no password in output:\n%s", first)
	}

	// 先创建令牌；然后直接在库里把 2FA 置为开启（走完整流程需要验证码，这里只关心 reset 的效果）。
	db, _, svc := reopen(t, cfg, log)
	tokens := make([]auth.IssuedToken, 2)
	for i := range tokens {
		var err error
		if tokens[i], err = svc.CreateToken(ctx, "ci"); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.NewAdmins(db).SetTOTP(ctx, auth.TOTP{Secret: "JBSWY3DPEHPK3PXP", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	db.Close()

	out := run()
	if !strings.Contains(out, "two-factor: was on, now disabled") {
		t.Errorf("reset output does not say two-factor was disabled:\n%s", out)
	}
	pass := regexp.MustCompile(`password:   (\S+)`).FindStringSubmatch(out)
	if pass == nil {
		t.Fatalf("no password in output:\n%s", out)
	}

	db, _, svc = reopen(t, cfg, log)
	defer db.Close()
	if on, err := svc.TwoFactorEnabled(ctx); err != nil || on {
		t.Errorf("TwoFactorEnabled after reset = %v, %v; want false", on, err)
	}
	if _, err := svc.Login(ctx, ip, "admin", pass[1], ""); err != nil {
		t.Errorf("login without a code after reset: %v", err)
	}
	if !strings.Contains(out, "api tokens: 2 revoked") {
		t.Errorf("reset output does not say how many API tokens were revoked:\n%s", out)
	}
	for i, tok := range tokens {
		if _, err := svc.AuthenticateToken(ctx, tok.Token); !errors.Is(err, auth.ErrUnauthenticated) {
			t.Errorf("token #%d after reset-admin = %v, want ErrUnauthenticated", i+1, err)
		}
	}
	if out := run(); strings.Contains(out, "two-factor") || strings.Contains(out, "api tokens") {
		t.Errorf("a second reset mentioned two-factor or API tokens again:\n%s", out)
	}
}

// 没装核心时面板照常启动：只记一条警告，状态显示"未安装"，核心目录（放配置与备份）已建好且仅限本用户。
func TestStartCoreWithoutBinary(t *testing.T) {
	ctx := context.Background()
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	cfg := config.Config{DataDir: filepath.Join(t.TempDir(), "data")}
	db, err := openStore(ctx, cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	buf.Reset()

	mgr, err := newCoreManager(db, cfg, rules.Cache{}, nil, nil, nil, nil, log)
	if err != nil {
		t.Fatalf("newCoreManager: %v", err)
	}
	startCore(ctx, mgr, log)

	if !strings.Contains(buf.String(), "level=WARN") || !strings.Contains(buf.String(), "not installed") {
		t.Errorf("log = %q, want a warning that sing-box is not installed", buf.String())
	}
	if st := mgr.Status(ctx); st.State != core.StateNotInstalled {
		t.Errorf("state = %v, want not_installed", st.State)
	}
	info, err := os.Stat(filepath.Join(cfg.DataDir, "core"))
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("core dir: %v, %v; want it created with perm 700", info, err)
	}
	if err := mgr.Stop(ctx); err != nil {
		t.Errorf("Stop on a core that never ran: %v", err)
	}
}

// Cloudflare 连不上或站点密钥写错时登录页通不过，reset-admin 是退路：它也关掉人机验证并告知操作者。
func TestResetAdminDisablesTurnstile(t *testing.T) {
	ctx := context.Background()
	cfg := config.Config{DataDir: filepath.Join(t.TempDir(), "data")}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	run := func() string {
		t.Helper()
		var out bytes.Buffer
		if err := ResetAdmin(ctx, cfg, log, &out); err != nil {
			t.Fatalf("ResetAdmin: %v", err)
		}
		return out.String()
	}
	if out := run(); strings.Contains(out, "human verification") {
		t.Errorf("reset mentioned human verification although it was never on:\n%s", out)
	}

	cf := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"success":true}`)) }))
	defer cf.Close()
	db, _, _ := reopen(t, cfg, log)
	box, err := newSecretBox(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := turnstile.NewService(turnstile.Config{Store: store.NewSettings(db), Secrets: box, VerifyURL: cf.URL})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Save(ctx, "0xSITE", "secret"); err != nil {
		t.Fatal(err)
	}
	db.Close()

	if out := run(); !strings.Contains(out, "human verification: was on, now disabled") {
		t.Errorf("reset output does not say human verification was disabled:\n%s", out)
	}
	db, _, _ = reopen(t, cfg, log)
	defer db.Close()
	svc, err = turnstile.NewService(turnstile.Config{Store: store.NewSettings(db), Secrets: box})
	if err != nil {
		t.Fatal(err)
	}
	if st, err := svc.Status(ctx); err != nil || st.Enabled {
		t.Errorf("Status after reset = %+v, %v; want disabled", st, err)
	}
}
