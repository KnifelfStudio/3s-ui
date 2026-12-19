package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/secret"
	"github.com/KnifelfStudio/cantabox/internal/store"
	"github.com/KnifelfStudio/cantabox/internal/turnstile"
)

const (
	cfSecret = "cf-good-secret"
	cfToken  = "cf-good-token"
)

// newTestTurnstile 是真实的服务与数据库，Cloudflare 那一端是假的：秘密密钥对、令牌对才算通过。
func newTestTurnstile(t *testing.T, db *store.DB, missing *[]string) *turnstile.Service {
	t.Helper()
	cf := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		switch {
		case r.Form.Get("secret") != cfSecret:
			_, _ = w.Write([]byte(`{"success":false,"error-codes":["invalid-input-secret"]}`))
		case r.Form.Get("response") != cfToken:
			_, _ = w.Write([]byte(`{"success":false,"error-codes":["invalid-input-response"]}`))
		default:
			_, _ = w.Write([]byte(`{"success":true}`))
		}
	}))
	t.Cleanup(cf.Close)
	box, err := secret.New(bytes.Repeat([]byte{3}, secret.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := turnstile.NewService(turnstile.Config{Store: store.NewSettings(db), Secrets: box, VerifyURL: cf.URL,
		Missing: func(context.Context) ([]string, error) { return *missing, nil }})
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func (hn *harness) putTurnstile(cookie *http.Cookie, siteKey, secret string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]string{"site_key": siteKey, "secret": secret})
	return hn.do("PUT", apiPath+"/account/turnstile", string(body), withCookie(cookie))
}

func TestTurnstileGate(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	if rec := hn.putTurnstile(cookie, "0xSITE", cfSecret); rec.Code != 200 {
		t.Fatalf("enable turnstile = %d %s", rec.Code, rec.Body)
	}

	tests := []struct {
		name     string
		password string
		opts     []reqOpt
		want     int
		wantCode string
	}{
		{"no token", hn.creds.Password, nil, 403, "challenge_failed"},
		{"bad token", hn.creds.Password, []reqOpt{withHeader(turnstileHeader, "stale")}, 403, "challenge_failed"},
		{"bad token and wrong password stays a challenge failure", "wrong-password", []reqOpt{withHeader(turnstileHeader, "stale")}, 403, "challenge_failed"},
		{"good token, wrong password", "wrong-password", []reqOpt{withHeader(turnstileHeader, cfToken)}, 401, "invalid_credentials"},
		{"good token", hn.creds.Password, []reqOpt{withHeader(turnstileHeader, cfToken)}, 200, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := hn.login(t, tt.password, tt.opts...)
			if rec.Code != tt.want {
				t.Fatalf("status = %d, body %s; want %d", rec.Code, rec.Body, tt.want)
			}
			if tt.wantCode != "" && errorCode(t, rec) != tt.wantCode {
				t.Errorf("code = %q, want %q", errorCode(t, rec), tt.wantCode)
			}
		})
	}
}

// 人机验证失败的请求不计入登录限速：机器人猜不了密码，也耗不掉管理员自己的额度。
func TestTurnstileFailureDoesNotConsumeLoginAttempts(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	if rec := hn.putTurnstile(cookie, "0xSITE", cfSecret); rec.Code != 200 {
		t.Fatalf("enable turnstile = %d %s", rec.Code, rec.Body)
	}
	for range 10 { // 测试里的限速器 3 次失败就封
		if rec := hn.login(t, "wrong-password"); rec.Code != 403 {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	}
	if rec := hn.login(t, hn.creds.Password, withHeader(turnstileHeader, cfToken)); rec.Code != 200 {
		t.Fatalf("login after the failed challenges = %d %s", rec.Code, rec.Body)
	}
}

func TestTurnstileOffByDefault(t *testing.T) {
	hn := newHarness(t)
	if rec := hn.login(t, hn.creds.Password); rec.Code != 200 {
		t.Fatalf("login without turnstile = %d %s", rec.Code, rec.Body)
	}
	rec := hn.do("GET", apiPath+"/auth/options", "")
	if rec.Code != 200 || decodeBody[map[string]string](t, rec)["turnstile_site_key"] != "" {
		t.Fatalf("options = %d %s", rec.Code, rec.Body)
	}
}

func TestTurnstileOptionsAndStatus(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	if rec := hn.putTurnstile(cookie, "0xSITE", cfSecret); rec.Code != 200 {
		t.Fatalf("enable = %d %s", rec.Code, rec.Body)
	}
	// 登录之前就能取到站点密钥；响应里任何地方都没有秘密密钥。
	rec := hn.do("GET", apiPath+"/auth/options", "")
	if got := decodeBody[map[string]string](t, rec)["turnstile_site_key"]; rec.Code != 200 || got != "0xSITE" {
		t.Fatalf("options = %d %s", rec.Code, rec.Body)
	}
	rec = hn.do("GET", apiPath+"/account/turnstile", "", withCookie(cookie))
	if rec.Code != 200 || bytes.Contains(rec.Body.Bytes(), []byte(cfSecret)) {
		t.Fatalf("status = %d %s", rec.Code, rec.Body)
	}
	if st := decodeBody[map[string]any](t, rec); st["enabled"] != true || st["site_key"] != "0xSITE" {
		t.Errorf("status = %v", st)
	}

	// 改站点密钥时不必重填秘密密钥。
	if rec := hn.putTurnstile(cookie, "0xOTHER", ""); rec.Code != 200 {
		t.Fatalf("change site key = %d %s", rec.Code, rec.Body)
	}
	if rec := hn.login(t, hn.creds.Password, withHeader(turnstileHeader, cfToken)); rec.Code != 200 {
		t.Fatalf("login after changing the site key = %d %s", rec.Code, rec.Body)
	}

	if rec := hn.do("DELETE", apiPath+"/account/turnstile", "{}", withCookie(cookie)); rec.Code != 204 {
		t.Fatalf("disable = %d %s", rec.Code, rec.Body)
	}
	if rec := hn.login(t, hn.creds.Password); rec.Code != 200 {
		t.Fatalf("login after disabling = %d %s", rec.Code, rec.Body)
	}
}

func TestTurnstileSaveValidation(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	tests := []struct {
		name         string
		site, secret string
	}{
		{"wrong secret", "0xSITE", "nope"},
		{"no secret yet", "0xSITE", ""},
		{"no site key", "", cfSecret},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := hn.putTurnstile(cookie, tt.site, tt.secret)
			if rec.Code != 400 || errorCode(t, rec) != "invalid_input" {
				t.Fatalf("status = %d %s", rec.Code, rec.Body)
			}
		})
	}
	// 一次也没存成功：登录仍然不要人机验证。
	if rec := hn.login(t, hn.creds.Password); rec.Code != 200 {
		t.Fatalf("login = %d %s", rec.Code, rec.Body)
	}
}

func TestTurnstileNeedsPanelHTTPSAndDomain(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	*hn.turnMissing = []string{"panel_https", "public_url"}

	rec := hn.putTurnstile(cookie, "0xSITE", cfSecret)
	if rec.Code != 409 || errorCode(t, rec) != "turnstile_prerequisites" {
		t.Fatalf("enable without prerequisites = %d %s", rec.Code, rec.Body)
	}
	rec = hn.do("GET", apiPath+"/account/turnstile", "", withCookie(cookie))
	st := decodeBody[struct {
		Enabled bool     `json:"enabled"`
		Missing []string `json:"missing"`
	}](t, rec)
	if st.Enabled || len(st.Missing) != 2 {
		t.Errorf("status = %+v", st)
	}

	*hn.turnMissing = nil
	rec = hn.do("GET", apiPath+"/account/turnstile", "", withCookie(cookie))
	if !bytes.Contains(rec.Body.Bytes(), []byte(`"missing":[]`)) {
		t.Errorf("status body = %s; want an empty missing list, not null", rec.Body)
	}
	if rec := hn.putTurnstile(cookie, "0xSITE", cfSecret); rec.Code != 200 {
		t.Fatalf("enable with prerequisites = %d %s", rec.Code, rec.Body)
	}
}

// 带着任意令牌的匿名请求每个都会换来一次对 Cloudflare 的请求：同一来源超过限额就直接 429，不再外呼。
func TestTurnstileVerifyIsRateLimited(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	if rec := hn.putTurnstile(cookie, "0xSITE", cfSecret); rec.Code != 200 {
		t.Fatalf("enable turnstile = %d %s", rec.Code, rec.Body)
	}
	var limited bool
	for i := 0; i < 12; i++ {
		rec := hn.login(t, hn.creds.Password, withHeader(turnstileHeader, "stale"))
		if rec.Code == http.StatusTooManyRequests {
			limited = true
			if errorCode(t, rec) != "rate_limited" {
				t.Errorf("code = %q, want rate_limited", errorCode(t, rec))
			}
			break
		}
	}
	if !limited {
		t.Error("12 bad tokens in a row were never rate limited")
	}
	// 没带令牌的请求不走 Cloudflare，照常是 challenge_failed，也不被计入。
	if rec := hn.login(t, hn.creds.Password); errorCode(t, rec) == "" {
		t.Errorf("tokenless login = %d %s", rec.Code, rec.Body)
	}
}
