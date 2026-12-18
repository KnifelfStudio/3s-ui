// Package auth 负责管理员登录：密码哈希、服务端会话、可选的两步验证（TOTP）、API Token、登录限速。
// 它只依赖自己定义的小接口（AdminStore、SessionStore、TokenStore），SQL 实现在 store 里，由 app 注入。
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// DefaultUsername 与 DefaultPassword 是初始管理员（首次启动与 reset-admin）的固定凭据：
	// 自用面板，部署者选择了好记而不是随机。默认凭据是公开的，所以登录后必须先改掉（见 Admin.MustChange），
	// 改掉之前面板其余功能都不可用。
	DefaultUsername = "admin"
	DefaultPassword = "admin"

	// 会话有两个期限：空闲超时（滑动，每次使用后顺延）和绝对寿命（从登录起算，不可延长）。
	sessionIdleTimeout = 24 * time.Hour
	sessionMaxAge      = 7 * 24 * time.Hour

	minPasswordLen = 8
	maxPasswordLen = 128 // 字节；argon2 对长输入没有问题，上限只是挡住滥用
	maxUsernameLen = 64
)

// Admin 是唯一的管理员账号。PasswordHash 是 HashPassword 的输出。
type Admin struct {
	Username     string
	PasswordHash string
	TOTP         TOTP
	// MustChange 为 true 表示账号还是初始的默认凭据：改掉用户名和密码之前，面板只放行改账号与登出。
	MustChange bool
}

// TOTP 是管理员的两步验证状态。Secret 非空而 Enabled 为 false 表示"已生成、尚未用验证码确认"，
// 此时登录不受影响。
type TOTP struct {
	Secret   string // base32，无填充
	Enabled  bool
	LastStep int64 // 最近一次被接受的时间步；不大于它的验证码一律拒绝（防重放）
}

// Session 是服务端保存的会话。IDHash 是 cookie 里令牌的 SHA-256：库泄露时拿不到可用的令牌。
// ExpiresAt 是当前的到期时间（空闲超时会把它往后推，但不会超过 CreatedAt+绝对寿命）。
type Session struct {
	IDHash    string
	CreatedAt time.Time
	ExpiresAt time.Time
}

// AdminStore 读写唯一的管理员。Get 在还没有管理员时返回 ok=false。
type AdminStore interface {
	Get(ctx context.Context) (admin Admin, ok bool, err error)
	// Save 只写用户名和密码哈希，不碰两步验证状态。
	Save(ctx context.Context, admin Admin) error
	// SetTOTP 整体替换两步验证状态。
	SetTOTP(ctx context.Context, t TOTP) error
	// SetMustChange 标记（或解除）"必须先改掉默认凭据"。
	SetMustChange(ctx context.Context, must bool) error
	// ClaimTOTPStep 把 step 记为已使用，仅当它大于已记录的步时返回 true。
	// 比较与写入必须是一个原子操作：并发的两个请求拿同一个验证码，只能有一个成功。
	ClaimTOTPStep(ctx context.Context, step int64) (claimed bool, err error)
}

// SessionStore 保存会话。Get 在会话不存在时返回 ok=false（不判断是否过期，那是 Service 的事）。
type SessionStore interface {
	Create(ctx context.Context, s Session) error
	Get(ctx context.Context, idHash string) (s Session, ok bool, err error)
	Extend(ctx context.Context, idHash string, expiresAt time.Time) error
	Delete(ctx context.Context, idHash string) error
	// DeleteExcept 删除除 keepIDHash 以外的所有会话；keepIDHash 为空则全部删除。
	DeleteExcept(ctx context.Context, keepIDHash string) error
	DeleteExpired(ctx context.Context, now time.Time) error
}

// TxRunner 在一个事务里对管理员、会话与 API Token 三个仓库做一组修改：fn 返回 nil 则全部提交，否则全部回滚。
// 事务的具体类型留在 store 里，auth 只看到事务内可用的这三个仓库。
type TxRunner interface {
	InTx(ctx context.Context, fn func(AdminStore, SessionStore, TokenStore) error) error
}

// PrincipalKind 区分调用方是怎么通过鉴权的。零值表示"未鉴权"，所以忘了赋值的 Principal 什么也不是。
type PrincipalKind uint8

const (
	KindSession PrincipalKind = iota + 1 // 登录后的浏览器会话（cookie）
	KindToken                            // API Token（Authorization: Bearer）
)

// Principal 是通过鉴权的调用方。
type Principal struct {
	Kind      PrincipalKind
	SessionID string // KindSession：会话的 IDHash，仅用于"保留当前会话"和登出
	TokenID   int64  // KindToken：令牌 ID
}

// Issued 是登录后发给浏览器的令牌。Token 只在这里出现一次，库里只有它的哈希。
type Issued struct {
	Token     string
	ExpiresAt time.Time
}

// Credentials 是自动生成的明文凭据，只在创建/重置的那一刻存在。
type Credentials struct {
	Username string
	Password string
	// TwoFactorDisabled 为 true 表示这次重置同时关掉了原本开启的两步验证
	// （丢了验证器时，能登录服务器的人用 reset-admin 找回访问权）。
	TwoFactorDisabled bool
	// TokensRevoked 是这次重置撤销的 API Token 个数（令牌不能躲过 reset-admin：见 ResetAdmin）。
	TokensRevoked int
}

// LogValue 让 Credentials 即使被误传给日志也不会带出密码；
// 需要展示密码的地方（首次启动、reset-admin）必须显式取 Password 字段。
func (c Credentials) LogValue() slog.Value {
	return slog.GroupValue(slog.String("username", c.Username), slog.String("password", "[redacted]"))
}

// CredentialChange 是修改账号的请求。NewUsername、NewPassword 为空表示不改。
type CredentialChange struct {
	NewUsername string
	NewPassword string
}

// 面向调用方的错误类型，由 httpapi 统一映射成状态码。
var (
	ErrInvalidCredentials = errors.New("invalid username or password")
	ErrUnauthenticated    = errors.New("not authenticated")
	// ErrSessionRequired：这个操作只允许登录会话做，API Token 不行（见 Principal.Kind）。
	ErrSessionRequired = errors.New("a login session is required, API tokens are not allowed")
	// ErrCredentialsChangeRequired：账号还是初始的默认凭据，要先改掉用户名和密码才能做别的事。
	ErrCredentialsChangeRequired = errors.New("the default credentials must be changed first")
)

// RateLimitedError 表示来源 IP 被登录限速封禁。
type RateLimitedError struct{ RetryAfter time.Duration }

func (e *RateLimitedError) Error() string {
	return fmt.Sprintf("too many login attempts, retry in %s", e.RetryAfter.Round(time.Second))
}

// InputError 表示请求内容不合法（面向用户，可直接展示）。
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }

// Service 实现登录、会话与账号管理。
type Service struct {
	admins   AdminStore
	sessions SessionStore
	tokens   TokenStore
	tx       TxRunner // 需要"改管理员 + 改会话"一起生效的操作用它
	limiter  *Limiter
	// hashSlots 限制同时进行的密码哈希数：argon2 每次占 19 MiB，按 IP 的限速挡不住大量不同来源（如一个 IPv6 /64 之外的分散请求），
	// 小内存的 VPS 会被登录请求撑爆。名额满了先短暂排队，排不上就 429。
	hashSlots chan struct{}
	log       *slog.Logger
	now       func() time.Time
}

// maxConcurrentHashes 够一个管理员正常登录，又把哈希的内存封顶在几十 MiB。
// hashWait 是等名额的上限：正常的并发登录很快排完，超时说明正在被灌，直接 429。
const (
	maxConcurrentHashes = 4
	hashWait            = 3 * time.Second
)

func (s *Service) acquireHash(ctx context.Context) error {
	t := time.NewTimer(hashWait)
	defer t.Stop()
	select {
	case s.hashSlots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return &RateLimitedError{RetryAfter: hashWait}
	}
}

// NewService 构造 Service。now 为 nil 时用 time.Now；测试通过它控制会话的过期。
func NewService(admins AdminStore, sessions SessionStore, tokens TokenStore, tx TxRunner, limiter *Limiter, log *slog.Logger, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{admins: admins, sessions: sessions, tokens: tokens, tx: tx, limiter: limiter, hashSlots: make(chan struct{}, maxConcurrentHashes), log: log, now: now}
}

// allow 在校验登录凭据之前调用：先把这次尝试记为一次失败，来源已被封禁则直接拒绝。凭据全部通过后由调用方 Reset。
func (s *Service) allow(ip netip.Addr, op string) error {
	if wait := s.limiter.Allow(ip); wait > 0 {
		s.log.Warn("blocked by rate limit", "op", op, "ip", ip, "retry_after", wait.Round(time.Second))
		return &RateLimitedError{RetryAfter: wait}
	}
	return nil
}

// Login 校验用户名和密码（开启两步验证时还有验证码），成功则创建会话。ip 是真实客户端 IP，用于限速。
//
// 开启两步验证后，密码正确但没带验证码返回 ErrTOTPRequired（不建会话），客户端补上验证码再试一次；
// 验证码错误或已被用过与密码错误是同一个 ErrInvalidCredentials，不透露哪个因素不对。
// 这两种尝试都计入限速且不会重置计数（只有完整通过才重置）：否则攻击者可以交替发"无验证码"请求
// 来清零计数，从而无限次猜验证码。
func (s *Service) Login(ctx context.Context, ip netip.Addr, username, password, code string) (Issued, error) {
	if err := s.allow(ip, "login"); err != nil {
		return Issued{}, err
	}

	admin, ok, err := s.admins.Get(ctx)
	if err != nil {
		return Issued{}, fmt.Errorf("load admin: %w", err)
	}
	if !ok {
		return Issued{}, ErrInvalidCredentials
	}

	// 用户名和密码都要比，且不因用户名不对而跳过哈希：
	// 否则响应时间会泄露"用户名是否正确"。
	userOK := subtle.ConstantTimeCompare([]byte(username), []byte(admin.Username)) == 1
	if err := s.acquireHash(ctx); err != nil {
		s.log.Warn("login rejected: too many password hashes in flight", "ip", ip)
		return Issued{}, err
	}
	passOK, err := VerifyPassword(admin.PasswordHash, password)
	<-s.hashSlots
	if err != nil {
		return Issued{}, fmt.Errorf("verify password: %w", err)
	}

	now := s.now()
	// 验证码同样不看密码对不对都算一遍（只是几次 HMAC，不碰数据库）；
	// 占用时间步要写库，只在其余全部通过之后才做。
	var (
		step   int64
		codeOK bool
	)
	if admin.TOTP.Enabled {
		if step, codeOK, err = matchTOTP(admin.TOTP.Secret, code, now, admin.TOTP.LastStep); err != nil {
			return Issued{}, err
		}
	}
	if !userOK || !passOK {
		s.log.Warn("login failed", "ip", ip)
		return Issued{}, ErrInvalidCredentials
	}
	if admin.TOTP.Enabled {
		if strings.TrimSpace(code) == "" {
			s.log.Info("login waiting for a two-factor code", "ip", ip)
			return Issued{}, ErrTOTPRequired
		}
		if !codeOK {
			s.log.Warn("login failed: wrong or reused two-factor code", "ip", ip)
			return Issued{}, ErrInvalidCredentials
		}
		fresh, err := s.admins.ClaimTOTPStep(ctx, step)
		if err != nil {
			return Issued{}, fmt.Errorf("claim totp step: %w", err)
		}
		if !fresh { // 并发的另一次登录刚用掉了同一个验证码
			s.log.Warn("login failed: two-factor code reused", "ip", ip)
			return Issued{}, ErrInvalidCredentials
		}
	}
	s.limiter.Reset(ip)

	// 趁登录顺手清掉过期会话；失败不影响登录。
	if err := s.sessions.DeleteExpired(ctx, now); err != nil {
		s.log.Warn("clean expired sessions", "err", err)
	}
	issued, err := s.newSession(ctx, now)
	if err != nil {
		return Issued{}, err
	}

	// 上面验证密码要几十毫秒，这期间密码可能被改了。改密码会踢掉"此刻已存在"的会话，
	// 踢不到这一个：它是拿旧密码换来的，却在踢人之后才建出来。所以建完再核对一次哈希。
	// 与 ChangeCredentials/ResetAdmin 在同一事务里"写新哈希 + 踢会话"配合，任何交错都不会留下
	// 旧密码换来的会话：这里读到旧哈希，说明那个事务还没提交，提交时会连这个会话一起删；
	// 读到新哈希，则由这里自己删。令牌尚未交给任何人，删除失败也无法被利用，记日志即可。
	current, ok, err := s.admins.Get(ctx)
	if err != nil || !ok || current.PasswordHash != admin.PasswordHash {
		if delErr := s.sessions.Delete(ctx, hashToken(issued.Token)); delErr != nil {
			s.log.Warn("discard session of a login that raced a password change", "err", delErr)
		}
		if err != nil {
			return Issued{}, fmt.Errorf("recheck admin: %w", err)
		}
		return Issued{}, ErrInvalidCredentials
	}

	s.log.Info("login succeeded", "ip", ip)
	return issued, nil
}

func (s *Service) newSession(ctx context.Context, now time.Time) (Issued, error) {
	token, err := randomToken(32)
	if err != nil {
		return Issued{}, err
	}
	sess := Session{IDHash: hashToken(token), CreatedAt: now, ExpiresAt: now.Add(sessionIdleTimeout)}
	if err := s.sessions.Create(ctx, sess); err != nil {
		return Issued{}, fmt.Errorf("create session: %w", err)
	}
	return Issued{Token: token, ExpiresAt: now.Add(sessionMaxAge)}, nil
}

// Authenticate 用 cookie 里的令牌换取调用方身份，同时按需顺延空闲期限。
// 令牌无效、已过期时返回 ErrUnauthenticated。
func (s *Service) Authenticate(ctx context.Context, token string) (Principal, error) {
	if token == "" {
		return Principal{}, ErrUnauthenticated
	}
	id := hashToken(token)
	sess, ok, err := s.sessions.Get(ctx, id)
	if err != nil {
		return Principal{}, fmt.Errorf("load session: %w", err)
	}
	now := s.now()
	if !ok || !now.Before(sess.ExpiresAt) {
		return Principal{}, ErrUnauthenticated
	}

	// 每次请求都写库没有必要：空闲期限只在用掉一半之后才顺延。
	next := now.Add(sessionIdleTimeout)
	if limit := sess.CreatedAt.Add(sessionMaxAge); next.After(limit) {
		next = limit
	}
	if next.Sub(sess.ExpiresAt) >= sessionIdleTimeout/2 {
		if err := s.sessions.Extend(ctx, id, next); err != nil {
			s.log.Warn("extend session", "err", err) // 请求本身仍然有效
		}
	}
	return Principal{Kind: KindSession, SessionID: id}, nil
}

// Logout 删除当前会话。
func (s *Service) Logout(ctx context.Context, p Principal) error {
	if p.Kind != KindSession {
		return ErrSessionRequired // 没有会话可删；DeleteExcept("") 之类的误用会踢掉所有人
	}
	if err := s.sessions.Delete(ctx, p.SessionID); err != nil {
		return fmt.Errorf("delete session: %w", err)
	}
	return nil
}

// Username 返回当前管理员的用户名。
func (s *Service) Username(ctx context.Context) (string, error) {
	admin, ok, err := s.admins.Get(ctx)
	if err != nil {
		return "", fmt.Errorf("load admin: %w", err)
	}
	if !ok {
		return "", errors.New("no admin account")
	}
	return admin.Username, nil
}

// MustChangeCredentials 报告账号是否还在用初始的默认凭据（此时只能改账号与登出）。
func (s *Service) MustChangeCredentials(ctx context.Context) (bool, error) {
	admin, ok, err := s.admins.Get(ctx)
	if err != nil {
		return false, fmt.Errorf("load admin: %w", err)
	}
	return ok && admin.MustChange, nil
}

// ChangeCredentials 修改用户名和/或密码。
// 改了密码会让其他会话和所有 API Token 全部失效（当前会话保留），所以密码泄露后改密码即可踢掉别处的登录
// 和别人留下的令牌——包括正与本次修改并发的登录（见 Login 里的事后核对）。只改用户名不撤销任何东西。
// 返回修改后的用户名。
func (s *Service) ChangeCredentials(ctx context.Context, p Principal, in CredentialChange) (string, error) {
	if p.Kind != KindSession {
		return "", ErrSessionRequired // 要靠 p.SessionID 保留当前会话；空值会踢掉所有会话
	}
	newUsername := strings.TrimSpace(in.NewUsername)
	if newUsername == "" && in.NewPassword == "" {
		return "", &InputError{Msg: "nothing to change"}
	}
	if newUsername != "" {
		if n := utf8.RuneCountInString(newUsername); n > maxUsernameLen {
			return "", &InputError{Msg: fmt.Sprintf("username must be at most %d characters", maxUsernameLen)}
		}
	}
	if in.NewPassword != "" {
		if len(in.NewPassword) < minPasswordLen || len(in.NewPassword) > maxPasswordLen {
			return "", &InputError{Msg: fmt.Sprintf("password must be %d to %d bytes", minPasswordLen, maxPasswordLen)}
		}
	}

	admin, err := s.loadAdmin(ctx)
	if err != nil {
		return "", err
	}
	// 默认凭据两样都是公开的（admin/admin），只改一样等于没改：用户名和密码都要换掉才算数。
	if admin.MustChange {
		switch {
		case newUsername == "" || newUsername == admin.Username:
			return "", &InputError{Msg: "choose a new username: the default one is public"}
		case in.NewPassword == "" || in.NewPassword == DefaultPassword:
			return "", &InputError{Msg: "choose a new password: the default one is public"}
		}
	}

	if newUsername != "" {
		admin.Username = newUsername
	}
	passwordChanged := in.NewPassword != ""
	if passwordChanged {
		if admin.PasswordHash, err = HashPassword(in.NewPassword); err != nil {
			return "", err
		}
	}
	// 写新凭据、撤销令牌、踢掉其他会话必须同时生效：只踢不写，旧密码继续能登录；只写不踢，
	// 攻击者手里的旧会话和令牌继续有效，而用户还收到一个错误。与 Login 的事后核对配合见 Login。
	var tokensRevoked int
	err = s.tx.InTx(ctx, func(admins AdminStore, sessions SessionStore, tokens TokenStore) error {
		if err := admins.Save(ctx, admin); err != nil {
			return fmt.Errorf("save admin: %w", err)
		}
		if passwordChanged {
			var err error
			if tokensRevoked, err = tokens.DeleteAll(ctx); err != nil {
				return fmt.Errorf("revoke api tokens: %w", err)
			}
			if err := sessions.DeleteExcept(ctx, p.SessionID); err != nil {
				return fmt.Errorf("revoke other sessions: %w", err)
			}
		}
		if admin.MustChange {
			if err := admins.SetMustChange(ctx, false); err != nil {
				return fmt.Errorf("clear must-change flag: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	s.log.Info("admin credentials changed", "password_changed", passwordChanged, "tokens_revoked", tokensRevoked)
	return admin.Username, nil
}

// EnsureAdmin 在还没有管理员时创建初始管理员（固定密码 admin）并返回明文凭据；
// 已有管理员则返回 nil。明文凭据只此一次，调用方负责展示给操作者。
func (s *Service) EnsureAdmin(ctx context.Context) (*Credentials, error) {
	_, ok, err := s.admins.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("load admin: %w", err)
	}
	if !ok {
		return s.ResetAdmin(ctx)
	}
	return nil, nil
}

// ResetAdmin 把管理员密码重置为固定的 DefaultPassword 并让所有会话和 API Token 失效；还没有管理员则创建。
// 用户名保持不变；两步验证若开着也一并关掉（验证器丢了同样需要这条恢复路径）。
// 令牌必须一起撤销：reset-admin 也是怀疑被入侵时的收尾，留着令牌等于让入侵者躲过它。
// 这是丢失密码后的恢复手段，由命令行 reset-admin 调用。
func (s *Service) ResetAdmin(ctx context.Context) (*Credentials, error) {
	admin, ok, err := s.admins.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("load admin: %w", err)
	}
	if !ok {
		admin.Username = DefaultUsername
	}
	twoFactorWasOn := admin.TOTP.Enabled
	password := DefaultPassword
	if admin.PasswordHash, err = HashPassword(password); err != nil {
		return nil, err
	}
	// 同一事务里写新密码、撤销令牌并踢掉所有会话，理由同 ChangeCredentials。
	var tokensRevoked int
	err = s.tx.InTx(ctx, func(admins AdminStore, sessions SessionStore, tokens TokenStore) error {
		if err := admins.Save(ctx, admin); err != nil {
			return fmt.Errorf("save admin: %w", err)
		}
		if err := admins.SetTOTP(ctx, TOTP{}); err != nil {
			return fmt.Errorf("disable two-factor: %w", err)
		}
		if err := admins.SetMustChange(ctx, true); err != nil {
			return fmt.Errorf("flag default credentials: %w", err)
		}
		var err error
		if tokensRevoked, err = tokens.DeleteAll(ctx); err != nil {
			return fmt.Errorf("revoke api tokens: %w", err)
		}
		if err := sessions.DeleteExcept(ctx, ""); err != nil {
			return fmt.Errorf("revoke sessions: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &Credentials{Username: admin.Username, Password: password, TwoFactorDisabled: twoFactorWasOn, TokensRevoked: tokensRevoked}, nil
}

// randomToken 返回 n 字节随机数的 URL 安全 base64 编码。
func randomToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// hashToken 令牌本身有 256 位熵，不需要慢哈希；SHA-256 足以让泄露的库行无法反推出令牌。
func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
