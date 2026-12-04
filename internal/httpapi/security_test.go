package httpapi

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// totpAt 是测试里独立写的一份 TOTP（RFC 6238，SHA-1/6 位/30 秒），不复用 auth 包的实现：
// 两份实现互相印证，HTTP 测试也不必为此从 auth 导出任何东西。
func totpAt(t *testing.T, secret string, at time.Time) string {
	t.Helper()
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil {
		t.Fatalf("secret %q: %v", secret, err)
	}
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(at.Unix()/30))
	mac := hmac.New(sha1.New, key)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(sum[off:off+4])&0x7fffffff)%1_000_000)
}

const totpStep = 30 * time.Second

func withBearer(token string) reqOpt { return withHeader("Authorization", "Bearer "+token) }

func decodeBody[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("body %q: %v", rec.Body, err)
	}
	return v
}

// createToken 用会话 cookie 创建一个令牌，返回 id 与明文。
func (hn *harness) createToken(t *testing.T, cookie *http.Cookie, note string) (int64, string) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"note": note})
	rec := hn.do("POST", apiPath+"/tokens", string(body), withCookie(cookie))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create token = %d, body %s", rec.Code, rec.Body)
	}
	got := decodeBody[createdTokenResponse](t, rec)
	return got.ID, got.Token
}

// enableTwoFactor 走完 setup → enable，返回密钥。确认占用了当前这一步，所以随后把时钟推进一步。
func (hn *harness) enableTwoFactor(t *testing.T, cookie *http.Cookie) string {
	t.Helper()
	rec := hn.do("POST", apiPath+"/account/2fa/setup", `{}`, withCookie(cookie))
	if rec.Code != 200 {
		t.Fatalf("setup = %d, body %s", rec.Code, rec.Body)
	}
	secret := decodeBody[twoFactorSetupResponse](t, rec).Secret
	body, _ := json.Marshal(map[string]string{"code": totpAt(t, secret, hn.clock.Now())})
	if rec := hn.do("POST", apiPath+"/account/2fa/enable", string(body), withCookie(cookie)); rec.Code != http.StatusNoContent {
		t.Fatalf("enable = %d, body %s", rec.Code, rec.Body)
	}
	hn.clock.Advance(totpStep)
	return secret
}

func (hn *harness) loginWithCode(t *testing.T, password, code string, opts ...reqOpt) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"username": hn.creds.Username, "password": password, "code": code})
	return hn.do("POST", apiPath+"/auth/login", string(body), opts...)
}

// 令牌不能碰账号、两步验证、令牌管理：一个泄露的令牌既不能接管面板，也不能再铸造新令牌。
// 这里列出所有"只许会话"的端点；以后新增这类端点要加进这张表。
func TestSessionOnlyEndpointsRefuseAPITokens(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	tokenID, token := hn.createToken(t, cookie, "ci")

	// 令牌只是"持有者凭证"，不能当本人：这些端点即便请求体合法，令牌也不行。
	endpoints := []struct{ method, path, body string }{
		{"PUT", "/account", `{"new_password":"another-password"}`},
		{"POST", "/auth/logout", `{}`},
		{"GET", "/account/2fa", ``},
		{"POST", "/account/2fa/setup", `{}`},
		{"POST", "/account/2fa/enable", `{"code":"123456"}`},
		{"POST", "/account/2fa/disable", `{}`},
		{"GET", "/tokens", ``},
		{"POST", "/tokens", `{"note":"minted by a token"}`},
		{"DELETE", "/tokens/" + fmt.Sprint(tokenID), `{}`},
		{"GET", "/settings", ``},
		{"PUT", "/settings", `{"core_binary_path":"/tmp/evil"}`},
		{"POST", "/share-links", `{}`},
		{"GET", "/panel-https", ``},
		{"PUT", "/panel-https", `{"cert_id":0}`},
	}
	for _, ep := range endpoints {
		t.Run(ep.method+" "+ep.path, func(t *testing.T) {
			rec := hn.do(ep.method, apiPath+ep.path, ep.body, withBearer(token))
			if rec.Code != http.StatusForbidden || errorCode(t, rec) != "session_required" {
				t.Fatalf("with a token: status = %d body %s, want 403 session_required", rec.Code, rec.Body)
			}
			if len(rec.Result().Cookies()) != 0 {
				t.Error("a refused token request set a cookie")
			}
		})
	}

	// 被拒绝的请求没有任何副作用。
	if rec := hn.do("GET", apiPath+"/account", "", withCookie(cookie)); rec.Code != 200 {
		t.Errorf("the session was affected: %d", rec.Code)
	}
	if rec := hn.login(t, hn.creds.Password, fromIP("192.0.2.80:1")); rec.Code != 200 {
		t.Errorf("the password was changed by a token: %d", rec.Code)
	}
	if rec := hn.do("GET", apiPath+"/account/2fa", "", withCookie(cookie)); decodeBody[twoFactorStatusResponse](t, rec).Enabled {
		t.Error("a token switched two-factor on")
	}
	list := decodeBody[[]tokenResponse](t, hn.do("GET", apiPath+"/tokens", "", withCookie(cookie)))
	if len(list) != 1 || list[0].ID != tokenID {
		t.Errorf("token list = %+v, want only the original token (a token minted or revoked tokens)", list)
	}
	if rec := hn.do("GET", apiPath+"/account", "", withBearer(token)); rec.Code != 200 {
		t.Errorf("the token stopped working: %d", rec.Code)
	}

	// 同样的端点用会话访问是可以的（不是被误拦）。
	for _, ep := range endpoints[2:4] {
		if rec := hn.do(ep.method, apiPath+ep.path, ep.body, withCookie(cookie)); rec.Code != 200 {
			t.Errorf("%s %s with a session = %d, want 200", ep.method, ep.path, rec.Code)
		}
	}
}

// Bearer 与 cookie 走同一个鉴权入口；带了 Bearer 凭据就只认它，无效时不退回 cookie；
// 其他方案（如反向代理加的 Basic）不是令牌，直接忽略、照常看 cookie。
func TestBearerAuthentication(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	id, token := hn.createToken(t, cookie, "ci")
	_, other := hn.createToken(t, cookie, "other")
	revokedID, revoked := hn.createToken(t, cookie, "revoked")
	if rec := hn.do("DELETE", apiPath+"/tokens/"+fmt.Sprint(revokedID), `{}`, withCookie(cookie)); rec.Code != http.StatusNoContent {
		t.Fatalf("revoke = %d", rec.Code)
	}

	t.Run("a valid token works on a normal API route", func(t *testing.T) {
		rec := hn.do("GET", apiPath+"/account", "", withBearer(token))
		if rec.Code != 200 || decodeBody[accountResponse](t, rec).Username != hn.creds.Username {
			t.Fatalf("status = %d body %s", rec.Code, rec.Body)
		}
		if len(rec.Result().Cookies()) != 0 {
			t.Error("a token request must not set a cookie")
		}
	})

	t.Run("scheme name is case-insensitive", func(t *testing.T) {
		for _, scheme := range []string{"bearer", "BEARER", "bEaReR"} {
			if rec := hn.do("GET", apiPath+"/account", "", withHeader("Authorization", scheme+" "+token)); rec.Code != 200 {
				t.Errorf("%s: status = %d, want 200", scheme, rec.Code)
			}
		}
	})

	// 每一种不合格的 Bearer 头，哪怕同时带着一个有效的会话 cookie，也必须 401——不能退回去用 cookie。
	t.Run("an invalid bearer never falls back to a valid cookie", func(t *testing.T) {
		tests := []struct {
			name    string
			headers []string
		}{
			{"unknown token", []string{"Bearer 3sui_" + strings.Repeat("A", 43)}},
			{"garbage", []string{"Bearer garbage"}},
			{"a session token used as a bearer", []string{"Bearer " + cookie.Value}},
			{"revoked token", []string{"Bearer " + revoked}},
			{"empty token", []string{"Bearer "}},
			{"scheme only", []string{"Bearer"}},
			{"two bearer headers, both valid", []string{"Bearer " + token, "Bearer " + other}},
			// 一旦有 Bearer，多个 Authorization 头就是歧义：不挑一个，直接拒绝。
			{"a bearer plus another scheme", []string{"Basic dXNlcjpwYXNz", "Bearer " + token}},
			{"a bearer, then another scheme", []string{"Bearer " + token, "Basic dXNlcjpwYXNz"}},
		}
		for _, tt := range tests {
			req := httptest.NewRequest("GET", apiPath+"/account", nil)
			req.AddCookie(cookie)
			req.Header["Authorization"] = tt.headers
			rec := httptest.NewRecorder()
			hn.h.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized || errorCode(t, rec) != "unauthorized" {
				t.Errorf("%s: status = %d body %s, want 401 unauthorized", tt.name, rec.Code, rec.Body)
			}
		}
		// 对照：同一个 cookie 不带 Authorization 头是好的。
		if rec := hn.do("GET", apiPath+"/account", "", withCookie(cookie)); rec.Code != 200 {
			t.Fatalf("control: cookie alone = %d", rec.Code)
		}
	})

	// 反向代理做 Basic 认证时，浏览器会在每个请求上带 Authorization: Basic——它不是给面板的，
	// 面板必须忽略它并照常用会话 cookie，否则登录后第一个请求就 401，前端回登录页，死循环。
	t.Run("a non-bearer scheme is ignored and the cookie decides", func(t *testing.T) {
		tests := []struct {
			name    string
			headers []string
		}{
			{"basic", []string{"Basic dXNlcjpwYXNz"}},
			{"basic, lowercase scheme", []string{"basic dXNlcjpwYXNz"}},
			{"digest", []string{`Digest username="u"`}},
			{"no scheme", []string{token}},
			{"empty header", []string{""}},
			{"two basic headers", []string{"Basic dXNlcjpwYXNz", "Basic b3RoZXI6cGFzcw=="}},
		}
		for _, tt := range tests {
			withCookieReq := httptest.NewRequest("GET", apiPath+"/account", nil)
			withCookieReq.AddCookie(cookie)
			withCookieReq.Header["Authorization"] = tt.headers
			rec := httptest.NewRecorder()
			hn.h.ServeHTTP(rec, withCookieReq)
			if rec.Code != 200 || decodeBody[accountResponse](t, rec).Username != hn.creds.Username {
				t.Errorf("%s with a valid cookie: status = %d body %s, want 200", tt.name, rec.Code, rec.Body)
			}

			bare := httptest.NewRequest("GET", apiPath+"/account", nil)
			bare.Header["Authorization"] = tt.headers
			rec = httptest.NewRecorder()
			hn.h.ServeHTTP(rec, bare)
			if rec.Code != http.StatusUnauthorized || errorCode(t, rec) != "unauthorized" {
				t.Errorf("%s without a cookie: status = %d body %s, want 401 unauthorized", tt.name, rec.Code, rec.Body)
			}
		}
	})

	t.Run("a valid token wins over a bad cookie", func(t *testing.T) {
		rec := hn.do("GET", apiPath+"/account", "", withBearer(token), withCookie(&http.Cookie{Name: sessionCookieName, Value: "forged"}))
		if rec.Code != 200 {
			t.Errorf("status = %d, want 200", rec.Code)
		}
	})

	// 令牌请求不豁免 1.3 的 JSON 要求：不放宽任何东西，脚本多带一个头即可。
	t.Run("mutating requests still need a JSON content type", func(t *testing.T) {
		req := httptest.NewRequest("POST", apiPath+"/tokens", strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "text/plain")
		rec := httptest.NewRecorder()
		hn.h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnsupportedMediaType {
			t.Errorf("status = %d, want 415", rec.Code)
		}
	})

	// 撤销后的下一个请求就 401，不论中间有没有别的请求；其他令牌不受影响。
	t.Run("revoking takes effect on the very next request", func(t *testing.T) {
		if rec := hn.do("GET", apiPath+"/account", "", withBearer(other)); rec.Code != 200 {
			t.Fatalf("before revoke = %d", rec.Code)
		}
		otherID := id + 1
		if rec := hn.do("DELETE", apiPath+"/tokens/"+fmt.Sprint(otherID), `{}`, withCookie(cookie)); rec.Code != http.StatusNoContent {
			t.Fatalf("revoke = %d body %s", rec.Code, rec.Body)
		}
		if rec := hn.do("GET", apiPath+"/account", "", withBearer(other), withCookie(cookie)); rec.Code != http.StatusUnauthorized {
			t.Errorf("revoked token = %d, want 401 (even with a valid cookie attached)", rec.Code)
		}
		if rec := hn.do("GET", apiPath+"/account", "", withBearer(token)); rec.Code != 200 {
			t.Errorf("another token = %d, want 200", rec.Code)
		}
	})
}

func TestTokenManagementOverHTTP(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)

	if rec := hn.do("GET", apiPath+"/tokens", "", withCookie(cookie)); rec.Body.String() != "[]\n" {
		t.Fatalf("empty list body = %q, want []", rec.Body)
	}

	body, _ := json.Marshal(map[string]string{"note": " nightly backup "})
	rec := hn.do("POST", apiPath+"/tokens", string(body), withCookie(cookie))
	if rec.Code != http.StatusCreated || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("create = %d (Cache-Control %q) body %s", rec.Code, rec.Header().Get("Cache-Control"), rec.Body)
	}
	created := decodeBody[createdTokenResponse](t, rec)
	if !strings.HasPrefix(created.Token, "3sui_") || created.Note != "nightly backup" || created.LastUsedAt != nil || created.ID == 0 {
		t.Errorf("created = %+v", created)
	}

	// 明文只出现这一次：列表里既没有它，也没有 token 这个字段。
	rec = hn.do("GET", apiPath+"/tokens", "", withCookie(cookie))
	if strings.Contains(rec.Body.String(), created.Token) || strings.Contains(rec.Body.String(), `"token"`) {
		t.Errorf("list leaks the token: %s", rec.Body)
	}
	if list := decodeBody[[]tokenResponse](t, rec); len(list) != 1 || list[0].Hint != created.Hint || list[0].LastUsedAt != nil {
		t.Errorf("list = %+v", list)
	}

	// 用过之后列表显示最近使用时间。
	hn.clock.Advance(time.Hour)
	if rec := hn.do("GET", apiPath+"/account", "", withBearer(created.Token)); rec.Code != 200 {
		t.Fatalf("use = %d", rec.Code)
	}
	list := decodeBody[[]tokenResponse](t, hn.do("GET", apiPath+"/tokens", "", withCookie(cookie)))
	if list[0].LastUsedAt == nil || !list[0].LastUsedAt.Equal(hn.clock.Now()) {
		t.Errorf("last_used_at = %v, want %v", list[0].LastUsedAt, hn.clock.Now())
	}

	tests := []struct {
		name       string
		method     string
		path, body string
		wantStatus int
		wantCode   string
	}{
		{"note too long", "POST", "/tokens", `{"note":"` + strings.Repeat("a", 65) + `"}`, 400, "invalid_input"},
		{"unknown field", "POST", "/tokens", `{"note":"x","scopes":["all"]}`, 400, "bad_request"},
		{"revoke unknown id", "DELETE", "/tokens/9999", `{}`, 404, "token_not_found"},
		{"revoke non-numeric id", "DELETE", "/tokens/abc", `{}`, 404, "token_not_found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := hn.do(tt.method, apiPath+tt.path, tt.body, withCookie(cookie))
			if rec.Code != tt.wantStatus || errorCode(t, rec) != tt.wantCode {
				t.Fatalf("status = %d body %s, want %d %s", rec.Code, rec.Body, tt.wantStatus, tt.wantCode)
			}
		})
	}
}

// 开启两步验证之后，登录必须带验证码。这是验收的核心：失败一律不发 cookie，
// 且"没带验证码"只在密码正确时才出现（不能拿它探测密码）。
func TestLoginRequiresTwoFactorCode(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)

	if rec := hn.do("GET", apiPath+"/account/2fa", "", withCookie(cookie)); decodeBody[twoFactorStatusResponse](t, rec).Enabled {
		t.Fatal("two-factor starts enabled")
	}
	// 只生成了密钥、还没确认：登录照旧。
	setup := hn.do("POST", apiPath+"/account/2fa/setup", `{}`, withCookie(cookie))
	secret := decodeBody[twoFactorSetupResponse](t, setup).Secret
	if uri, _ := url.Parse(decodeBody[twoFactorSetupResponse](t, setup).URI); uri.Query().Get("secret") != secret || uri.Scheme != "otpauth" {
		t.Errorf("setup uri = %q", decodeBody[twoFactorSetupResponse](t, setup).URI)
	}
	if rec := hn.login(t, hn.creds.Password, fromIP("192.0.2.81:1")); rec.Code != 200 {
		t.Fatalf("login while setup is pending = %d, want 200", rec.Code)
	}

	// 确认：错误的码被拒，正确的码开启。
	if rec := hn.do("POST", apiPath+"/account/2fa/enable", `{"code":"000000"}`, withCookie(cookie)); rec.Code != 400 || errorCode(t, rec) != "invalid_code" {
		t.Fatalf("enable with a wrong code = %d %s", rec.Code, rec.Body)
	}
	if rec := hn.do("GET", apiPath+"/account/2fa", "", withCookie(cookie)); decodeBody[twoFactorStatusResponse](t, rec).Enabled {
		t.Fatal("a wrong code enabled two-factor")
	}
	confirmCode := totpAt(t, secret, hn.clock.Now())
	if rec := hn.do("POST", apiPath+"/account/2fa/enable", fmt.Sprintf(`{"code":%q}`, confirmCode), withCookie(cookie)); rec.Code != http.StatusNoContent {
		t.Fatalf("enable = %d body %s", rec.Code, rec.Body)
	}
	hn.clock.Advance(totpStep)
	if rec := hn.do("POST", apiPath+"/account/2fa/setup", `{}`, withCookie(cookie)); rec.Code != 400 || errorCode(t, rec) != "invalid_input" {
		t.Errorf("setup while enabled = %d %s, want 400 invalid_input", rec.Code, rec.Body)
	}

	ip := func(n int) reqOpt { return fromIP(fmt.Sprintf("198.51.100.%d:1", n)) }
	tests := []struct {
		name       string
		password   string
		code       string
		wantStatus int
		wantCode   string
	}{
		{"password only", hn.creds.Password, "", 401, "totp_required"},
		{"wrong code", hn.creds.Password, "000000", 401, "invalid_credentials"},
		{"wrong password without a code does not reveal the second factor", "nope", "", 401, "invalid_credentials"},
		{"wrong password with a good code", "nope", totpAt(t, secret, hn.clock.Now()), 401, "invalid_credentials"},
		{"code that confirmed the setup (already used)", hn.creds.Password, confirmCode, 401, "invalid_credentials"},
		{"right password and code", hn.creds.Password, totpAt(t, secret, hn.clock.Now()), 200, ""},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := hn.loginWithCode(t, tt.password, tt.code, ip(10+i))
			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d body %s, want %d", rec.Code, rec.Body, tt.wantStatus)
			}
			if tt.wantStatus == 200 {
				sessionCookie(t, rec) // 成功才有 cookie
				return
			}
			if errorCode(t, rec) != tt.wantCode {
				t.Errorf("code = %q, want %q", errorCode(t, rec), tt.wantCode)
			}
			if len(rec.Result().Cookies()) != 0 {
				t.Error("a failed login set a cookie")
			}
		})
	}

	// 刚成功用过的验证码不能再用（重放）。
	replay := totpAt(t, secret, hn.clock.Now())
	if rec := hn.loginWithCode(t, hn.creds.Password, replay, ip(30)); rec.Code != 401 || errorCode(t, rec) != "invalid_credentials" {
		t.Errorf("replayed code = %d %s, want 401 invalid_credentials", rec.Code, rec.Body)
	}

	// 验证码错误与密码错误共用同一个限速：同一来源连续失败后 429，之后连正确的凭据也被拒。
	attacker := fromIP("203.0.113.77:1")
	hn.clock.Advance(totpStep)
	for i := 1; i <= 3; i++ {
		if rec := hn.loginWithCode(t, hn.creds.Password, "000000", attacker); rec.Code != 401 {
			t.Fatalf("wrong code #%d = %d, want 401", i, rec.Code)
		}
	}
	rec := hn.loginWithCode(t, hn.creds.Password, totpAt(t, secret, hn.clock.Now()), attacker)
	if rec.Code != http.StatusTooManyRequests || errorCode(t, rec) != "rate_limited" || rec.Header().Get("Retry-After") != "600" {
		t.Errorf("after 3 wrong codes: %d %s (Retry-After %q), want 429 rate_limited", rec.Code, rec.Body, rec.Header().Get("Retry-After"))
	}
}

func TestDisableTwoFactorOverHTTP(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	hn.enableTwoFactor(t, cookie)
	disable := func() *httptest.ResponseRecorder {
		return hn.do("POST", apiPath+"/account/2fa/disable", `{}`, withCookie(cookie))
	}

	if rec := disable(); rec.Code != http.StatusNoContent {
		t.Fatalf("disable = %d body %s", rec.Code, rec.Body)
	}
	if rec := hn.do("GET", apiPath+"/account/2fa", "", withCookie(cookie)); decodeBody[twoFactorStatusResponse](t, rec).Enabled {
		t.Error("still enabled")
	}
	// 之后登录不再要验证码。
	if rec := hn.login(t, hn.creds.Password); rec.Code != 200 {
		t.Errorf("login without a code after disabling = %d", rec.Code)
	}
	if rec := disable(); rec.Code != 400 || errorCode(t, rec) != "invalid_input" {
		t.Errorf("disable when off = %d %s, want 400 invalid_input", rec.Code, rec.Body)
	}
}

// 改用户名不是泄露补救，不动 API Token；改密码才撤销（见 TestChangeAccountFlow）。
func TestRenameKeepsAPITokens(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	_, token := hn.createToken(t, cookie, "ci")
	body, _ := json.Marshal(map[string]string{"username": "boss"})
	if rec := hn.do("PUT", apiPath+"/account", string(body), withCookie(cookie)); rec.Code != 200 {
		t.Fatalf("rename = %d %s", rec.Code, rec.Body)
	}
	if rec := hn.do("GET", apiPath+"/account", "", withBearer(token)); rec.Code != 200 {
		t.Errorf("the token after a rename = %d, want 200", rec.Code)
	}
}
