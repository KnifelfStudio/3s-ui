package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/auth"
	"github.com/KnifelfStudio/cantabox/internal/backup"
	"github.com/KnifelfStudio/cantabox/internal/cert"
	"github.com/KnifelfStudio/cantabox/internal/notify"
	"github.com/KnifelfStudio/cantabox/internal/panelhttps"
	"github.com/KnifelfStudio/cantabox/internal/route"
	"github.com/KnifelfStudio/cantabox/internal/rules"
	"github.com/KnifelfStudio/cantabox/internal/secret"
	"github.com/KnifelfStudio/cantabox/internal/settings"
	"github.com/KnifelfStudio/cantabox/internal/store"
	"github.com/KnifelfStudio/cantabox/internal/tgbot"
	"github.com/KnifelfStudio/cantabox/internal/turnstile"
)

const apiPath = "/testpanel/api/v1"

type harness struct {
	h     http.Handler
	creds auth.Credentials
	clock *testClock
	core  *fakeCore
	vers  *fakeVersions
	ins   *fakeInbounds
	users *fakeUsers
	traf  *fakeTraffic
	conns *fakeConns
	hlth  *fakeHealth
	diag  *fakeDiag
	agent *fakeAgent
	share *fakeShare
	subs  *fakeSubscriptions
	// static 是前端构建产物；是同一个 map，测试可以删掉其中的文件（如没构建时的 sub.html）。
	static fstest.MapFS
	sys    *fakeSystem
	certs  *fakeCertBackend
	bak    *fakeBackup
	logs   *fakeLogs
	db     *store.DB // 证书服务用的真实数据库：测试直接往里放引用证书的入站
	// panelHTTPS 是真实的面板 HTTPS 服务（真实数据库）：证书按设置里的基础域名找。
	panelHTTPS *panelhttps.Service
	// restarts 是「重启面板」被调用的次数。
	restarts *int
	// telegram 是假的 Bot API 收到的请求路径（真实的通知服务，通道指向它）。
	telegram *telegramHits
	// outApplyErr 是出站与路由规则写入时"应用配置"的结果（真实的 route 服务与数据库，只有核心是假的）；nil 即 sing-box 接受。
	outApplyErr *error
	// warp 是一键注册 Warp 的假注册接口。
	warp *fakeWarp
	// pupd 是面板的版本检查与自更新（假的）。
	pupd *fakePanelUpdate
	// turnMissing 是人机验证开启前"还缺的条件"（panel_https、public_url）；缺省为空。
	turnMissing *[]string
	// routes 是实际注册的全部路由模式（openapi_test.go 用它核对文档）。
	routes []string
}

type telegramHits struct {
	mu    sync.Mutex
	paths []string
}

func (h *telegramHits) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	h.paths = append(h.paths, r.URL.Path)
	h.mu.Unlock()
	fmt.Fprint(w, `{"ok":true,"result":{}}`)
}

func (h *telegramHits) got() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.paths...)
}

// testClock 是 Service 与限速器共用的假时钟：TOTP 的时间步、令牌的"最近使用"、封禁到期都靠它推进，测试不用 sleep。
type testClock struct{ t time.Time }

func (c *testClock) Now() time.Time          { return c.t }
func (c *testClock) Advance(d time.Duration) { c.t = c.t.Add(d) }

// newHarness 搭起完整的 认证 → store(SQLite) → HTTP 链路，只有前端文件是假的。
func newHarness(t *testing.T) *harness {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Init(ctx); err != nil {
		t.Fatal(err)
	}

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	clock := &testClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	limiter := auth.NewLimiter(auth.LimiterConfig{MaxFailures: 3, Lockout: 10 * time.Minute, Now: clock.Now})
	svc := auth.NewService(store.NewAdmins(db), store.NewSessions(db), store.NewTokens(db), store.NewAuthTx(db), limiter, log, clock.Now)
	creds, err := svc.EnsureAdmin(ctx)
	if err != nil || creds == nil {
		t.Fatalf("EnsureAdmin = %v, %v", creds, err)
	}
	// 新建的账号要先改掉默认凭据（见 TestDefaultCredentialsGateEverything）；其余测试先解除。
	if err := store.NewAdmins(db).SetMustChange(ctx, false); err != nil {
		t.Fatal(err)
	}

	fc := &fakeCore{}
	fv := &fakeVersions{}
	fi := &fakeInbounds{}
	fu := &fakeUsers{}
	ft := &fakeTraffic{}
	fconns := &fakeConns{}
	fhealth := &fakeHealth{}
	fdiag := &fakeDiag{}
	fagent := &fakeAgent{}
	fpupd := &fakePanelUpdate{}
	// 真实的人机验证服务与数据库，只有 Cloudflare 那一端是假的（见 turnstile_test.go）。
	turnMissing := new([]string) // 开启前还缺的条件；缺省为空，即都满足
	turnSvc := newTestTurnstile(t, db, turnMissing)
	fs := &fakeShare{}
	fsub := &fakeSubscriptions{ruleDir: t.TempDir()}
	static := fstest.MapFS{
		"index.html":    {Data: []byte(`<html><head></head><body>app</body></html>`)},
		"sub.html":      {Data: []byte(`<html><head></head><body>sub</body></html>`)},
		"assets/app.js": {Data: []byte("console.log(1)")},
	}
	fsys := &fakeSystem{}
	// 真实的证书服务与数据库，只有 certmagic 那一层是假的：规则在 cert 包里测，这里看路由、权限与错误映射。
	fcert := &fakeCertBackend{}
	secretBox, err := secret.New(bytes.Repeat([]byte{1}, secret.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	certSvc, err := cert.NewService(cert.Config{Store: store.NewCerts(db), Backend: fcert, Secrets: secretBox, Dir: t.TempDir(), Log: log})
	if err != nil {
		t.Fatal(err)
	}
	fbak := &fakeBackup{}
	flogs := newFakeLogs()
	// 真实的定时备份（真实数据库与注册表里的目标），只是不启动 Run：规则在 backup 包里测，这里看路由、权限与不回显。
	bakSvc, err := backup.NewService(backup.Config{DataDir: t.TempDir(), DB: db, Log: log,
		Prepare: func(context.Context, string, string, string) (backup.DBInfo, error) { return backup.DBInfo{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	sched, err := backup.NewScheduler(backup.SchedulerConfig{Service: bakSvc, Store: store.NewBackupSchedule(db), Secrets: secretBox, Log: log, Now: clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	// 真实的面板 HTTPS 状态与设置服务（真实数据库）：证书按设置里的基础域名找，端口检查是假的（busyPort 被占）。
	panelHTTPS, err := panelhttps.NewService(panelhttps.Config{
		Store: store.NewPanelHTTPS(db), Log: log,
		Domain: func(ctx context.Context) (string, error) {
			v, err := settings.Load(ctx, store.NewSettings(db))
			return v.Domain, err
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	settingsSvc, err := settings.NewService(settings.Config{
		Store: store.NewSettings(db),
		Tx:    testSettingsTx{db},
		// 面板这次启动在 testActivePort 上，保存的端口重启后才生效。
		ActivePort: testActivePort,
		CheckPort: func(_ context.Context, port int) error {
			if port == busyPort {
				return errors.New("port is already used by an inbound")
			}
			return nil
		},
		HTTPS: func(ctx context.Context) (bool, error) {
			st, err := panelHTTPS.Status(ctx)
			return st.State == panelhttps.StateOn, err
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	restarts := 0
	// 真实的通知服务（真实数据库与 Telegram 通道），Bot API 是本机的假服务；不启动 Run：规则在 notify 包里测，这里看路由、权限与不回显。
	tg := &telegramHits{}
	tgSrv := httptest.NewServer(tg)
	t.Cleanup(tgSrv.Close)
	notifySvc, err := notify.NewService(notify.Config{Store: store.NewNotify(db), Secrets: secretBox, Channels: []notify.ChannelSpec{notify.TelegramSpec(tgSrv.URL)}, Log: log, Now: clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	// 真实的 Bot 设置（真实数据库，Token 取自上面的通知服务），不启动 Run：规则在 tgbot 包里测，这里看路由与权限。
	tgbotSvc, err := tgbot.NewService(tgbot.Config{
		Store: store.NewTgBot(db), Users: fu, System: fsys, Core: noCore{}, Log: log,
		Token: func(ctx context.Context) (string, error) {
			tok, err := notifySvc.Credential(ctx, notify.TelegramID, "bot_token")
			if errors.Is(err, notify.ErrNotConfigured) {
				return "", tgbot.ErrNoToken
			}
			return tok, err
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// 真实的出站服务（真实数据库），应用配置是假的：规则在 route 包里测，这里看路由、权限、脱敏与错误映射。
	outApplyErr := new(error)
	fwarp := &fakeWarp{}
	routeCfg := route.Config{Store: store.NewOutbounds(db), Tx: testOutboundTx{db, outApplyErr}, Secrets: secretBox, Warp: fwarp}
	outboundSvc, err := route.NewService(routeCfg)
	if err != nil {
		t.Fatal(err)
	}
	// 路由规则与出站共用同一个事务与假的"应用配置"。
	routeRuleSvc, err := route.NewRuleService(routeCfg)
	if err != nil {
		t.Fatal(err)
	}
	dnsSvc, err := route.NewDNSService(routeCfg, routeRuleSvc)
	if err != nil {
		t.Fatal(err)
	}
	// 订阅分流表：真实的 rules.Service 配真实数据库（默认行由 schema.sql 灌入）。
	subRuleSvc, err := rules.NewService(rules.ServiceConfig{Store: store.NewSubRules(db), Tx: testSubRuleTx{db}})
	if err != nil {
		t.Fatal(err)
	}
	srv, h, err := build(Config{
		Static:         static,
		PanelPath:      "testpanel",
		Auth:           svc,
		Core:           fc,
		CoreVersions:   fv,
		Inbounds:       fi,
		Outbounds:      outboundSvc,
		RouteRules:     routeRuleSvc,
		SubRules:       subRuleSvc,
		DNS:            dnsSvc,
		Users:          fu,
		Traffic:        ft,
		Connections:    fconns,
		Health:         fhealth,
		Diag:           fdiag,
		Agent:          fagent,
		Settings:       settingsSvc,
		Share:          fs,
		Subscriptions:  fsub,
		Certs:          certSvc,
		System:         fsys,
		PanelHTTPS:     panelHTTPS,
		Restart:        func() { restarts++ },
		Backup:         fbak,
		BackupSchedule: sched,
		Notify:         notifySvc,
		TgBot:          tgbotSvc,
		Logs:           flogs,
		PanelUpdate:    fpupd,
		Turnstile:      turnSvc,
		Log:            log,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &harness{h: h, creds: *creds, clock: clock, core: fc, vers: fv, ins: fi, users: fu, traf: ft, conns: fconns, hlth: fhealth, diag: fdiag, agent: fagent, share: fs, subs: fsub, static: static, sys: fsys, certs: fcert, bak: fbak, logs: flogs, db: db, panelHTTPS: panelHTTPS, restarts: &restarts, telegram: tg, outApplyErr: outApplyErr, warp: fwarp, pupd: fpupd, turnMissing: turnMissing, routes: srv.routes}
}

type reqOpt func(*http.Request)

func withCookie(c *http.Cookie) reqOpt { return func(r *http.Request) { r.AddCookie(c) } }
func withHeader(k, v string) reqOpt    { return func(r *http.Request) { r.Header.Set(k, v) } }
func fromIP(addr string) reqOpt        { return func(r *http.Request) { r.RemoteAddr = addr } }

// do 发起请求。body 非空时按 JSON 发送（并带上 Content-Type）。
func (hn *harness) do(method, target, body string, opts ...reqOpt) *httptest.ResponseRecorder {
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, rd)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, o := range opts {
		o(req)
	}
	rec := httptest.NewRecorder()
	hn.h.ServeHTTP(rec, req)
	return rec
}

func (hn *harness) login(t *testing.T, password string, opts ...reqOpt) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"username": hn.creds.Username, "password": password})
	return hn.do("POST", apiPath+"/auth/login", string(body), opts...)
}

func (hn *harness) mustLogin(t *testing.T) *http.Cookie {
	t.Helper()
	rec := hn.login(t, hn.creds.Password)
	if rec.Code != 200 {
		t.Fatalf("login status = %d, body %s", rec.Code, rec.Body)
	}
	return sessionCookie(t, rec)
}

func sessionCookie(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookieName || c.Name == secureSessionCookieName {
			return c
		}
	}
	t.Fatalf("no session cookie in %v", rec.Header()["Set-Cookie"])
	return nil
}

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body %q is not the unified error shape: %v", rec.Body, err)
	}
	if body.Error.Code == "" || body.Error.Message == "" {
		t.Fatalf("error body %q lacks code or message", rec.Body)
	}
	return body.Error.Code
}

func TestRequiresSession(t *testing.T) {
	hn := newHarness(t)
	tests := []struct{ method, path, body string }{
		{"GET", "/account", ""},
		{"PUT", "/account", `{"username":"y"}`},
		{"POST", "/auth/logout", `{}`},
		{"GET", "/account/2fa", ""},
		{"POST", "/account/2fa/setup", `{}`},
		{"POST", "/account/2fa/enable", `{"code":"123456"}`},
		{"POST", "/account/2fa/disable", `{}`},
		{"GET", "/tokens", ""},
		{"POST", "/tokens", `{}`},
		{"DELETE", "/tokens/1", `{}`},
	}
	for _, tt := range tests {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			rec := hn.do(tt.method, apiPath+tt.path, tt.body)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", rec.Code)
			}
			if code := errorCode(t, rec); code != "unauthorized" {
				t.Errorf("code = %q, want unauthorized", code)
			}
		})
	}

	t.Run("bogus session cookie", func(t *testing.T) {
		rec := hn.do("GET", apiPath+"/account", "", withCookie(&http.Cookie{Name: sessionCookieName, Value: "forged"}))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})
}

func TestLoginSetsSessionCookie(t *testing.T) {
	hn := newHarness(t)

	tests := []struct {
		name       string
		opts       []reqOpt
		wantSecure bool
	}{
		{"plain http", nil, false},
		{"behind a TLS-terminating proxy", []reqOpt{withHeader("X-Forwarded-Proto", "https")}, true},
		{"forwarded proto list uses the first hop", []reqOpt{withHeader("X-Forwarded-Proto", "https, http")}, true},
		{"forwarded http", []reqOpt{withHeader("X-Forwarded-Proto", "http")}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := hn.login(t, hn.creds.Password, tt.opts...)
			if rec.Code != 200 {
				t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
			}
			c := sessionCookie(t, rec)
			if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode {
				t.Errorf("cookie HttpOnly=%v SameSite=%v, want HttpOnly and Strict", c.HttpOnly, c.SameSite)
			}
			if c.Path != "/testpanel/" {
				t.Errorf("cookie Path = %q, want it scoped to the panel path", c.Path)
			}
			if c.Secure != tt.wantSecure {
				t.Errorf("cookie Secure = %v, want %v", c.Secure, tt.wantSecure)
			}
			// HTTPS 与 HTTP 的 cookie 不能同名：浏览器不让 HTTP 页面覆盖同名的 Secure cookie，HTTP 登录会白登。
			if wantName := map[bool]string{false: sessionCookieName, true: secureSessionCookieName}[tt.wantSecure]; c.Name != wantName {
				t.Errorf("cookie Name = %q, want %q", c.Name, wantName)
			}
			if got := hn.do("GET", apiPath+"/account", "", append(tt.opts, withCookie(c))...); got.Code != 200 {
				t.Errorf("GET /account with the cookie over the same scheme = %d %s", got.Code, got.Body)
			}
			if c.Expires.IsZero() || c.Value == "" {
				t.Errorf("cookie lacks value or expiry: %+v", c)
			}
			var body accountResponse
			_ = json.Unmarshal(rec.Body.Bytes(), &body)
			if body.Username != hn.creds.Username {
				t.Errorf("login response username = %q", body.Username)
			}
			if strings.Contains(rec.Body.String(), c.Value) {
				t.Error("session token leaked into the response body")
			}
		})
	}

	// 用拿到的 cookie 访问受保护的接口。
	cookie := hn.mustLogin(t)
	rec := hn.do("GET", apiPath+"/account", "", withCookie(cookie))
	if rec.Code != 200 {
		t.Fatalf("GET account with session = %d, body %s", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
}

func TestLoginFailures(t *testing.T) {
	hn := newHarness(t)

	t.Run("wrong password", func(t *testing.T) {
		rec := hn.login(t, "wrong", fromIP("192.0.2.10:1000"))
		if rec.Code != http.StatusUnauthorized || errorCode(t, rec) != "invalid_credentials" {
			t.Fatalf("status = %d body %s, want 401 invalid_credentials", rec.Code, rec.Body)
		}
		if len(rec.Result().Cookies()) != 0 {
			t.Error("failed login set a cookie")
		}
	})

	t.Run("malformed bodies", func(t *testing.T) {
		for name, body := range map[string]string{
			"not json":      `nope`,
			"unknown field": `{"username":"a","password":"b","extra":1}`,
			"wrong type":    `{"username":1}`,
		} {
			rec := hn.do("POST", apiPath+"/auth/login", body, fromIP("192.0.2.11:1000"))
			if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "bad_request" {
				t.Errorf("%s: status = %d body %s, want 400 bad_request", name, rec.Code, rec.Body)
			}
		}
	})
}

// 错误密码按来源 IP 计数；超过上限后 429，且换来源不受影响。
func TestLoginRateLimited(t *testing.T) {
	hn := newHarness(t)
	attacker := fromIP("198.51.100.5:4000")

	for i := 1; i <= 3; i++ {
		if rec := hn.login(t, "wrong", attacker); rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: status = %d, want 401", i, rec.Code)
		}
	}
	// 即便这次密码是对的，被封期间也要拒绝。
	rec := hn.login(t, hn.creds.Password, attacker)
	if rec.Code != http.StatusTooManyRequests || errorCode(t, rec) != "rate_limited" {
		t.Fatalf("4th attempt: status = %d body %s, want 429 rate_limited", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("Retry-After"); got != "600" {
		t.Errorf("Retry-After = %q, want 600", got)
	}
	if len(rec.Result().Cookies()) != 0 {
		t.Error("blocked login set a cookie")
	}

	// 同一个 /32 的另一个端口还是同一来源；另一个 IP 不受影响。
	if rec := hn.login(t, hn.creds.Password, fromIP("198.51.100.5:4001")); rec.Code != http.StatusTooManyRequests {
		t.Errorf("same IP, other port: status = %d, want 429", rec.Code)
	}
	if rec := hn.login(t, hn.creds.Password, fromIP("198.51.100.6:4000")); rec.Code != 200 {
		t.Errorf("other IP: status = %d, want 200", rec.Code)
	}
}

func TestOutsidePrefixIsNotFound(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)

	paths := []string{
		"/", "/login", "/index.html", "/assets/app.js", "/api/v1/account", "/api/v1/auth/login",
		"/other/", "/other/api/v1/account", "/testpane/", "/testpanelx/", "/testpanel/../",
	}
	var first string
	for _, p := range paths {
		// 带着有效 cookie 也一样：前缀之外没有任何东西。
		rec := hn.do("GET", p, "", withCookie(cookie))
		if p == "/testpanel/../" {
			// ServeMux 先把路径归一化成 "/"（重定向过去），而 "/" 在前缀之外，仍然是 404。
			if rec.Code != http.StatusTemporaryRedirect || rec.Header().Get("Location") != "/" {
				t.Errorf("GET %s = %d Location %q, want a redirect to /", p, rec.Code, rec.Header().Get("Location"))
			}
			continue
		}
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", p, rec.Code)
			continue
		}
		// 所有 404 的响应体必须一致且不含任何面板线索。
		if first == "" {
			first = rec.Body.String()
		} else if rec.Body.String() != first {
			t.Errorf("GET %s: body %q differs from the other 404s %q", p, rec.Body, first)
		}
		if strings.Contains(strings.ToLower(rec.Body.String()), "panel") {
			t.Errorf("GET %s: 404 body hints at a panel: %q", p, rec.Body)
		}
	}

	// 不带斜杠的面板根重定向到带斜杠的（前端的相对路径依赖它）。
	rec := hn.do("GET", "/testpanel", "")
	if rec.Code != http.StatusTemporaryRedirect || rec.Header().Get("Location") != "/testpanel/" {
		t.Errorf("GET /testpanel = %d Location %q, want a redirect to /testpanel/", rec.Code, rec.Header().Get("Location"))
	}
}

func TestFrontendUnderPrefix(t *testing.T) {
	hn := newHarness(t)

	for _, target := range []string{"/testpanel/", "/testpanel/login", "/testpanel/inbounds/3"} {
		rec := hn.do("GET", target, "")
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `<base href="/testpanel/">`) {
			t.Errorf("GET %s = %d, body %q; want the index with <base>", target, rec.Code, rec.Body)
		}
	}
	if rec := hn.do("GET", "/testpanel/assets/app.js", ""); rec.Code != 200 || rec.Body.String() != "console.log(1)" {
		t.Errorf("asset = %d %q", rec.Code, rec.Body)
	}
	if rec := hn.do("GET", "/testpanel/assets/gone.js", ""); rec.Code != 404 {
		t.Errorf("missing asset = %d, want 404", rec.Code)
	}
	// 前端页面本身无需登录（登录页要能打开）。
	rec := hn.do("GET", "/testpanel/", "")
	for h, want := range map[string]string{
		"X-Content-Type-Options":  "nosniff",
		"X-Frame-Options":         "DENY",
		"Referrer-Policy":         "no-referrer",
		"Content-Security-Policy": contentSecurityPolicy,
	} {
		if got := rec.Header().Get(h); got != want {
			t.Errorf("%s = %q, want %q", h, got, want)
		}
	}
}

func TestAPIRequiresJSONContentType(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	creds := `{"username":"admin","password":"x"}`

	tests := []struct {
		name        string
		method      string
		path        string
		contentType string // 空表示不带
	}{
		{"login as plain text", "POST", "/auth/login", "text/plain"},
		{"login as a form", "POST", "/auth/login", "application/x-www-form-urlencoded"},
		{"login without a type", "POST", "/auth/login", ""},
		{"logout as a form", "POST", "/auth/logout", "application/x-www-form-urlencoded"},
		{"update account as plain text", "PUT", "/account", "text/plain"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, apiPath+tt.path, strings.NewReader(creds))
			if tt.contentType != "" {
				req.Header.Set("Content-Type", tt.contentType)
			}
			req.AddCookie(cookie)
			rec := httptest.NewRecorder()
			hn.h.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnsupportedMediaType || errorCode(t, rec) != "unsupported_media_type" {
				t.Fatalf("status = %d body %s, want 415", rec.Code, rec.Body)
			}
		})
	}

	// 带 charset 的 JSON 类型是合法的；GET 不受限制。
	rec := hn.do("POST", apiPath+"/auth/login", `{"username":"admin","password":"wrong"}`,
		withHeader("Content-Type", "application/json; charset=utf-8"), fromIP("192.0.2.50:1"))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("json with charset: status = %d, want 401 from the handler", rec.Code)
	}
}

func TestUnknownAPIRouteIsJSON404(t *testing.T) {
	hn := newHarness(t)
	rec := hn.do("GET", apiPath+"/nope", "")
	if rec.Code != 404 || errorCode(t, rec) != "not_found" {
		t.Fatalf("status = %d body %s, want 404 not_found", rec.Code, rec.Body)
	}
}

func TestLogout(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)

	rec := hn.do("POST", apiPath+"/auth/logout", `{}`, withCookie(cookie))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("logout status = %d, want 204", rec.Code)
	}
	cleared := sessionCookie(t, rec)
	if cleared.MaxAge >= 0 || cleared.Path != "/testpanel/" {
		t.Errorf("logout cookie = %+v, want it expired on the panel path", cleared)
	}
	// 服务端会话已删除：旧 cookie 立即失效，而不只是浏览器忘了它。
	if rec := hn.do("GET", apiPath+"/account", "", withCookie(cookie)); rec.Code != http.StatusUnauthorized {
		t.Errorf("replaying the old cookie = %d, want 401", rec.Code)
	}
}

func TestChangeAccountFlow(t *testing.T) {
	hn := newHarness(t)
	const newPassword = "a-new-password-123"
	current, other := hn.mustLogin(t), hn.mustLogin(t)
	_, token := hn.createToken(t, current, "ci")
	put := func(body string, c *http.Cookie) *httptest.ResponseRecorder {
		return hn.do("PUT", apiPath+"/account", body, withCookie(c))
	}
	fmtBody := func(m map[string]string) string { b, _ := json.Marshal(m); return string(b) }

	tests := []struct {
		name       string
		body       string
		wantStatus int
		wantCode   string
	}{
		{"weak new password", fmtBody(map[string]string{"new_password": "short"}), 400, "invalid_input"},
		{"nothing to change", `{}`, 400, "invalid_input"},
		{"unknown field", `{"admin":true}`, 400, "bad_request"},
		{"the old reauthentication field is gone", fmtBody(map[string]string{"current_password": hn.creds.Password, "new_password": newPassword}), 400, "bad_request"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := put(tt.body, current)
			if rec.Code != tt.wantStatus || errorCode(t, rec) != tt.wantCode {
				t.Fatalf("status = %d body %s, want %d %s", rec.Code, rec.Body, tt.wantStatus, tt.wantCode)
			}
		})
	}
	// 被拒绝的修改没有副作用：两个会话、令牌和原密码都还在。
	if rec := hn.do("GET", apiPath+"/account", "", withCookie(other)); rec.Code != 200 {
		t.Fatalf("rejected changes revoked a session: %d", rec.Code)
	}
	if rec := hn.do("GET", apiPath+"/account", "", withBearer(token)); rec.Code != 200 {
		t.Fatalf("rejected changes revoked an API token: %d", rec.Code)
	}

	rec := put(fmtBody(map[string]string{"username": "boss", "new_password": newPassword}), current)
	if rec.Code != 200 {
		t.Fatalf("change status = %d body %s", rec.Code, rec.Body)
	}
	var got accountResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if got.Username != "boss" {
		t.Errorf("response username = %q, want boss", got.Username)
	}

	if rec := hn.do("GET", apiPath+"/account", "", withCookie(current)); rec.Code != 200 {
		t.Errorf("current session after change = %d, want 200", rec.Code)
	}
	if rec := hn.do("GET", apiPath+"/account", "", withCookie(other)); rec.Code != http.StatusUnauthorized {
		t.Errorf("other session after password change = %d, want 401", rec.Code)
	}
	if rec := hn.do("GET", apiPath+"/account", "", withBearer(token)); rec.Code != http.StatusUnauthorized || errorCode(t, rec) != "unauthorized" {
		t.Errorf("API token after password change = %d %s, want 401 unauthorized", rec.Code, rec.Body)
	}
	if list := decodeBody[[]tokenResponse](t, hn.do("GET", apiPath+"/tokens", "", withCookie(current))); len(list) != 0 {
		t.Errorf("token list after password change = %+v, want empty", list)
	}
	if rec := hn.login(t, hn.creds.Password, fromIP("192.0.2.60:1")); rec.Code != http.StatusUnauthorized {
		t.Errorf("login with old password = %d, want 401", rec.Code)
	}
	body, _ := json.Marshal(map[string]string{"username": "boss", "password": newPassword})
	if rec := hn.do("POST", apiPath+"/auth/login", string(body), fromIP("192.0.2.61:1")); rec.Code != 200 {
		t.Errorf("login with new credentials = %d body %s, want 200", rec.Code, rec.Body)
	}
}

func TestNewValidatesConfig(t *testing.T) {
	ok := Config{
		Static:         fstest.MapFS{},
		PanelPath:      "abcdefgh",
		Auth:           &auth.Service{},
		Core:           &fakeCore{},
		CoreVersions:   &fakeVersions{},
		Inbounds:       &fakeInbounds{},
		Outbounds:      &route.Service{},
		RouteRules:     &route.RuleService{},
		SubRules:       &rules.Service{},
		DNS:            &route.DNSService{},
		Users:          &fakeUsers{},
		Traffic:        &fakeTraffic{},
		Connections:    &fakeConns{},
		Health:         &fakeHealth{},
		Diag:           &fakeDiag{},
		Agent:          &fakeAgent{},
		Settings:       &settings.Service{},
		Share:          &fakeShare{},
		Subscriptions:  &fakeSubscriptions{},
		Certs:          &cert.Service{},
		System:         &fakeSystem{},
		PanelHTTPS:     &panelhttps.Service{},
		Restart:        func() {},
		Backup:         &fakeBackup{},
		BackupSchedule: &backup.Scheduler{},
		Notify:         &notify.Service{},
		TgBot:          &tgbot.Service{},
		Logs:           newFakeLogs(),
		PanelUpdate:    &fakePanelUpdate{},
		Turnstile:      &turnstile.Service{},
		Log:            slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	tests := []struct {
		name   string
		mutate func(*Config)
	}{
		{"empty path", func(c *Config) { c.PanelPath = "" }},
		{"too long", func(c *Config) { c.PanelPath = strings.Repeat("a", 65) }},
		{"slash in path", func(c *Config) { c.PanelPath = "abcd/efgh" }},
		{"leading slash", func(c *Config) { c.PanelPath = "/abcdefgh" }},
		{"space", func(c *Config) { c.PanelPath = "abcd efgh" }},
		{"taken by subscriptions", func(c *Config) { c.PanelPath = "sub" }},
		{"missing auth", func(c *Config) { c.Auth = nil }},
		{"missing core", func(c *Config) { c.Core = nil }},
		{"missing core versions", func(c *Config) { c.CoreVersions = nil }},
		{"missing inbounds", func(c *Config) { c.Inbounds = nil }},
		{"missing outbounds", func(c *Config) { c.Outbounds = nil }},
		{"missing route rules", func(c *Config) { c.RouteRules = nil }},
		{"missing subscription rules", func(c *Config) { c.SubRules = nil }},
		{"missing DNS", func(c *Config) { c.DNS = nil }},
		{"missing users", func(c *Config) { c.Users = nil }},
		{"missing traffic", func(c *Config) { c.Traffic = nil }},
		{"missing connections", func(c *Config) { c.Connections = nil }},
		{"missing health", func(c *Config) { c.Health = nil }},
		{"missing settings", func(c *Config) { c.Settings = nil }},
		{"missing share", func(c *Config) { c.Share = nil }},
		{"missing subscriptions", func(c *Config) { c.Subscriptions = nil }},
		{"missing certs", func(c *Config) { c.Certs = nil }},
		{"missing system", func(c *Config) { c.System = nil }},
		{"missing panel HTTPS", func(c *Config) { c.PanelHTTPS = nil }},
		{"missing restart", func(c *Config) { c.Restart = nil }},
		{"missing backup", func(c *Config) { c.Backup = nil }},
		{"missing backup schedule", func(c *Config) { c.BackupSchedule = nil }},
		{"missing notify", func(c *Config) { c.Notify = nil }},
		{"missing tgbot", func(c *Config) { c.TgBot = nil }},
		{"missing logs", func(c *Config) { c.Logs = nil }},
		{"missing panel update", func(c *Config) { c.PanelUpdate = nil }},
		{"missing turnstile", func(c *Config) { c.Turnstile = nil }},
	}
	if _, err := New(ok); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := ok
			tt.mutate(&cfg)
			if _, err := New(cfg); err == nil {
				t.Fatal("New accepted an invalid config")
			}
		})
	}
}

// 账号还是默认凭据时，面板只放行读账号、改账号与登出，其余一律 403（令牌也一样）；改掉之后全部恢复。
func TestDefaultCredentialsGateEverything(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	_, token := hn.createToken(t, cookie, "ci")
	if err := store.NewAdmins(hn.db).SetMustChange(context.Background(), true); err != nil {
		t.Fatal(err)
	}

	// 令牌只试令牌本来就能用的端点（其余先被 session_required 拦下）。
	for path, opts := range map[string][]func(*http.Request){
		"/core": {withCookie(cookie), withBearer(token)}, "/inbounds": {withCookie(cookie), withBearer(token)},
		"/subscription-rules": {withCookie(cookie), withBearer(token)},
		"/users":              {withCookie(cookie)}, "/settings": {withCookie(cookie)}, "/tokens": {withCookie(cookie)},
	} {
		for _, opt := range opts {
			rec := hn.do("GET", apiPath+path, "", opt)
			if rec.Code != http.StatusForbidden || errorCode(t, rec) != "credentials_change_required" {
				t.Errorf("GET %s = %d %s; want 403 credentials_change_required", path, rec.Code, rec.Body)
			}
		}
	}
	rec := hn.do("GET", apiPath+"/account", "", withCookie(cookie))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"must_change":true`) {
		t.Fatalf("GET /account = %d %s; want 200 with must_change", rec.Code, rec.Body)
	}
	// 只换密码不行，两样一起换才解除。
	if rec := hn.do("PUT", apiPath+"/account", `{"new_password":"a-new-password-123"}`, withCookie(cookie)); rec.Code != 400 {
		t.Fatalf("password only = %d %s; want 400", rec.Code, rec.Body)
	}
	if rec := hn.do("PUT", apiPath+"/account", `{"username":"boss","new_password":"a-new-password-123"}`, withCookie(cookie)); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"must_change":false`) {
		t.Fatalf("change = %d %s; want 200", rec.Code, rec.Body)
	}
	if rec := hn.do("GET", apiPath+"/core", "", withCookie(cookie)); rec.Code != 200 {
		t.Errorf("after the change GET /core = %d %s; want 200", rec.Code, rec.Body)
	}
}
