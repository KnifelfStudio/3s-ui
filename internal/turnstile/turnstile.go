// Package turnstile 是登录页的 Cloudflare Turnstile 人机验证：站点密钥与秘密密钥的存取（秘密密钥只写不读），
// 以及向 Cloudflare 校验浏览器给出的一次性令牌。两个密钥都配了才算开启；没配时登录完全不受影响。
package turnstile

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/store"
)

// settings 表里这两项的键。秘密密钥经主密钥加密后以 base64 存放。
const (
	keySite   = "login.turnstile.site_key"
	keySecret = "login.turnstile.secret"

	sealContext = "turnstile" // 加密时绑定的上下文：别处的密文挪过来打不开

	// DefaultVerifyURL 是 Cloudflare 的校验接口。
	DefaultVerifyURL = "https://challenges.cloudflare.com/turnstile/v0/siteverify"

	maxKeyLen = 256
	// maxTokenLen 是浏览器给出的令牌的长度上限（Cloudflare 文档：最长 2048 字符）。超出的一定是伪造的，
	// 不必拿去打扰 Cloudflare：这个接口不需要登录，每个令牌都会换来一次对外请求。
	maxTokenLen = 2048
)

// ErrFailed 表示令牌缺失、无效、过期或已被用过：令牌只能校验一次。
var ErrFailed = errors.New("human verification failed")

// UnavailableError 表示没能得到 Cloudflare 的答复（网络、超时、对方出错），与"令牌无效"区分开。
type UnavailableError struct{ Err error }

func (e *UnavailableError) Error() string {
	return "cannot reach Cloudflare Turnstile: " + e.Err.Error()
}
func (e *UnavailableError) Unwrap() error { return e.Err }

// 开启之前要先具备的条件（Config.Missing 报告还缺哪些）。
const (
	NeedPanelHTTPS = "panel_https" // 面板自己要在用 TLS 对外服务
	NeedPublicURL  = "public_url"  // 设置里要有"面板对外地址"，且主机是域名：Turnstile 的 Widget 绑定域名，不认 IP
)

// PrerequisiteError 表示开启的前提还没满足；Missing 是还缺的条件（上面的常量）。
type PrerequisiteError struct{ Missing []string }

func (e *PrerequisiteError) Error() string {
	return "human verification needs panel HTTPS and a panel public URL with a domain name first (missing: " + strings.Join(e.Missing, ", ") + ")"
}

// InputError 表示提交的密钥不合法，Msg 可以直接给用户看。
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }

// Store 是读写设置所需的最小能力，*store.Settings 满足。
type Store interface {
	Get(ctx context.Context, key string) (string, error)
	Set(ctx context.Context, key, value string) error
}

// Sealer 加解密秘密密钥，由 *secret.Box 实现。
type Sealer interface {
	Seal(plaintext, aad []byte) ([]byte, error)
	Open(sealed, aad []byte) ([]byte, error)
}

// Config 是 Service 的依赖。
type Config struct {
	Store   Store
	Secrets Sealer
	// HTTP 与 VerifyURL 缺省为带超时的客户端与 Cloudflare 的地址；测试换成假的服务。
	HTTP      *http.Client
	VerifyURL string
	// Missing 返回开启前还缺的条件，nil 或空表示都满足。turnstile 不认识面板 HTTPS 与设置，由 app 接上。
	// 只在保存时检查：已经开启的，之后关掉 TLS 或改了域名不会把登录页锁死。
	Missing func(ctx context.Context) ([]string, error)
}

// Service 保存密钥并校验令牌。
type Service struct{ cfg Config }

func NewService(cfg Config) (*Service, error) {
	if cfg.Store == nil || cfg.Secrets == nil {
		return nil, errors.New("turnstile: Store and Secrets are required")
	}
	if cfg.HTTP == nil {
		cfg.HTTP = &http.Client{Timeout: 10 * time.Second}
	}
	if cfg.VerifyURL == "" {
		cfg.VerifyURL = DefaultVerifyURL
	}
	return &Service{cfg: cfg}, nil
}

// Status 是当前的配置。秘密密钥不在其中：它只写不读。
type Status struct {
	SiteKey string
	// Enabled 为 true 时登录必须带通过校验的令牌。
	Enabled bool
}

func (s *Service) get(ctx context.Context, key string) (string, error) {
	v, err := s.cfg.Store.Get(ctx, key)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	return v, err
}

func (s *Service) Status(ctx context.Context) (Status, error) {
	site, err := s.get(ctx, keySite)
	if err != nil {
		return Status{}, err
	}
	sealed, err := s.get(ctx, keySecret)
	if err != nil {
		return Status{}, err
	}
	return Status{SiteKey: site, Enabled: site != "" && sealed != ""}, nil
}

// secret 解出秘密密钥；没配时返回空串。
func (s *Service) secret(ctx context.Context) (string, error) {
	enc, err := s.get(ctx, keySecret)
	if err != nil || enc == "" {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		return "", fmt.Errorf("turnstile secret: %w", err)
	}
	plain, err := s.cfg.Secrets.Open(raw, []byte(sealContext))
	if err != nil {
		return "", fmt.Errorf("turnstile secret: %w", err)
	}
	return string(plain), nil
}

// Missing 是开启人机验证前还缺的条件，都满足时为空。
func (s *Service) Missing(ctx context.Context) ([]string, error) {
	if s.cfg.Missing == nil {
		return nil, nil
	}
	return s.cfg.Missing(ctx)
}

// Save 保存两个密钥并开启。前提没满足（见 Missing）时返回 *PrerequisiteError，什么也不写。secret 为空表示沿用已保存的那一个（秘密密钥只写不读，前端没法回填）；
// 没有已保存的又不给，就是输入错误。保存前先向 Cloudflare 试一次：它对一个假令牌的答复能分清
// "秘密密钥不对"与"只是令牌不对"，填错了当场报错，而不是等到登录页再也通不过。
// 站点密钥是否与它配对无从验证，写错了登录页的组件会加载不出来；那时在服务器上运行 reset-admin 可以关掉它。
func (s *Service) Save(ctx context.Context, siteKey, secret string) error {
	missing, err := s.Missing(ctx)
	if err != nil {
		return err
	}
	if len(missing) > 0 {
		return &PrerequisiteError{Missing: missing}
	}
	siteKey, secret = strings.TrimSpace(siteKey), strings.TrimSpace(secret)
	if err := checkKey("site key", siteKey); err != nil {
		return err
	}
	if secret == "" {
		var err error
		if secret, err = s.secret(ctx); err != nil {
			return err
		}
		if secret == "" {
			return &InputError{Msg: "secret key is required"}
		}
	} else if err := checkKey("secret key", secret); err != nil {
		return err
	}

	codes, err := s.siteverify(ctx, secret, "probe", netip.Addr{})
	if err != nil {
		return &InputError{Msg: "cannot check the secret key with Cloudflare: " + err.Error()}
	}
	if slices.Contains(codes.errors, "invalid-input-secret") {
		return &InputError{Msg: "Cloudflare rejected the secret key"}
	}

	sealed, err := s.cfg.Secrets.Seal([]byte(secret), []byte(sealContext))
	if err != nil {
		return fmt.Errorf("seal turnstile secret: %w", err)
	}
	// 先写秘密再写站点密钥：Status 要两个都在才算开启，中途失败不会留下半开启的状态。
	if err := s.cfg.Store.Set(ctx, keySecret, base64.StdEncoding.EncodeToString(sealed)); err != nil {
		return err
	}
	return s.cfg.Store.Set(ctx, keySite, siteKey)
}

func checkKey(name, v string) error {
	switch {
	case v == "":
		return &InputError{Msg: name + " is required"}
	case len(v) > maxKeyLen || strings.ContainsFunc(v, func(r rune) bool { return r <= ' ' || r == 0x7f }):
		return &InputError{Msg: name + " is not valid"}
	}
	return nil
}

// Clear 关掉人机验证并清掉两个密钥。
func (s *Service) Clear(ctx context.Context) error {
	if err := s.cfg.Store.Set(ctx, keySecret, ""); err != nil {
		return err
	}
	return s.cfg.Store.Set(ctx, keySite, "")
}

// Verify 向 Cloudflare 校验 token。ip 是浏览器的真实地址，零值表示不告诉 Cloudflare。
// 令牌无效返回 ErrFailed；没得到答复返回 *UnavailableError。
func (s *Service) Verify(ctx context.Context, token string, ip netip.Addr) error {
	if token == "" || len(token) > maxTokenLen {
		return ErrFailed // 不必为一定会失败的请求去打扰 Cloudflare
	}
	secret, err := s.secret(ctx)
	if err != nil {
		return err
	}
	res, err := s.siteverify(ctx, secret, token, ip)
	if err != nil {
		return &UnavailableError{Err: err}
	}
	if !res.success {
		return ErrFailed
	}
	return nil
}

type verdict struct {
	success bool
	errors  []string
}

// siteverify 调一次校验接口。Cloudflare 对无效令牌也回 200（success=false），非 200 才是它那边出了问题。
func (s *Service) siteverify(ctx context.Context, secret, token string, ip netip.Addr) (verdict, error) {
	form := url.Values{"secret": {secret}, "response": {token}}
	if ip.IsValid() {
		form.Set("remoteip", ip.String())
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.VerifyURL, strings.NewReader(form.Encode()))
	if err != nil {
		return verdict{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := s.cfg.HTTP.Do(req)
	if err != nil {
		return verdict{}, errors.New("request failed") // 不带上 err：net/http 的错误里有完整 URL，没必要进用户可见的文字
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return verdict{}, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	var body struct {
		Success bool     `json:"success"`
		Errors  []string `json:"error-codes"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&body); err != nil {
		return verdict{}, errors.New("unreadable response")
	}
	return verdict{success: body.Success, errors: body.Errors}, nil
}
