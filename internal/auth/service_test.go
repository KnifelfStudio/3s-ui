package auth_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/auth"
	"github.com/KnifelfStudio/cantabox/internal/store"
)

type clock struct{ t time.Time }

func (c *clock) Now() time.Time          { return c.t }
func (c *clock) Advance(d time.Duration) { c.t = c.t.Add(d) }

var testIP = netip.MustParseAddr("203.0.113.9")

// env 是一个跑在真实 SQLite（t.TempDir）上的 auth.Service，管理员已创建。
type env struct {
	svc      *auth.Service
	db       *store.DB
	sessions *store.Sessions
	hooks    *hookSessions // Service 看到的会话仓库；测试用它在 Create 前后插入动作
	tx       *flakyTx      // Service 用的事务；测试用它模拟事务内的写入失败
	tokens   *spyTokens    // Service 用的令牌仓库；测试用它数 Touch 次数、模拟 Touch 失败
	clock    *clock
	creds    auth.Credentials
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Init(ctx); err != nil {
		t.Fatalf("Init: %v", err)
	}

	clk := &clock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	limiter := auth.NewLimiter(auth.LimiterConfig{MaxFailures: 3, Lockout: 10 * time.Minute, Now: clk.Now})
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	hooks := &hookSessions{SessionStore: store.NewSessions(db)}
	tx := &flakyTx{TxRunner: store.NewAuthTx(db)}
	tokens := &spyTokens{TokenStore: store.NewTokens(db)}
	e := &env{
		svc:      auth.NewService(store.NewAdmins(db), hooks, tokens, tx, limiter, log, clk.Now),
		db:       db,
		sessions: store.NewSessions(db),
		hooks:    hooks,
		tx:       tx,
		tokens:   tokens,
		clock:    clk,
	}
	creds, err := e.svc.EnsureAdmin(ctx)
	if err != nil || creds == nil {
		t.Fatalf("EnsureAdmin = %v, %v", creds, err)
	}
	e.creds = *creds
	// 新建的账号要先改掉默认凭据（有专门的测试）；其余测试关心的是别的，先解除。
	if err := store.NewAdmins(db).SetMustChange(ctx, false); err != nil {
		t.Fatalf("SetMustChange: %v", err)
	}
	return e
}

// principal 登录并返回这个会话对应的身份。
func (e *env) principal(t *testing.T) auth.Principal {
	t.Helper()
	p, err := e.svc.Authenticate(context.Background(), e.login(t).Token)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func (e *env) login(t *testing.T) auth.Issued {
	t.Helper()
	issued, err := e.svc.Login(context.Background(), testIP, e.creds.Username, e.creds.Password, "")
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	return issued
}

func (e *env) expiresAt(t *testing.T, sessionID string) time.Time {
	t.Helper()
	s, ok, err := e.sessions.Get(context.Background(), sessionID)
	if err != nil || !ok {
		t.Fatalf("session %.8s: ok=%v err=%v", sessionID, ok, err)
	}
	return s.ExpiresAt
}

func TestEnsureAdmin(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)

	if e.creds.Username != auth.DefaultUsername {
		t.Errorf("initial username = %q, want %q", e.creds.Username, auth.DefaultUsername)
	}
	if e.creds.Password != auth.DefaultPassword {
		t.Errorf("initial password = %q, want %q", e.creds.Password, auth.DefaultPassword)
	}
	// 重启（再次 EnsureAdmin）不能覆盖已有管理员，也不再产生明文凭据。
	again, err := e.svc.EnsureAdmin(ctx)
	if err != nil || again != nil {
		t.Fatalf("second EnsureAdmin = %v, %v; want nil, nil", again, err)
	}
	e.login(t) // 原密码仍然有效
}

func TestLogin(t *testing.T) {
	e := newEnv(t)
	tests := []struct {
		name     string
		username string
		password string
		wantErr  error
	}{
		{"right credentials", e.creds.Username, e.creds.Password, nil},
		{"wrong password", e.creds.Username, "nope", auth.ErrInvalidCredentials},
		{"wrong username", "root", e.creds.Password, auth.ErrInvalidCredentials},
		{"both wrong", "root", "nope", auth.ErrInvalidCredentials},
		{"empty", "", "", auth.ErrInvalidCredentials},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// 每个用例一个来源 IP，免得失败次数累计起来触发限速。
			ip := netip.AddrFrom4([4]byte{203, 0, 113, byte(100 + i)})
			issued, err := e.svc.Login(context.Background(), ip, tt.username, tt.password, "")
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Login error = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr == nil && issued.Token == "" {
				t.Error("successful login returned no token")
			}
			if tt.wantErr != nil && issued.Token != "" {
				t.Error("failed login returned a token")
			}
		})
	}
}

// 密码哈希的并发名额用完时直接 429，不排队；名额释放后恢复。
func TestLoginRejectsWhenHashSlotsAreBusy(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	release := auth.FillHashSlots(e.svc)
	_, err := e.svc.Login(ctx, testIP, e.creds.Username, e.creds.Password, "")
	var rl *auth.RateLimitedError
	if !errors.As(err, &rl) {
		t.Fatalf("login with busy slots = %v, want RateLimitedError", err)
	}
	release()
	if _, err := e.svc.Login(ctx, netip.MustParseAddr("198.51.100.9"), e.creds.Username, e.creds.Password, ""); err != nil {
		t.Errorf("login after the slots were released: %v", err)
	}
}

func TestLoginRateLimit(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)

	// MaxFailures = 3：三次错误都是 ErrInvalidCredentials，第四次起 429（即便密码对）。
	for i := 1; i <= 3; i++ {
		if _, err := e.svc.Login(ctx, testIP, e.creds.Username, "wrong", ""); !errors.Is(err, auth.ErrInvalidCredentials) {
			t.Fatalf("attempt %d: %v, want ErrInvalidCredentials", i, err)
		}
	}
	_, err := e.svc.Login(ctx, testIP, e.creds.Username, e.creds.Password, "")
	var rl *auth.RateLimitedError
	if !errors.As(err, &rl) || rl.RetryAfter != 10*time.Minute {
		t.Fatalf("attempt 4 error = %v, want RateLimitedError{10m}", err)
	}

	// 其他来源不受影响。
	if _, err := e.svc.Login(ctx, netip.MustParseAddr("198.51.100.7"), e.creds.Username, e.creds.Password, ""); err != nil {
		t.Errorf("other IP: %v", err)
	}
	// 封禁到期后恢复，且成功登录清零计数。
	e.clock.Advance(10 * time.Minute)
	e.login(t)
	for i := 1; i <= 3; i++ {
		if _, err := e.svc.Login(ctx, testIP, e.creds.Username, "wrong", ""); !errors.Is(err, auth.ErrInvalidCredentials) {
			t.Fatalf("after success, attempt %d: %v; counter was not reset", i, err)
		}
	}
}

func TestSessionLifecycle(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	issued := e.login(t)

	// 库里只有令牌的哈希，没有令牌本身。
	p, err := e.svc.Authenticate(ctx, issued.Token)
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	if p.SessionID == "" || strings.Contains(p.SessionID, issued.Token) || p.SessionID == issued.Token {
		t.Errorf("session id %q is not a hash of the token", p.SessionID)
	}
	if _, ok, _ := e.sessions.Get(ctx, issued.Token); ok {
		t.Error("session is stored under the raw token")
	}

	// 无效令牌。
	for _, bad := range []string{"", "garbage", issued.Token + "x"} {
		if _, err := e.svc.Authenticate(ctx, bad); !errors.Is(err, auth.ErrUnauthenticated) {
			t.Errorf("Authenticate(%q) = %v, want ErrUnauthenticated", bad, err)
		}
	}

	// 登出后立即失效。
	if err := e.svc.Logout(ctx, p); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if _, err := e.svc.Authenticate(ctx, issued.Token); !errors.Is(err, auth.ErrUnauthenticated) {
		t.Fatalf("after logout: %v, want ErrUnauthenticated", err)
	}
}

func TestSessionExpiry(t *testing.T) {
	ctx := context.Background()
	const hour = time.Hour

	t.Run("idle timeout", func(t *testing.T) {
		e := newEnv(t)
		issued := e.login(t)
		e.clock.Advance(24*hour - time.Second)
		if _, err := e.svc.Authenticate(ctx, issued.Token); err != nil {
			t.Fatalf("just before the idle timeout: %v", err)
		}
		// 上一次使用把期限顺延了，所以从那时起再过 24h 才过期。
		e.clock.Advance(24*hour - time.Second)
		if _, err := e.svc.Authenticate(ctx, issued.Token); err != nil {
			t.Fatalf("activity should keep the session alive: %v", err)
		}
		e.clock.Advance(24 * hour)
		if _, err := e.svc.Authenticate(ctx, issued.Token); !errors.Is(err, auth.ErrUnauthenticated) {
			t.Fatalf("after idling for 24h: %v, want ErrUnauthenticated", err)
		}
	})

	t.Run("absolute lifetime caps continuous use", func(t *testing.T) {
		e := newEnv(t)
		issued := e.login(t)
		login := e.clock.Now()
		for e.clock.Now().Before(login.Add(7 * 24 * hour)) {
			e.clock.Advance(20 * hour)
			_, err := e.svc.Authenticate(ctx, issued.Token)
			if e.clock.Now().Before(login.Add(7 * 24 * hour)) {
				if err != nil {
					t.Fatalf("at +%v: %v, want valid", e.clock.Now().Sub(login), err)
				}
			} else if !errors.Is(err, auth.ErrUnauthenticated) {
				t.Fatalf("at +%v: %v, want expired despite constant use", e.clock.Now().Sub(login), err)
			}
		}
	})

	t.Run("expiry is only extended after half the idle window", func(t *testing.T) {
		e := newEnv(t)
		issued := e.login(t)
		p, _ := e.svc.Authenticate(ctx, issued.Token)
		first := e.expiresAt(t, p.SessionID)

		e.clock.Advance(time.Hour) // 不到一半：不写库
		e.svc.Authenticate(ctx, issued.Token)
		if got := e.expiresAt(t, p.SessionID); !got.Equal(first) {
			t.Errorf("expiry moved after 1h (%v -> %v); want it left alone", first, got)
		}
		e.clock.Advance(12 * hour) // 超过一半：顺延
		e.svc.Authenticate(ctx, issued.Token)
		if got := e.expiresAt(t, p.SessionID); !got.After(first) {
			t.Errorf("expiry did not move after 13h: %v", got)
		}
	})

	t.Run("expired rows are cleaned on login", func(t *testing.T) {
		e := newEnv(t)
		old := e.login(t)
		p, _ := e.svc.Authenticate(ctx, old.Token)
		e.clock.Advance(48 * hour)
		e.login(t)
		if _, ok, _ := e.sessions.Get(ctx, p.SessionID); ok {
			t.Error("expired session row survived a later login")
		}
	})
}

func TestChangeCredentials(t *testing.T) {
	ctx := context.Background()
	const newPassword = "a-brand-new-password"

	tests := []struct {
		name    string
		change  auth.CredentialChange
		wantMsg string // *InputError 且包含该文字
	}{
		{"nothing to change", auth.CredentialChange{}, "nothing to change"},
		{"password too short", auth.CredentialChange{NewPassword: "short"}, "password must be"},
		{"username too long", auth.CredentialChange{NewUsername: strings.Repeat("a", 65)}, "username must be"},
		{"whitespace-only username counts as unchanged", auth.CredentialChange{NewUsername: "   "}, "nothing to change"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			p, _ := e.svc.Authenticate(ctx, e.login(t).Token)
			_, err := e.svc.ChangeCredentials(ctx, p, tt.change)
			var in *auth.InputError
			if !errors.As(err, &in) || !strings.Contains(in.Msg, tt.wantMsg) {
				t.Fatalf("error = %v, want InputError containing %q", err, tt.wantMsg)
			}
			// 被拒绝的修改不能有任何副作用。
			e.login(t)
		})
	}

	t.Run("username only keeps password, sessions and API tokens", func(t *testing.T) {
		e := newEnv(t)
		current := e.login(t)
		other := e.login(t)
		tok := e.createToken(t, "ci")
		p, _ := e.svc.Authenticate(ctx, current.Token)

		got, err := e.svc.ChangeCredentials(ctx, p, auth.CredentialChange{NewUsername: "  boss  "})
		if err != nil || got != "boss" {
			t.Fatalf("ChangeCredentials = %q, %v; want boss, nil", got, err)
		}
		if name, _ := e.svc.Username(ctx); name != "boss" {
			t.Errorf("Username = %q, want boss", name)
		}
		if _, err := e.svc.Authenticate(ctx, other.Token); err != nil {
			t.Errorf("renaming must not revoke other sessions: %v", err)
		}
		if _, err := e.svc.AuthenticateToken(ctx, tok.Token); err != nil {
			t.Errorf("renaming must not revoke API tokens: %v", err)
		}
		if _, err := e.svc.Login(ctx, testIP, "boss", e.creds.Password, ""); err != nil {
			t.Errorf("login with new username: %v", err)
		}
	})

	t.Run("password change revokes other sessions but not the current one", func(t *testing.T) {
		e := newEnv(t)
		current := e.login(t)
		other := e.login(t)
		p, _ := e.svc.Authenticate(ctx, current.Token)

		if _, err := e.svc.ChangeCredentials(ctx, p, auth.CredentialChange{NewPassword: newPassword}); err != nil {
			t.Fatalf("ChangeCredentials: %v", err)
		}
		if _, err := e.svc.Authenticate(ctx, current.Token); err != nil {
			t.Errorf("current session was revoked: %v", err)
		}
		if _, err := e.svc.Authenticate(ctx, other.Token); !errors.Is(err, auth.ErrUnauthenticated) {
			t.Errorf("other session after password change: %v, want ErrUnauthenticated", err)
		}
		if _, err := e.svc.Login(ctx, testIP, e.creds.Username, e.creds.Password, ""); !errors.Is(err, auth.ErrInvalidCredentials) {
			t.Errorf("old password still works: %v", err)
		}
		if _, err := e.svc.Login(ctx, testIP, e.creds.Username, newPassword, ""); err != nil {
			t.Errorf("new password rejected: %v", err)
		}
	})

	// API Token 是"拿到会话的人可以留下的后门"：改密码是怀疑泄露时的补救，必须连它们一起清掉，
	// 而管理员自己的当前会话保留（否则他改完密码还得重新登录）。
	t.Run("password change revokes every API token and keeps the current session", func(t *testing.T) {
		e := newEnv(t)
		current := e.login(t)
		p, _ := e.svc.Authenticate(ctx, current.Token)
		toks := []auth.IssuedToken{e.createToken(t, "a"), e.createToken(t, "b"), e.createToken(t, "")}

		if _, err := e.svc.ChangeCredentials(ctx, p, auth.CredentialChange{NewPassword: newPassword}); err != nil {
			t.Fatalf("ChangeCredentials: %v", err)
		}
		for i, tok := range toks {
			if _, err := e.svc.AuthenticateToken(ctx, tok.Token); !errors.Is(err, auth.ErrUnauthenticated) {
				t.Errorf("token #%d after password change = %v, want ErrUnauthenticated", i+1, err)
			}
		}
		if list, err := e.svc.ListTokens(ctx); err != nil || len(list) != 0 {
			t.Errorf("ListTokens = %v, %v; want an empty list", list, err)
		}
		if _, err := e.svc.Authenticate(ctx, current.Token); err != nil {
			t.Errorf("the session that changed the password was revoked: %v", err)
		}
		// 之后可以照常再创建令牌（撤销的是已有的，不是这个能力）。
		if _, err := e.svc.CreateToken(ctx, "fresh"); err != nil {
			t.Errorf("CreateToken after the change: %v", err)
		}
	})
}

func TestResetAdmin(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	issued := e.login(t)
	p, _ := e.svc.Authenticate(ctx, issued.Token)
	if _, err := e.svc.ChangeCredentials(ctx, p, auth.CredentialChange{NewUsername: "boss", NewPassword: "changed-password"}); err != nil {
		t.Fatal(err)
	}

	fresh, err := e.svc.ResetAdmin(ctx)
	if err != nil {
		t.Fatalf("ResetAdmin: %v", err)
	}
	if fresh.Username != "boss" {
		t.Errorf("reset changed the username to %q, want boss", fresh.Username)
	}
	if fresh.Password != auth.DefaultPassword {
		t.Errorf("reset password = %q, want %q", fresh.Password, auth.DefaultPassword)
	}
	if _, err := e.svc.Authenticate(ctx, issued.Token); !errors.Is(err, auth.ErrUnauthenticated) {
		t.Errorf("session survived reset: %v", err)
	}
	if fresh.TokensRevoked != 0 {
		t.Errorf("TokensRevoked = %d with no tokens, want 0", fresh.TokensRevoked)
	}
	if _, err := e.svc.Login(ctx, testIP, "boss", "changed-password", ""); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Errorf("old password still works after reset: %v", err)
	}
	if _, err := e.svc.Login(ctx, testIP, "boss", fresh.Password, ""); err != nil {
		t.Errorf("new password rejected: %v", err)
	}
}

func TestCredentialsNeverLogPassword(t *testing.T) {
	var buf strings.Builder
	log := slog.New(slog.NewTextHandler(&buf, nil))
	log.Info("oops", "creds", auth.Credentials{Username: "admin", Password: "hunter2hunter2"})
	if strings.Contains(buf.String(), "hunter2") {
		t.Fatalf("password leaked into the log: %s", buf.String())
	}
}

// 默认凭据是公开的：改掉之前，账号只能改用户名与密码两样一起换，换完才解除。
func TestChangeCredentialsMustReplaceBothDefaults(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	if err := store.NewAdmins(e.db).SetMustChange(ctx, true); err != nil {
		t.Fatal(err)
	}
	p := e.principal(t)
	if must, err := e.svc.MustChangeCredentials(ctx); err != nil || !must {
		t.Fatalf("MustChangeCredentials = %v, %v; want true", must, err)
	}
	for name, in := range map[string]auth.CredentialChange{
		"password only":    {NewPassword: "a-new-password"},
		"username only":    {NewUsername: "owner"},
		"same username":    {NewUsername: e.creds.Username, NewPassword: "a-new-password"},
		"default password": {NewUsername: "owner", NewPassword: auth.DefaultPassword},
	} {
		var ie *auth.InputError
		if _, err := e.svc.ChangeCredentials(ctx, p, in); !errors.As(err, &ie) {
			t.Errorf("%s: err = %v; want *InputError", name, err)
		}
	}
	if _, err := e.svc.ChangeCredentials(ctx, p, auth.CredentialChange{NewUsername: "owner", NewPassword: "a-new-password"}); err != nil {
		t.Fatalf("ChangeCredentials: %v", err)
	}
	if must, err := e.svc.MustChangeCredentials(ctx); err != nil || must {
		t.Errorf("after the change MustChangeCredentials = %v, %v; want false", must, err)
	}
}

// reset-admin 把密码重置回默认，也要重新要求改掉。
func TestDefaultCredentialsAreFlagged(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	if _, err := e.svc.ResetAdmin(ctx); err != nil {
		t.Fatal(err)
	}
	if must, _ := e.svc.MustChangeCredentials(ctx); !must {
		t.Error("ResetAdmin did not flag the default credentials")
	}
}
