package auth_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/auth"
)

// spyTokens 包住 TokenStore，数 Touch 的次数并可让它失败：
// last_used_at 的节流要能直接数出写库次数，而不是从结果里反推。
type spyTokens struct {
	auth.TokenStore
	touches   int
	failTouch bool
	// beforeCreate/afterCreate 在 Create 前后各执行一次（一次性的）回调：
	// CreateToken 在"读管理员"与"写入令牌"之间有一段窗口，测试用它把"改密码"确定性地塞进去。
	beforeCreate, afterCreate func()
}

func (s *spyTokens) Create(ctx context.Context, hash string, t auth.APIToken) (int64, error) {
	if f := s.beforeCreate; f != nil {
		s.beforeCreate = nil
		f()
	}
	id, err := s.TokenStore.Create(ctx, hash, t)
	if f := s.afterCreate; f != nil {
		s.afterCreate = nil
		f()
	}
	return id, err
}

func (s *spyTokens) Touch(ctx context.Context, id int64, at time.Time) error {
	s.touches++
	if s.failTouch {
		return errors.New("disk on fire")
	}
	return s.TokenStore.Touch(ctx, id, at)
}

func (e *env) createToken(t *testing.T, note string) auth.IssuedToken {
	t.Helper()
	issued, err := e.svc.CreateToken(context.Background(), note)
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}
	return issued
}

// 明文只在创建结果里出现一次；库里只有哈希和末 4 位，列表里什么能鉴权的东西都没有。
func TestCreateTokenStoresOnlyTheHash(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.clock.Advance(1234 * time.Millisecond) // 创建时间应取整到秒，和从库里读出来的一致

	a := e.createToken(t, "  deploy script  ")
	b := e.createToken(t, "")

	if !strings.HasPrefix(a.Token, auth.TokenPrefix) || len(a.Token) < len(auth.TokenPrefix)+43 {
		t.Errorf("token %q: want the %q prefix followed by 32 random bytes", a.Token, auth.TokenPrefix)
	}
	if a.Token == b.Token || a.ID == b.ID {
		t.Error("two tokens share a value or an id")
	}
	if a.Note != "deploy script" || a.Hint != a.Token[len(a.Token)-4:] || !a.CreatedAt.Equal(e.clock.Now().Truncate(time.Second)) {
		t.Errorf("metadata = %+v", a.APIToken)
	}

	// 把整张表的每一列都读出来：任何一列都不能含有明文（连后半截都不行）。
	rows, err := e.db.QueryContext(ctx, "SELECT * FROM api_tokens")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	var dump strings.Builder
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintln(&dump, vals...)
	}
	sum := sha256.Sum256([]byte(a.Token))
	for _, issued := range []auth.IssuedToken{a, b} {
		secret := strings.TrimPrefix(issued.Token, auth.TokenPrefix)
		if strings.Contains(dump.String(), issued.Token) || strings.Contains(dump.String(), secret[:20]) {
			t.Fatalf("api_tokens contains the plaintext of token %d:\n%s", issued.ID, dump.String())
		}
	}
	if !strings.Contains(dump.String(), hex.EncodeToString(sum[:])) {
		t.Errorf("api_tokens does not hold the SHA-256 of the token:\n%s", dump.String())
	}

	list, err := e.svc.ListTokens(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != b.ID || list[1].ID != a.ID {
		t.Fatalf("list = %+v, want the two tokens newest first", list)
	}
	if shown := fmt.Sprintf("%+v", list); strings.Contains(shown, a.Token[len(auth.TokenPrefix):len(auth.TokenPrefix)+20]) {
		t.Errorf("list leaks token material: %s", shown)
	}
	if !list[1].LastUsedAt.IsZero() {
		t.Errorf("a token that was never used has LastUsedAt %v", list[1].LastUsedAt)
	}
}

func TestCreateTokenNote(t *testing.T) {
	e := newEnv(t)
	tests := []struct {
		name    string
		note    string
		wantErr bool
	}{
		{"empty", "", false},
		{"exactly the limit", strings.Repeat("a", 64), false},
		{"multi-byte characters count as one each", strings.Repeat("备", 64), false},
		{"over the limit", strings.Repeat("a", 65), true},
		{"over the limit in characters", strings.Repeat("备", 65), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := e.svc.CreateToken(context.Background(), tt.note)
			var in *auth.InputError
			if got := errors.As(err, &in); got != tt.wantErr || (err != nil) != tt.wantErr {
				t.Fatalf("CreateToken error = %v, want InputError=%v", err, tt.wantErr)
			}
		})
	}
}

func TestAuthenticateToken(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	good := e.createToken(t, "good")
	secret := strings.TrimPrefix(good.Token, auth.TokenPrefix)
	sessionToken := e.login(t).Token

	p, err := e.svc.AuthenticateToken(ctx, good.Token)
	if err != nil {
		t.Fatalf("valid token: %v", err)
	}
	if p.Kind != auth.KindToken || p.TokenID != good.ID || p.SessionID != "" {
		t.Errorf("principal = %+v, want a token principal for id %d", p, good.ID)
	}

	for name, bad := range map[string]string{
		"empty":                 "",
		"prefix only":           auth.TokenPrefix,
		"garbage":               "garbage",
		"token with extra char": good.Token + "x",
		"truncated":             good.Token[:len(good.Token)-1],
		"wrong case":            strings.ToUpper(good.Token),
		"wrong prefix":          "abcd_" + secret,
		"secret without prefix": secret,
		"a session token":       sessionToken,
	} {
		if _, err := e.svc.AuthenticateToken(ctx, bad); !errors.Is(err, auth.ErrUnauthenticated) {
			t.Errorf("%s: error = %v, want ErrUnauthenticated", name, err)
		}
	}

	// 两种凭据互不通用：令牌不是会话，会话令牌也不是 API Token。
	if _, err := e.svc.Authenticate(ctx, good.Token); !errors.Is(err, auth.ErrUnauthenticated) {
		t.Errorf("API token accepted as a session: %v", err)
	}
	sp, err := e.svc.Authenticate(ctx, sessionToken)
	if err != nil || sp.Kind != auth.KindSession || sp.SessionID == "" || sp.TokenID != 0 {
		t.Errorf("session principal = %+v, %v", sp, err)
	}
}

// 撤销后立刻失效（下一个请求就失败），且只影响被撤销的那一个。
func TestRevokeToken(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	a, b := e.createToken(t, "a"), e.createToken(t, "b")
	if _, err := e.svc.AuthenticateToken(ctx, a.Token); err != nil {
		t.Fatal(err)
	}

	if err := e.svc.RevokeToken(ctx, a.ID); err != nil {
		t.Fatalf("RevokeToken: %v", err)
	}
	if _, err := e.svc.AuthenticateToken(ctx, a.Token); !errors.Is(err, auth.ErrUnauthenticated) {
		t.Errorf("revoked token still authenticates: %v", err)
	}
	if _, err := e.svc.AuthenticateToken(ctx, b.Token); err != nil {
		t.Errorf("revoking one token broke another: %v", err)
	}
	if list, _ := e.svc.ListTokens(ctx); len(list) != 1 || list[0].ID != b.ID {
		t.Errorf("list after revoke = %+v", list)
	}

	for _, id := range []int64{a.ID, 0, 9999} {
		if err := e.svc.RevokeToken(ctx, id); !errors.Is(err, auth.ErrTokenNotFound) {
			t.Errorf("RevokeToken(%d) = %v, want ErrTokenNotFound", id, err)
		}
	}
	// 撤销后新建的令牌不会复用旧 id（页面上过期的"撤销"按钮不能误伤新令牌）。
	if c := e.createToken(t, "c"); c.ID == a.ID || c.ID == b.ID {
		t.Errorf("new token reused id %d", c.ID)
	}
}

// last_used_at 最多约每分钟写一次，免得每个 API 请求都占一次 SQLite 的写锁。
func TestTokenLastUsedIsThrottled(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	tok := e.createToken(t, "")
	t0 := e.clock.Now()

	lastUsed := func() time.Time {
		list, err := e.svc.ListTokens(ctx)
		if err != nil || len(list) != 1 {
			t.Fatalf("list = %v, %v", list, err)
		}
		return list[0].LastUsedAt
	}
	use := func(after time.Duration) {
		t.Helper()
		e.clock.t = t0.Add(after)
		if _, err := e.svc.AuthenticateToken(ctx, tok.Token); err != nil {
			t.Fatalf("at +%v: %v", after, err)
		}
	}

	steps := []struct {
		after       time.Duration
		wantTouches int
		wantLast    time.Duration
	}{
		{0, 1, 0},                               // 第一次使用：记下
		{1 * time.Second, 1, 0},                 // 之后一分钟内不再写
		{59 * time.Second, 1, 0},                // 边界之前
		{60 * time.Second, 2, 60 * time.Second}, // 满一分钟：写
		{61 * time.Second, 2, 60 * time.Second},
		{119 * time.Second, 2, 60 * time.Second},
		{121 * time.Second, 3, 121 * time.Second},
	}
	for _, s := range steps {
		use(s.after)
		if e.tokens.touches != s.wantTouches {
			t.Errorf("at +%v: %d writes, want %d", s.after, e.tokens.touches, s.wantTouches)
		}
		if got := lastUsed(); !got.Equal(t0.Add(s.wantLast)) {
			t.Errorf("at +%v: last used %v, want +%v", s.after, got.Sub(t0), s.wantLast)
		}
	}
}

// 更新 last_used_at 失败不能让一个有效的令牌鉴权失败。
func TestTokenStillAuthenticatesWhenTouchFails(t *testing.T) {
	e := newEnv(t)
	tok := e.createToken(t, "")
	e.tokens.failTouch = true
	if _, err := e.svc.AuthenticateToken(context.Background(), tok.Token); err != nil {
		t.Fatalf("a failing last-used write broke authentication: %v", err)
	}
}

// 明文令牌和 TOTP 密钥即使被误传给日志也不能出现在里面。
func TestSecretsNeverLog(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	issued := e.createToken(t, "")
	setup, err := e.svc.SetupTwoFactor(ctx)
	if err != nil {
		t.Fatal(err)
	}

	var buf strings.Builder
	log := slog.New(slog.NewTextHandler(&buf, nil))
	log.Info("oops", "token", issued, "setup", setup)
	for _, secret := range []string{issued.Token, strings.TrimPrefix(issued.Token, auth.TokenPrefix), setup.Secret, setup.URI} {
		if strings.Contains(buf.String(), secret) {
			t.Fatalf("a secret leaked into the log: %s", buf.String())
		}
	}
}

// 创建令牌读过管理员、却还没写入的那一刻，密码被改了：这个令牌是旧密码下的会话换来的，不能留下。
// 与 Login 同一类竞态：改密码在同一事务里写新哈希并删光令牌，所以无论它落在"写入之前"还是"写入之后"，
// 旧密码换来的令牌都必须没有机会活下来（写入之前：CreateToken 建完后核对哈希发现变了，自己删掉；
// 写入之后：改密码的事务连它一起删）。
func TestCreateTokenRacingWithPasswordChange(t *testing.T) {
	ctx := context.Background()
	const newPassword = "a-brand-new-password"

	positions := []struct {
		name string
		set  func(s *spyTokens, f func())
	}{
		{"between loading the admin and the insert", func(s *spyTokens, f func()) { s.beforeCreate = f }},
		{"between the insert and the token being returned", func(s *spyTokens, f func()) { s.afterCreate = f }},
	}
	for _, pos := range positions {
		t.Run(pos.name, func(t *testing.T) {
			e := newEnv(t)
			admin := e.principal(t) // 管理员自己的会话，用它发起改密码

			ran := false
			pos.set(e.tokens, func() {
				ran = true
				if _, err := e.svc.ChangeCredentials(ctx, admin, auth.CredentialChange{NewPassword: newPassword}); err != nil {
					t.Errorf("ChangeCredentials inside the create window: %v", err)
				}
			})

			// 旧密码下的会话创建令牌；改密码恰好发生在上面选定的位置。
			issued, err := e.svc.CreateToken(ctx, "attacker")
			if !ran {
				t.Fatal("the hook never ran: the test does not exercise the race")
			}
			if err != nil && !errors.Is(err, auth.ErrUnauthenticated) {
				t.Fatalf("CreateToken error = %v, want nil or ErrUnauthenticated", err)
			}
			if err == nil {
				if _, aerr := e.svc.AuthenticateToken(ctx, issued.Token); aerr == nil {
					t.Fatal("a token created with the OLD password is live after the password change")
				}
			}
			if list, lerr := e.svc.ListTokens(ctx); lerr != nil || len(list) != 0 {
				t.Errorf("ListTokens = %v, %v; want empty (nothing created with the old password may survive)", list, lerr)
			}
		})
	}
}
