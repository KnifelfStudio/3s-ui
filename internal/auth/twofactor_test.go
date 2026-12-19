package auth_test

import (
	"context"
	"errors"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/auth"
)

const step = 30 * time.Second // 一个 TOTP 时间步

// code 是当前（假）时间的验证码。
func (e *env) code(secret string) string { return auth.TOTPCodeAt(secret, e.clock.Now()) }

// enableTwoFactor 走完"生成密钥 → 用验证码确认"，返回密钥。确认用掉了当前这一步，
// 所以随后把时钟推进一步，让测试接下来拿到的验证码是新的。
func (e *env) enableTwoFactor(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	setup, err := e.svc.SetupTwoFactor(ctx)
	if err != nil {
		t.Fatalf("SetupTwoFactor: %v", err)
	}
	if err := e.svc.ConfirmTwoFactor(ctx, e.code(setup.Secret)); err != nil {
		t.Fatalf("ConfirmTwoFactor: %v", err)
	}
	e.clock.Advance(step)
	return setup.Secret
}

func (e *env) sessionCount(t *testing.T) int {
	t.Helper()
	var n int
	if err := e.db.QueryRowContext(context.Background(), "SELECT COUNT(*) FROM sessions").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (e *env) twoFactorEnabled(t *testing.T) bool {
	t.Helper()
	on, err := e.svc.TwoFactorEnabled(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return on
}

func (e *env) loginAt(ip netip.Addr, password, code string) error {
	_, err := e.svc.Login(context.Background(), ip, e.creds.Username, password, code)
	return err
}

// 开启是两步：生成密钥只是"待确认"，必须用验证码确认之后才生效；其间登录完全不变。
func TestEnableTwoFactorLifecycle(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)

	if e.twoFactorEnabled(t) {
		t.Fatal("two-factor is on for a fresh admin")
	}
	var in *auth.InputError
	if err := e.svc.ConfirmTwoFactor(ctx, "123456"); !errors.As(err, &in) {
		t.Errorf("Confirm without a pending setup = %v, want InputError", err)
	}

	setup, err := e.svc.SetupTwoFactor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(setup.URI)
	if err != nil || u.Scheme != "otpauth" || u.Query().Get("secret") != setup.Secret ||
		u.Query().Get("issuer") != "CantaBox" || !strings.Contains(u.Path, e.creds.Username) {
		t.Errorf("setup URI %q (err %v) does not describe issuer CantaBox, account %q and the secret", setup.URI, err, e.creds.Username)
	}

	// 待确认：不算开启，登录不要验证码。
	if e.twoFactorEnabled(t) {
		t.Error("a pending setup already counts as enabled")
	}
	e.login(t)

	// 验证码不对：仍然没有开启。
	if err := e.svc.ConfirmTwoFactor(ctx, "000000"); !errors.Is(err, auth.ErrInvalidCode) {
		t.Fatalf("Confirm with a wrong code = %v, want ErrInvalidCode", err)
	}
	if e.twoFactorEnabled(t) {
		t.Fatal("a wrong confirmation code enabled two-factor")
	}
	e.login(t)

	// 重新生成会换密钥：旧密钥（可能已经扫进了某个 App）的验证码不再能确认。
	again, err := e.svc.SetupTwoFactor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if again.Secret == setup.Secret {
		t.Fatal("a second setup reused the secret")
	}
	if err := e.svc.ConfirmTwoFactor(ctx, e.code(setup.Secret)); !errors.Is(err, auth.ErrInvalidCode) {
		t.Fatalf("Confirm with the superseded secret's code = %v, want ErrInvalidCode", err)
	}
	if err := e.svc.ConfirmTwoFactor(ctx, e.code(again.Secret)); err != nil {
		t.Fatalf("Confirm with the current secret: %v", err)
	}
	if !e.twoFactorEnabled(t) {
		t.Fatal("two-factor is still off after a correct confirmation")
	}

	// 开启之后：不能悄悄换密钥，也不能重复确认。
	if _, err := e.svc.SetupTwoFactor(ctx); !errors.As(err, &in) {
		t.Errorf("Setup while enabled = %v, want InputError", err)
	}
	if err := e.svc.ConfirmTwoFactor(ctx, e.code(again.Secret)); !errors.As(err, &in) {
		t.Errorf("Confirm while enabled = %v, want InputError", err)
	}

	// 确认用掉的验证码不能马上拿去登录；下一步的可以。
	if err := e.loginAt(testIP, e.creds.Password, e.code(again.Secret)); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Errorf("login with the code that confirmed the setup = %v, want ErrInvalidCredentials", err)
	}
	e.clock.Advance(step)
	if err := e.loginAt(testIP, e.creds.Password, e.code(again.Secret)); err != nil {
		t.Errorf("login with a fresh code: %v", err)
	}
}

// 登录矩阵：2FA 开启时 密码/验证码 的各种组合。失败一律不建会话；
// 密码不对时不能因为"没带验证码"而露出 totp_required。
func TestLoginWithTwoFactor(t *testing.T) {
	e := newEnv(t)
	secret := e.enableTwoFactor(t)

	type tc struct {
		name     string
		username string // 空表示用真实用户名
		password string // 空表示用真实密码
		code     func() string
		wantErr  error
	}
	right := func() string { return e.code(secret) }
	tests := []tc{
		{name: "right password and code", code: right},
		{name: "right password, code with a space like the app shows it", code: func() string { c := right(); return c[:3] + " " + c[3:] }},
		{name: "right password, code from the previous step", code: func() string { return auth.TOTPCodeAt(secret, e.clock.Now().Add(-step)) }},
		{name: "right password, no code", code: func() string { return "" }, wantErr: auth.ErrTOTPRequired},
		{name: "right password, blank code", code: func() string { return "  " }, wantErr: auth.ErrTOTPRequired},
		{name: "right password, wrong code", code: func() string { return "000000" }, wantErr: auth.ErrInvalidCredentials},
		{name: "right password, code from two steps ago", code: func() string { return auth.TOTPCodeAt(secret, e.clock.Now().Add(-2*step)) }, wantErr: auth.ErrInvalidCredentials},
		{name: "right password, garbage code", code: func() string { return "abcdef" }, wantErr: auth.ErrInvalidCredentials},
		{name: "wrong password, right code", password: "nope", code: right, wantErr: auth.ErrInvalidCredentials},
		{name: "wrong password, no code", password: "nope", code: func() string { return "" }, wantErr: auth.ErrInvalidCredentials},
		{name: "wrong password, wrong code", password: "nope", code: func() string { return "000000" }, wantErr: auth.ErrInvalidCredentials},
		{name: "wrong username, right password and code", username: "root", code: right, wantErr: auth.ErrInvalidCredentials},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e.clock.Advance(2 * step) // 每个用例一个全新的时间步，互不占用对方的验证码
			ip := netip.AddrFrom4([4]byte{203, 0, 113, byte(10 + i)})
			username, password := e.creds.Username, e.creds.Password
			if tt.username != "" {
				username = tt.username
			}
			if tt.password != "" {
				password = tt.password
			}

			before := e.sessionCount(t)
			issued, err := e.svc.Login(context.Background(), ip, username, password, tt.code())
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Login = %v, want %v", err, tt.wantErr)
			}
			wantSessions, wantToken := before, false
			if tt.wantErr == nil {
				wantSessions, wantToken = before+1, true
			}
			if got := e.sessionCount(t); got != wantSessions {
				t.Errorf("sessions = %d, want %d (a failed login must not leave a session)", got, wantSessions)
			}
			if (issued.Token != "") != wantToken {
				t.Errorf("token issued = %v, want %v", issued.Token != "", wantToken)
			}
		})
	}
}

// 2FA 关闭时多带的验证码被忽略：不能让它变成另一条失败路径。
func TestLoginIgnoresCodeWhenTwoFactorIsOff(t *testing.T) {
	e := newEnv(t)
	for _, code := range []string{"", "123456", "garbage"} {
		if err := e.loginAt(testIP, e.creds.Password, code); err != nil {
			t.Errorf("code %q with two-factor off: %v", code, err)
		}
	}
}

// 验证码重放：用过的时间步（以及更早的步）即使仍在偏差窗口内也不能再用。
func TestLoginRejectsReplayedCode(t *testing.T) {
	e := newEnv(t)
	secret := e.enableTwoFactor(t)
	ip := func(n byte) netip.Addr { return netip.AddrFrom4([4]byte{203, 0, 113, n}) }

	first := e.code(secret)
	if err := e.loginAt(ip(1), e.creds.Password, first); err != nil {
		t.Fatalf("first use: %v", err)
	}
	// 同一个验证码，换个来源 IP（不是限速在挡）：被拒。
	if err := e.loginAt(ip(2), e.creds.Password, first); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("replay = %v, want ErrInvalidCredentials", err)
	}

	// 往后一步：新验证码可用；回头再用上一步的（窗口内）仍被拒。
	e.clock.Advance(step)
	if err := e.loginAt(ip(3), e.creds.Password, e.code(secret)); err != nil {
		t.Fatalf("next step: %v", err)
	}
	if err := e.loginAt(ip(4), e.creds.Password, first); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("older step after a newer one was used = %v, want ErrInvalidCredentials", err)
	}

	// 提前用下一步的验证码（偏差窗口允许）之后，当前步的就算"更早"，同样被拒。
	ahead := auth.TOTPCodeAt(secret, e.clock.Now().Add(step))
	if err := e.loginAt(ip(5), e.creds.Password, ahead); err != nil {
		t.Fatalf("code from the next step: %v", err)
	}
	if err := e.loginAt(ip(6), e.creds.Password, e.code(secret)); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("current step after the next one was used = %v, want ErrInvalidCredentials", err)
	}
}

// 同一个验证码同时发来多次：占用时间步是原子的，只有一次能登录成功。
func TestConcurrentLoginsWithOneCode(t *testing.T) {
	e := newEnv(t)
	secret := e.enableTwoFactor(t)
	code := e.code(secret)

	const n = 8
	var (
		wg        sync.WaitGroup
		mu        sync.Mutex
		successes int
	)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ip := netip.AddrFrom4([4]byte{198, 51, 100, byte(20 + i)}) // 各用各的来源，不让限速成为变量
			err := e.loginAt(ip, e.creds.Password, code)
			if err != nil && !errors.Is(err, auth.ErrInvalidCredentials) {
				t.Errorf("Login: %v", err)
			}
			if err == nil {
				mu.Lock()
				successes++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if successes != 1 {
		t.Fatalf("%d concurrent logins with the same code succeeded, want exactly 1", successes)
	}
}

// 两步验证的失败与密码失败共用同一个限速桶，而且"没带验证码"也算一次尝试、不清零：
// 否则攻击者交替发"无验证码"请求就能无限次猜验证码。
func TestTwoFactorLoginAccounting(t *testing.T) {
	rateLimited := func(t *testing.T, err error) {
		t.Helper()
		var rl *auth.RateLimitedError
		if !errors.As(err, &rl) {
			t.Fatalf("error = %v, want RateLimitedError", err)
		}
	}

	tests := []struct {
		name string
		// attempts 是 MaxFailures(3) 次不成功的尝试；随后再用完全正确的凭据登录，应被封。
		attempts []string // "none"=无验证码，"wrong"=错误验证码
	}{
		{"wrong codes", []string{"wrong", "wrong", "wrong"}},
		{"missing codes", []string{"none", "none", "none"}},
		{"alternating missing and wrong must not reset the counter", []string{"none", "wrong", "none"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			secret := e.enableTwoFactor(t)
			for i, a := range tt.attempts {
				code, want := "000000", error(auth.ErrInvalidCredentials)
				if a == "none" {
					code, want = "", auth.ErrTOTPRequired
				}
				if err := e.loginAt(testIP, e.creds.Password, code); !errors.Is(err, want) {
					t.Fatalf("attempt %d (%s) = %v, want %v", i+1, a, err, want)
				}
			}
			rateLimited(t, e.loginAt(testIP, e.creds.Password, e.code(secret)))
		})
	}

	t.Run("a full success resets the counter", func(t *testing.T) {
		e := newEnv(t)
		secret := e.enableTwoFactor(t)
		for range 2 {
			_ = e.loginAt(testIP, e.creds.Password, "000000")
		}
		if err := e.loginAt(testIP, e.creds.Password, e.code(secret)); err != nil {
			t.Fatal(err)
		}
		for i := range 3 { // 又有完整的 3 次机会
			if err := e.loginAt(testIP, e.creds.Password, "000000"); !errors.Is(err, auth.ErrInvalidCredentials) {
				t.Fatalf("attempt %d after the reset = %v, want ErrInvalidCredentials", i+1, err)
			}
		}
	})

	t.Run("the usual two-request login leaves room for typos", func(t *testing.T) {
		e := newEnv(t)
		secret := e.enableTwoFactor(t)
		if err := e.loginAt(testIP, e.creds.Password, ""); !errors.Is(err, auth.ErrTOTPRequired) {
			t.Fatal(err)
		}
		if err := e.loginAt(testIP, e.creds.Password, e.code(secret)); err != nil {
			t.Fatalf("second request of a normal login: %v", err)
		}
	})
}

func TestDisableTwoFactor(t *testing.T) {
	ctx := context.Background()

	t.Run("not enabled", func(t *testing.T) {
		e := newEnv(t)
		var in *auth.InputError
		if err := e.svc.DisableTwoFactor(ctx); !errors.As(err, &in) {
			t.Fatalf("error = %v, want InputError", err)
		}
	})

	t.Run("switches it off and clears the stored secret", func(t *testing.T) {
		e := newEnv(t)
		secret := e.enableTwoFactor(t)
		if err := e.svc.DisableTwoFactor(ctx); err != nil {
			t.Fatalf("DisableTwoFactor: %v", err)
		}
		if e.twoFactorEnabled(t) {
			t.Fatal("still enabled after a successful disable")
		}
		// 之后登录不要验证码，库里的密钥和步计数一并清掉。
		e.login(t)
		var (
			stored  string
			enabled int
			last    int64
		)
		if err := e.db.QueryRowContext(ctx, "SELECT totp_secret, totp_enabled, totp_last_step FROM admin").Scan(&stored, &enabled, &last); err != nil {
			t.Fatal(err)
		}
		if stored != "" || enabled != 0 || last != 0 {
			t.Errorf("admin row after disable: secret %q enabled %d last_step %d, want it all cleared", stored, enabled, last)
		}

		// 可以重新开启，用的是全新的密钥。
		if again := e.enableTwoFactor(t); again == secret {
			t.Error("re-enabling reused the old secret")
		}
	})
}

// 靠 Principal.SessionID 工作的操作，遇到 API Token（或零值）身份要拒绝，而不是拿空 ID 去踢掉所有会话。
func TestSessionOnlyOperationsRefuseOtherPrincipals(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.login(t)

	for name, p := range map[string]auth.Principal{
		"token":     {Kind: auth.KindToken, TokenID: 1},
		"zero":      {},
		"forged id": {SessionID: "x"}, // 没有 Kind：不是一个鉴权过的身份
	} {
		if _, err := e.svc.ChangeCredentials(ctx, p, auth.CredentialChange{NewPassword: "a-brand-new-password"}); !errors.Is(err, auth.ErrSessionRequired) {
			t.Errorf("%s: ChangeCredentials = %v, want ErrSessionRequired", name, err)
		}
		if err := e.svc.Logout(ctx, p); !errors.Is(err, auth.ErrSessionRequired) {
			t.Errorf("%s: Logout = %v, want ErrSessionRequired", name, err)
		}
	}
	if n := e.sessionCount(t); n != 1 {
		t.Errorf("sessions = %d, want the existing one untouched", n)
	}
	e.login(t) // 密码也没被改
}

// reset-admin：丢了验证器的恢复路径。关掉 2FA（含待确认的），并撤销全部 API Token
// （它同样是"怀疑被入侵"时的收尾，令牌不能躲过它）。
func TestResetAdminDisablesTwoFactorAndRevokesTokens(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	issued, other := e.createToken(t, "ci"), e.createToken(t, "")
	e.enableTwoFactor(t)

	fresh, err := e.svc.ResetAdmin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !fresh.TwoFactorDisabled {
		t.Error("ResetAdmin did not report that it disabled two-factor")
	}
	if fresh.TokensRevoked != 2 {
		t.Errorf("TokensRevoked = %d, want 2", fresh.TokensRevoked)
	}
	if e.twoFactorEnabled(t) {
		t.Error("two-factor still enabled after reset")
	}
	if _, err := e.svc.Login(ctx, testIP, fresh.Username, fresh.Password, ""); err != nil {
		t.Errorf("login with the new password and no code: %v", err)
	}
	for _, tok := range []auth.IssuedToken{issued, other} {
		if _, err := e.svc.AuthenticateToken(ctx, tok.Token); !errors.Is(err, auth.ErrUnauthenticated) {
			t.Errorf("token %d after reset = %v, want ErrUnauthenticated", tok.ID, err)
		}
	}

	// 没开 2FA 时不报告；待确认的密钥也被清掉。
	if _, err := e.svc.SetupTwoFactor(ctx); err != nil { // 重置换了密码
		t.Fatal(err)
	}
	again, err := e.svc.ResetAdmin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if again.TwoFactorDisabled {
		t.Error("ResetAdmin reported disabling two-factor that was not on")
	}
	var stored string
	if err := e.db.QueryRowContext(ctx, "SELECT totp_secret FROM admin").Scan(&stored); err != nil || stored != "" {
		t.Errorf("pending secret after reset = %q (err %v), want cleared", stored, err)
	}
}
