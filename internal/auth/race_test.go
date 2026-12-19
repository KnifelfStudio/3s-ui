package auth_test

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/auth"
)

// hookSessions 包住 SessionStore，在 Create 前后各执行一次（一次性的）回调。
// Login 在"验证密码"与"创建会话"之间有一段不短的窗口（argon2 要几十毫秒），
// 测试用回调把"改密码"确定性地塞进这个窗口，而不是靠碰运气的并发。
type hookSessions struct {
	auth.SessionStore
	before, after func()
}

func (h *hookSessions) Create(ctx context.Context, s auth.Session) error {
	if f := h.before; f != nil {
		h.before = nil
		f()
	}
	err := h.SessionStore.Create(ctx, s)
	if f := h.after; f != nil {
		h.after = nil
		f()
	}
	return err
}

// 改密码（或重置）的目的是踢掉持有旧密码的人。一个已经验证过旧密码、但会话还没建出来的 Login
// 不能因为"赶在 DeleteExcept 之后才创建会话"而逃过去：无论改密码落在 Login 的哪两步之间，
// 旧密码换来的令牌都不能留下可用的会话。
func TestLoginRacingWithPasswordChange(t *testing.T) {
	ctx := context.Background()
	const newPassword = "a-brand-new-password"
	attackerIP := netip.MustParseAddr("198.51.100.77")

	ops := []struct {
		name         string
		run          func(e *env, admin auth.Principal) error
		keepsCurrent bool // 操作后管理员自己的当前会话是否仍应有效
	}{
		{"change password", func(e *env, admin auth.Principal) error {
			_, err := e.svc.ChangeCredentials(ctx, admin, auth.CredentialChange{NewPassword: newPassword})
			return err
		}, true},
		{"reset admin", func(e *env, _ auth.Principal) error {
			_, err := e.svc.ResetAdmin(ctx)
			return err
		}, false},
	}
	positions := []struct {
		name string
		set  func(h *hookSessions, f func())
	}{
		{"between password check and session creation", func(h *hookSessions, f func()) { h.before = f }},
		{"between session creation and the login returning", func(h *hookSessions, f func()) { h.after = f }},
	}

	for _, op := range ops {
		for _, pos := range positions {
			t.Run(op.name+"/"+pos.name, func(t *testing.T) {
				e := newEnv(t)
				adminIssued := e.login(t) // 管理员自己的会话，用它发起改密码
				admin, err := e.svc.Authenticate(ctx, adminIssued.Token)
				if err != nil {
					t.Fatal(err)
				}

				ran := false
				pos.set(e.hooks, func() {
					ran = true
					if err := op.run(e, admin); err != nil {
						t.Errorf("%s inside the login window: %v", op.name, err)
					}
				})

				// 攻击者拿着旧密码登录；改密码恰好发生在上面选定的位置。
				issued, err := e.svc.Login(ctx, attackerIP, e.creds.Username, e.creds.Password, "")
				if !ran {
					t.Fatal("the hook never ran: the test does not exercise the race")
				}
				if err != nil && !errors.Is(err, auth.ErrInvalidCredentials) {
					t.Fatalf("Login error = %v, want nil or ErrInvalidCredentials", err)
				}
				if err == nil {
					if _, aerr := e.svc.Authenticate(ctx, issued.Token); aerr == nil {
						t.Fatal("a login that verified the OLD password holds a live session after the password change")
					}
				}

				_, aerr := e.svc.Authenticate(ctx, adminIssued.Token)
				if op.keepsCurrent && aerr != nil {
					t.Errorf("the admin's own session was revoked: %v", aerr)
				}
				if !op.keepsCurrent && aerr == nil {
					t.Error("reset left the admin's old session alive")
				}
			})
		}
	}
}

// flakyTx 包住 TxRunner；fail 为 true 时让事务内的 DeleteExcept 失败，
// 模拟"新密码已经写了、踢会话时出错"。
type flakyTx struct {
	auth.TxRunner
	fail bool
}

func (f *flakyTx) InTx(ctx context.Context, fn func(auth.AdminStore, auth.SessionStore, auth.TokenStore) error) error {
	return f.TxRunner.InTx(ctx, func(a auth.AdminStore, s auth.SessionStore, t auth.TokenStore) error {
		if f.fail {
			s = failingRevoke{s}
		}
		return fn(a, s, t)
	})
}

type failingRevoke struct{ auth.SessionStore }

func (failingRevoke) DeleteExcept(context.Context, string) error { return errors.New("disk on fire") }

// 改密码、踢会话、撤销令牌必须一起生效：踢会话失败时，新密码不能生效、令牌也不能已经被删，
// 否则就是"密码改了、攻击者的旧会话还活着、用户却收到一个错误"，或者"令牌没了而密码没变"。
func TestPasswordChangeIsAtomic(t *testing.T) {
	ctx := context.Background()
	const newPassword = "a-brand-new-password"

	ops := []struct {
		name string
		run  func(e *env, admin auth.Principal) error
	}{
		{"change password", func(e *env, admin auth.Principal) error {
			_, err := e.svc.ChangeCredentials(ctx, admin, auth.CredentialChange{NewPassword: newPassword})
			return err
		}},
		{"reset admin", func(e *env, _ auth.Principal) error {
			_, err := e.svc.ResetAdmin(ctx)
			return err
		}},
	}
	for _, op := range ops {
		t.Run(op.name, func(t *testing.T) {
			e := newEnv(t)
			current, other := e.login(t), e.login(t)
			admin, err := e.svc.Authenticate(ctx, current.Token)
			if err != nil {
				t.Fatal(err)
			}
			tok := e.createToken(t, "ci")

			e.tx.fail = true
			if err := op.run(e, admin); err == nil {
				t.Fatal("the operation reported success although revoking sessions failed")
			}
			e.tx.fail = false

			// 什么都没变：旧密码仍然有效，新密码不生效，别的会话也没被动过。
			if _, err := e.svc.Login(ctx, netip.MustParseAddr("198.51.100.78"), e.creds.Username, e.creds.Password, ""); err != nil {
				t.Errorf("old password no longer works after a failed change: %v", err)
			}
			if _, err := e.svc.Login(ctx, netip.MustParseAddr("198.51.100.79"), e.creds.Username, newPassword, ""); err == nil {
				t.Error("the new password took effect although the change failed")
			}
			if _, err := e.svc.Authenticate(ctx, other.Token); err != nil {
				t.Errorf("another session was revoked by a failed change: %v", err)
			}
			// 令牌也在同一个事务里撤销：这一步失败，令牌的删除也要回滚，
			// 不能出现"令牌没了、密码和会话却没变"的半截状态。
			if _, err := e.svc.AuthenticateToken(ctx, tok.Token); err != nil {
				t.Errorf("an API token was revoked by a failed change: %v", err)
			}
		})
	}
}

// 真并发版本：几条线程拿旧密码连续登录，改密码落在它们中间（没有任何钩子，靠真实的 SQLite 写锁交错）。
// 改完之后，所有曾经签发出去的令牌都必须失效。
func TestLoginLoopAcrossPasswordChange(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	adminIssued := e.login(t)
	admin, err := e.svc.Authenticate(ctx, adminIssued.Token)
	if err != nil {
		t.Fatal(err)
	}

	var (
		mu     sync.Mutex
		tokens []string
		wg     sync.WaitGroup
	)
	for i := 0; i < 6; i++ {
		ip := netip.AddrFrom4([4]byte{198, 51, 100, byte(10 + i)})
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				issued, err := e.svc.Login(ctx, ip, e.creds.Username, e.creds.Password, "")
				if err != nil {
					if !errors.Is(err, auth.ErrInvalidCredentials) {
						t.Errorf("Login: %v", err)
					}
					return // 改密码生效后旧密码就登不进去了
				}
				mu.Lock()
				tokens = append(tokens, issued.Token)
				mu.Unlock()
			}
		}()
	}

	time.Sleep(150 * time.Millisecond) // 让登录循环先跑起来
	if _, err := e.svc.ChangeCredentials(ctx, admin, auth.CredentialChange{NewPassword: "a-brand-new-password"}); err != nil {
		t.Fatalf("ChangeCredentials: %v", err)
	}
	wg.Wait()

	if len(tokens) == 0 {
		t.Fatal("no login succeeded before the change: the test did not exercise anything")
	}
	for i, tok := range tokens {
		if _, err := e.svc.Authenticate(ctx, tok); err == nil {
			t.Errorf("token #%d of %d, issued for the old password, is still valid after the change", i+1, len(tokens))
		}
	}
	if _, err := e.svc.Authenticate(ctx, adminIssued.Token); err != nil {
		t.Errorf("the admin's own session was revoked: %v", err)
	}
}
