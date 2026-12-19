package httpapi

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"

	"github.com/KnifelfStudio/cantabox/internal/auth"
)

const sessionCookieName = "panel_session"

// secureSessionCookieName 是经 HTTPS 访问时的会话 cookie 名，与 HTTP 的分开：浏览器不让 HTTP 页面覆盖
// 同名的 Secure cookie，也不在 HTTP 上带它。同一主机先走过 HTTPS（面板 HTTPS 关掉后会跳回 HTTP 端口）时，
// 若两边同名，HTTP 登录设下的 cookie 会被丢掉，登录"成功"后的第一个请求就 401、退回登录页。
// __Secure- 前缀要求带 Secure，浏览器会拒绝 HTTP 页面设它。
const secureSessionCookieName = "__Secure-panel_session"

// sessionCookieFor 返回本次请求该用的会话 cookie 名与 Secure 标志。
func sessionCookieFor(r *http.Request) (name string, secure bool) {
	if secureRequest(r) {
		return secureSessionCookieName, true
	}
	return sessionCookieName, false
}

// maxBodyBytes 限制 JSON 请求体大小。最大的是上传证书（证书链加私钥，几 KB），其余都很小。
const maxBodyBytes = 64 << 10

type accountResponse struct {
	Username string `json:"username"`
	// MustChange 为 true 时账号还是默认凭据，前端要先让管理员改掉它（其余端点此时都是 403）。
	MustChange bool `json:"must_change"`
}

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Code     string `json:"code"` // 两步验证码；未开启两步验证时忽略
}

type updateAccountRequest struct {
	Username    string `json:"username"`
	NewPassword string `json:"new_password"`
}

func (s *server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	issued, err := s.cfg.Auth.Login(r.Context(), clientIP(r), req.Username, req.Password, req.Code)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	must, err := s.cfg.Auth.MustChangeCredentials(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	name, secure := sessionCookieFor(r)
	http.SetCookie(w, &http.Cookie{
		Name:  name,
		Value: issued.Token,
		// 作用域限定在面板路径下：同域上的其他服务拿不到它。
		Path:     s.base,
		Expires:  issued.ExpiresAt,
		HttpOnly: true,
		// Strict 够用：HTML 外壳不需要登录，其后的 API 请求都是同站 fetch。
		SameSite: http.SameSiteStrictMode,
		Secure:   secure,
	})
	writeJSON(w, http.StatusOK, accountResponse{Username: req.Username, MustChange: must})
}

func (s *server) handleLogout(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if err := s.cfg.Auth.Logout(r.Context(), p); err != nil {
		s.writeError(w, r, err)
		return
	}
	name, secure := sessionCookieFor(r)
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Path:     s.base,
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   secure,
	})
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) handleGetAccount(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	username, err := s.cfg.Auth.Username(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	must, err := s.cfg.Auth.MustChangeCredentials(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, accountResponse{Username: username, MustChange: must})
}

func (s *server) handleUpdateAccount(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var req updateAccountRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	username, err := s.cfg.Auth.ChangeCredentials(r.Context(), p, auth.CredentialChange{NewUsername: req.Username, NewPassword: req.NewPassword})
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, accountResponse{Username: username})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields() // 拼错字段名要报错，而不是被悄悄忽略
	if err := dec.Decode(dst); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return &httpError{http.StatusRequestEntityTooLarge, "too_large", "request body is too large"}
		}
		return &httpError{http.StatusBadRequest, "bad_request", "request body is not valid JSON for this endpoint"}
	}
	return nil
}

// clientIP 取真实客户端地址。开启 PROXY protocol 时，监听器已经把 RemoteAddr
// 替换成了 PROXY 头里的来源，所以这里不需要（也不应该）去信任 X-Forwarded-For 之类可伪造的头。
func clientIP(r *http.Request) netip.Addr {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip, _ := netip.ParseAddr(host) // 解析失败得到零值地址，限速时它们共用一个桶
	return ip
}
