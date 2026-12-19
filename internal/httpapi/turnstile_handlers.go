package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/auth"
	"github.com/KnifelfStudio/cantabox/internal/turnstile"
)

// turnstileHeader 带浏览器里 Turnstile 组件给出的一次性令牌。放在请求头而不是登录的 JSON 里：
// 登录体不认识的字段会被拒绝，而这道关卡在读登录体之前，与登录的字段无关。
const turnstileHeader = "X-Turnstile-Token"

// TurnstileService 是登录页人机验证需要的能力，由 *turnstile.Service 实现。
type TurnstileService interface {
	Status(ctx context.Context) (turnstile.Status, error)
	Missing(ctx context.Context) ([]string, error)
	Save(ctx context.Context, siteKey, secret string) error
	Clear(ctx context.Context) error
	Verify(ctx context.Context, token string, ip netip.Addr) error
}

// loginOptionsResponse 是登录页在登录之前要知道的：要不要显示人机验证组件。站点密钥本来就是公开的（页面里就有）。
type loginOptionsResponse struct {
	// TurnstileSiteKey 为空表示没开启人机验证。
	TurnstileSiteKey string `json:"turnstile_site_key"`
}

type turnstileStatusResponse struct {
	SiteKey string `json:"site_key"`
	// Enabled 表示两个密钥都配了、登录要过人机验证。秘密密钥只写不读，响应里没有它。
	Enabled bool `json:"enabled"`
	// Missing 是开启之前还缺的条件（panel_https、public_url），都满足时是空数组。
	Missing []string `json:"missing"`
}

type turnstileRequest struct {
	SiteKey string `json:"site_key"`
	// Secret 为空表示沿用已保存的秘密密钥。
	Secret string `json:"secret"`
}

func (s *server) handleLoginOptions(w http.ResponseWriter, r *http.Request) {
	st, err := s.cfg.Turnstile.Status(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	resp := loginOptionsResponse{}
	if st.Enabled {
		resp.TurnstileSiteKey = st.SiteKey
	}
	writeJSON(w, http.StatusOK, resp)
}

// humanLimiter 限制每个来源向 Cloudflare 发起校验的频率。登录限速在这道关卡之后，管不到它；而带着任意令牌的匿名请求
// 每个都会换来一次对外请求（超时 10 秒），不限的话任何人都能借面板的出口刷 Cloudflare，把出口 IP 刷到被限流，
// 到时真正的管理员的校验也会失败。没带令牌的请求不会走到 Cloudflare，不计数。
// 宽松到管理员手滑重试不会碰到（一分钟 10 次），登录成功即清零。
func newHumanLimiter() *auth.Limiter {
	return auth.NewLimiter(auth.LimiterConfig{MaxFailures: 10, Lockout: time.Minute})
}

// requireHuman 包住登录：开启了人机验证就先校验令牌，通过才进登录。放在登录限速之前，所以没带令牌的机器人
// 既猜不了密码，也耗不掉真正管理员的限速额度。
func (s *server) requireHuman(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		st, err := s.cfg.Turnstile.Status(r.Context())
		if err != nil {
			s.writeError(w, r, err)
			return
		}
		if st.Enabled {
			token, ip := r.Header.Get(turnstileHeader), clientIP(r)
			if token != "" {
				if wait := s.humanLimit.Allow(ip); wait > 0 {
					s.writeError(w, r, &auth.RateLimitedError{RetryAfter: wait})
					return
				}
			}
			if err := s.cfg.Turnstile.Verify(r.Context(), token, ip); err != nil {
				s.writeError(w, r, err)
				return
			}
			s.humanLimit.Reset(ip)
		}
		next(w, r)
	}
}

func (s *server) handleGetTurnstile(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	st, err := s.cfg.Turnstile.Status(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	missing, err := s.cfg.Turnstile.Missing(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	if missing == nil {
		missing = []string{} // 空列表要编码成 []，不是 null
	}
	writeJSON(w, http.StatusOK, turnstileStatusResponse{SiteKey: st.SiteKey, Enabled: st.Enabled, Missing: missing})
}

func (s *server) handlePutTurnstile(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req turnstileRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	if err := s.cfg.Turnstile.Save(r.Context(), req.SiteKey, req.Secret); err != nil {
		s.writeError(w, r, err)
		return
	}
	s.handleGetTurnstile(w, r, auth.Principal{})
}

func (s *server) handleDeleteTurnstile(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if err := s.cfg.Turnstile.Clear(r.Context()); err != nil {
		s.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// turnstileError 把人机验证的失败映射成状态码；writeError 在 errors.go 里调它。
func turnstileError(err error) (status int, code, message string, ok bool) {
	var (
		in *turnstile.InputError
		un *turnstile.UnavailableError
		pr *turnstile.PrerequisiteError
	)
	switch {
	case errors.As(err, &pr):
		return http.StatusConflict, "turnstile_prerequisites", pr.Error(), true
	case errors.Is(err, turnstile.ErrFailed):
		return http.StatusForbidden, "challenge_failed", "human verification failed", true
	case errors.As(err, &un):
		return http.StatusBadGateway, "challenge_unavailable", "cannot reach Cloudflare Turnstile to verify", true
	case errors.As(err, &in):
		return http.StatusBadRequest, "invalid_input", in.Msg, true
	}
	return 0, "", "", false
}
