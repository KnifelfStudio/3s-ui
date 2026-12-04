package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// TokenPrefix 让令牌一眼可辨：泄露到代码仓库或日志里时，密钥扫描工具能按前缀识别。
	TokenPrefix = "3sui_"

	maxTokenNoteLen = 64
	// last_used_at 只用来在界面上显示"最近使用"，精确到分钟足够；SQLite 只有一个写者，
	// 不能让每个 API 请求都写一次库。
	tokenTouchInterval = time.Minute
)

// ErrTokenNotFound：要撤销的令牌不存在（或已被撤销）。
var ErrTokenNotFound = errors.New("api token not found")

// APIToken 是令牌的元数据。令牌本身（可用于鉴权的明文）只在创建时返回一次，库里只有它的哈希。
type APIToken struct {
	ID         int64
	Hint       string // 令牌末 4 位，只用于在列表里辨认，不能用来鉴权
	Note       string
	CreatedAt  time.Time
	LastUsedAt time.Time // 零值表示从未使用
}

// IssuedToken 是创建令牌的结果。Token 是明文，调用方只能把它交给用户一次。
type IssuedToken struct {
	Token string
	APIToken
}

// LogValue 让明文令牌即使被误传给日志也不会带出来（与 Credentials 同理）。
func (t IssuedToken) LogValue() slog.Value {
	return slog.GroupValue(slog.Int64("id", t.ID), slog.String("token", "[redacted]"))
}

// TokenStore 保存 API Token 的哈希与元数据。
type TokenStore interface {
	Create(ctx context.Context, tokenHash string, t APIToken) (id int64, err error)
	GetByHash(ctx context.Context, tokenHash string) (t APIToken, ok bool, err error)
	List(ctx context.Context) ([]APIToken, error)
	Delete(ctx context.Context, id int64) (deleted bool, err error)
	Touch(ctx context.Context, id int64, at time.Time) error
	// DeleteAll 删除所有令牌，返回删除的个数。
	DeleteAll(ctx context.Context) (deleted int, err error)
}

// CreateToken 生成一个新令牌。note 是用户给的备注（可为空）。
// 令牌不会自行过期，是长期有效的凭据：除了手动撤销，只有改密码和 reset-admin 会把它们一并作废。
func (s *Service) CreateToken(ctx context.Context, note string) (IssuedToken, error) {
	note = strings.TrimSpace(note)
	if n := utf8.RuneCountInString(note); n > maxTokenNoteLen {
		return IssuedToken{}, &InputError{Msg: fmt.Sprintf("note must be at most %d characters", maxTokenNoteLen)}
	}
	admin, err := s.loadAdmin(ctx)
	if err != nil {
		return IssuedToken{}, err
	}
	secret, err := randomToken(32)
	if err != nil {
		return IssuedToken{}, err
	}
	token := TokenPrefix + secret
	// 库里按秒存，这里同样取整：创建的响应与之后列表里的时间一致。
	meta := APIToken{Hint: token[len(token)-4:], Note: note, CreatedAt: s.now().Truncate(time.Second)}
	if meta.ID, err = s.tokens.Create(ctx, hashToken(token), meta); err != nil {
		return IssuedToken{}, fmt.Errorf("create api token: %w", err)
	}

	// 读管理员到写入令牌之间密码可能被改了，而改密码撤销的是"此刻已存在"的令牌，踢不到这一个：
	// 它是在旧密码下发出的请求换来的，却在撤销之后才写进去。所以写完再核对一次哈希（与 Login 同理）：
	// 读到旧哈希，说明改密码的事务还没提交，提交时会连这个令牌一起删；读到新哈希，则由这里自己删。
	// 令牌尚未交给任何人，删除失败也无法被利用，记日志即可。
	current, ok, err := s.admins.Get(ctx)
	if err != nil || !ok || current.PasswordHash != admin.PasswordHash {
		if _, delErr := s.tokens.Delete(ctx, meta.ID); delErr != nil {
			s.log.Warn("discard api token that raced a password change", "id", meta.ID, "err", delErr)
		}
		if err != nil {
			return IssuedToken{}, fmt.Errorf("recheck admin: %w", err)
		}
		return IssuedToken{}, ErrUnauthenticated // 密码刚被改，发出这个请求的会话随之失效
	}

	s.log.Info("api token created", "id", meta.ID)
	return IssuedToken{Token: token, APIToken: meta}, nil
}

// ListTokens 按创建时间从新到旧列出所有令牌的元数据。
func (s *Service) ListTokens(ctx context.Context) ([]APIToken, error) {
	tokens, err := s.tokens.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("list api tokens: %w", err)
	}
	return tokens, nil
}

// RevokeToken 撤销令牌。每次鉴权都直接查库，所以撤销后的下一个请求就会失败。
func (s *Service) RevokeToken(ctx context.Context, id int64) error {
	deleted, err := s.tokens.Delete(ctx, id)
	if err != nil {
		return fmt.Errorf("revoke api token: %w", err)
	}
	if !deleted {
		return ErrTokenNotFound
	}
	s.log.Info("api token revoked", "id", id)
	return nil
}

// AuthenticateToken 用 Authorization: Bearer 里的令牌换取调用方身份。无效时返回 ErrUnauthenticated。
// 与 Authenticate（会话）并列，由 httpapi 的同一个入口按请求头选择。
func (s *Service) AuthenticateToken(ctx context.Context, token string) (Principal, error) {
	if !strings.HasPrefix(token, TokenPrefix) {
		return Principal{}, ErrUnauthenticated // 不是我们签发的格式：省一次查库
	}
	t, ok, err := s.tokens.GetByHash(ctx, hashToken(token))
	if err != nil {
		return Principal{}, fmt.Errorf("load api token: %w", err)
	}
	if !ok {
		return Principal{}, ErrUnauthenticated
	}
	if now := s.now(); t.LastUsedAt.IsZero() || now.Sub(t.LastUsedAt) >= tokenTouchInterval {
		if err := s.tokens.Touch(ctx, t.ID, now); err != nil {
			s.log.Warn("update api token last used", "id", t.ID, "err", err) // 请求本身仍然有效
		}
	}
	return Principal{Kind: KindToken, TokenID: t.ID}, nil
}
