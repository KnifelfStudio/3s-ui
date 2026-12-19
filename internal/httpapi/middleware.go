package httpapi

import (
	"mime"
	"net/http"
	"strings"

	"github.com/KnifelfStudio/cantabox/internal/auth"
)

// contentSecurityPolicy 只放行面板自己的资源，外加登录页的 Cloudflare Turnstile（脚本、iframe 与它的网络请求）。
// style-src 要 'unsafe-inline'：界面库（弹层、toast）会在运行时往页面里写 <style>；脚本不开 'unsafe-inline'，所以注入的内联脚本不会执行。
// img/font 的 data: 是构建时内联进去的小资源与二维码，blob: 是前端生成的图片。
const contentSecurityPolicy = "default-src 'self'; " +
	"script-src 'self' https://challenges.cloudflare.com; " +
	"style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data: blob:; font-src 'self' data:; " +
	"connect-src 'self' https://challenges.cloudflare.com; " +
	"frame-src https://challenges.cloudflare.com; " +
	"object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'"

// securityHeaders 给所有响应加上基础防护头。no-referrer 尤其重要：
// 面板路径就是 URL 的一部分，不能经 Referer 泄露给外部链接。
//
// 没加 HSTS：它按主机名生效、不分端口，面板的 HTTPS 与明文共用一个端口、又随证书的有无切换（证书过期或删掉就退回明文），
// 一旦在这个主机名上发过 HSTS，同一主机名上的 HTTP 访问（包括面板自己的端口与订阅）会被浏览器长期拒绝。
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		next.ServeHTTP(w, r)
	})
}

// requireJSON 要求会改变状态的请求带 Content-Type: application/json。HTML 表单和
// 跨站的"简单请求"发不出这种类型（带它的跨站 fetch 会触发 CORS 预检，而我们不放行），
// 所以这是一道几乎零成本的 CSRF 防护，与 SameSite=Strict 互为补充。
func requireJSON(s *server, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
				s.writeError(w, r, &httpError{http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json"})
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

type authedHandler func(w http.ResponseWriter, r *http.Request, p auth.Principal)

// guard 描述一个端点的准入条件。
type guard struct {
	session bool // 只认登录会话，拒绝 API Token（403 session_required）
	pending bool // 账号还是默认凭据时也放行：只有改账号、读账号与登出需要
}

// require 只放行满足 g 的请求：未鉴权 401；账号还没改掉默认凭据（见 auth.Admin.MustChange）时，
// 除 g.pending 的端点外一律 403 credentials_change_required——默认的 admin/admin 是公开的，
// 在换掉之前不让它碰任何别的东西（令牌也一样）。
func (s *server) require(g guard, h authedHandler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, err := s.authenticate(r)
		if err != nil {
			s.writeError(w, r, err)
			return
		}
		if g.session && p.Kind != auth.KindSession {
			s.writeError(w, r, auth.ErrSessionRequired)
			return
		}
		if !g.pending {
			must, err := s.cfg.Auth.MustChangeCredentials(r.Context())
			if err != nil {
				s.writeError(w, r, err)
				return
			}
			if must {
				s.writeError(w, r, auth.ErrCredentialsChangeRequired)
				return
			}
		}
		h(w, r, p)
	})
}

// requireAuth 放行已鉴权的请求（会话或令牌）。
func (s *server) requireAuth(h authedHandler) http.Handler { return s.require(guard{}, h) }

// requireSession 只放行登录会话，拒绝 API Token（403 session_required）。凡是能接管面板或铸造新凭据的端点
// （改账号、两步验证、令牌管理）都必须用它：泄露的令牌不能借这些端点升级成永久的完全控制。
// 令牌与会话的区分只在这一处：新增这类端点时用 requireSession 注册；其余端点用 requireAuth，两种身份都可以。
func (s *server) requireSession(h authedHandler) http.Handler {
	return s.require(guard{session: true}, h)
}

// uploadHeader 是 multipart 上传端点要求的自定义请求头（值不限，只要有）。
const uploadHeader = "X-Requested-With"

// requireXHR 给注册在 requireJSON 之外的上传端点补上 CSRF 防护：multipart 是跨站表单也能发的"简单请求"，
// 而自定义请求头只能由脚本设置，跨源的页面设了它就要先过 CORS 预检（面板不放行）。
// SameSite=Strict 的会话 cookie 挡得住跨站，挡不住同主机另一个端口上的页面（算同站）。
func (s *server) requireXHR(h authedHandler) authedHandler {
	return func(w http.ResponseWriter, r *http.Request, p auth.Principal) {
		if r.Header.Get(uploadHeader) == "" {
			s.writeError(w, r, &httpError{http.StatusBadRequest, "bad_request", "missing " + uploadHeader + " header"})
			return
		}
		h(w, r, p)
	}
}

// authenticate 是"请求 → 调用方身份"的唯一入口：Authorization: Bearer <API Token> 或会话 cookie。
//
// 带了 Bearer 凭据就只认它，令牌无效（或头本身不合格）直接 401，不退回去看 cookie：
// 否则撤销令牌之后，带着旧令牌的请求会因为浏览器里恰好有一个会话而继续成功，结果随环境而变。
// 其他方案（例如反向代理做 Basic 认证时浏览器在每个请求上带的 Authorization: Basic）不是给面板的，
// 直接忽略、照常看 cookie；若拒绝它们，登录后的第一个请求就会 401，前端回登录页，死循环。
func (s *server) authenticate(r *http.Request) (auth.Principal, error) {
	if token, ok := bearerToken(r.Header.Values("Authorization")); ok {
		if token == "" {
			return auth.Principal{}, auth.ErrUnauthenticated
		}
		return s.cfg.Auth.AuthenticateToken(r.Context(), token)
	}
	name, _ := sessionCookieFor(r)
	c, err := r.Cookie(name)
	if err != nil {
		return auth.Principal{}, auth.ErrUnauthenticated
	}
	return s.cfg.Auth.Authenticate(r.Context(), c.Value)
}

// bearerToken 判断请求是否走令牌路径并取出令牌。方案名不区分大小写（RFC 7235）；
// ok=false 表示没有 Bearer 头（没有 Authorization 或只有别的方案），调用方应改看 cookie。
// ok=true 且 token 为空表示头不合格：空令牌，或有多个 Authorization 头——一旦其中有 Bearer，
// 多个头就是歧义，不挑一个而是拒绝。
func bearerToken(headers []string) (token string, ok bool) {
	for _, h := range headers {
		if scheme, _, _ := strings.Cut(h, " "); strings.EqualFold(scheme, "Bearer") {
			ok = true
		}
	}
	if !ok || len(headers) != 1 {
		return "", ok
	}
	_, token, _ = strings.Cut(headers[0], " ")
	return strings.TrimSpace(token), true
}

// secureRequest 判断请求在浏览器那一侧是否走了 HTTPS，决定 cookie 是否加 Secure。
// 面板自己监听明文 HTTP，TLS 终止在前面的代理上，所以除了 r.TLS 还认 X-Forwarded-Proto。
// 这个头可以被伪造，但伪造只会让 cookie 带上 Secure（更严格），伤不到别人，因此无需限定可信代理。
// 注意工作在 TCP 层的转发不会加这个头；那种部署下 cookie 不带 Secure，
// 待"面板对外地址"设置（1.10）出现后可改为按它的协议判断。
func secureRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	proto, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Proto"), ",")
	return strings.EqualFold(strings.TrimSpace(proto), "https")
}
