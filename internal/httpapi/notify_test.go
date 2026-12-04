package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const tgToken = "123456:AAAAAAAAAAAAAAAAAAAAAAAAAAA-SECRET"

func TestNotifyRoutes(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	_, token := hn.createToken(t, cookie, "ci")

	for _, r := range []struct{ method, path, body string }{
		{"GET", "/notify", ""},
		{"PUT", "/notify", `{"channel":"telegram","cooldown_minutes":30}`},
		{"POST", "/notify/test", "{}"},
	} {
		if rec := hn.do(r.method, apiPath+r.path, r.body); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without auth = %d", r.method, r.path, rec.Code)
		}
		if rec := hn.do(r.method, apiPath+r.path, r.body, withBearer(token)); rec.Code != http.StatusForbidden || errorCode(t, rec) != "session_required" {
			t.Errorf("%s %s with a token = %d %s", r.method, r.path, rec.Code, rec.Body)
		}
	}

	rec := hn.do("GET", apiPath+"/notify", "", withCookie(cookie))
	got := decodeBody[notifyResponse](t, rec)
	if rec.Code != http.StatusOK || got.Configured || got.Enabled || got.Channel != "telegram" || len(got.Kinds) != 10 || len(got.Channels) != 1 ||
		len(got.Channels[0].Fields) != 2 || !got.Channels[0].Fields[0].Secret || got.Channels[0].Help == "" ||
		!got.Events["resource.cpu"].Enabled || got.Events["resource.cpu"].Threshold[0] != 90 || got.Kinds[0].Threshold == nil || got.Kinds[3].Threshold != nil {
		t.Fatalf("GET = %d %+v", rec.Code, got)
	}
	if rec := hn.do("POST", apiPath+"/notify/test", "{}", withCookie(cookie)); rec.Code != http.StatusBadRequest || errorCode(t, rec) != "notify_not_configured" {
		t.Errorf("test before saving = %d %s", rec.Code, rec.Body)
	}

	put := func(body map[string]any, opts ...reqOpt) *httptest.ResponseRecorder {
		b, _ := json.Marshal(body)
		return hn.do("PUT", apiPath+"/notify", string(b), append([]reqOpt{withCookie(cookie)}, opts...)...)
	}
	cfg := map[string]any{"enabled": true, "channel": "telegram", "config": map[string]string{"bot_token": tgToken, "chat_id": "42"}, "cooldown_minutes": 30, "recovery": true}
	// 格式不对：400。
	bad := map[string]any{"channel": "telegram", "config": map[string]string{"bot_token": "nope", "chat_id": "42"}, "cooldown_minutes": 30}
	if rec := put(bad); rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_input" {
		t.Errorf("bad token = %d %s", rec.Code, rec.Body)
	}
	rec = put(cfg)
	if rec.Code != http.StatusOK {
		t.Fatalf("save = %d %s", rec.Code, rec.Body)
	}
	// Token 绝不回显，只有"已设置"。
	for _, r := range []*httptest.ResponseRecorder{rec, hn.do("GET", apiPath+"/notify", "", withCookie(cookie))} {
		if strings.Contains(r.Body.String(), "SECRET") {
			t.Errorf("the token is in the response: %s", r.Body)
		}
		v := decodeBody[notifyResponse](t, r)
		if !v.Configured || !v.Enabled || !v.Set["bot_token"] || v.Config["chat_id"] != "42" {
			t.Errorf("response = %+v", v)
		}
	}

	// 只改开关、阈值、冷却，Token 留空：保持原值。
	rulesOnly := map[string]any{"enabled": true, "channel": "telegram", "config": map[string]string{"chat_id": "42"}, "cooldown_minutes": 10, "recovery": false,
		"events": map[string]any{"resource.cpu": map[string]any{"enabled": false, "threshold": []int{70}}, "cert.expiring": map[string]any{"enabled": true, "threshold": []int{3, 21}}}}
	rec = put(rulesOnly)
	if v := decodeBody[notifyResponse](t, rec); rec.Code != http.StatusOK || v.CooldownMinutes != 10 || v.Recovery || v.Events["resource.cpu"].Enabled ||
		v.Events["resource.cpu"].Threshold[0] != 70 || len(v.Events["cert.expiring"].Threshold) != 2 || v.Events["cert.expiring"].Threshold[0] != 21 {
		t.Errorf("rules-only = %d %s", rec.Code, rec.Body)
	}
	if rec := put(map[string]any{"channel": "telegram", "config": map[string]string{"chat_id": "42"}, "cooldown_minutes": 0}); rec.Code != http.StatusBadRequest {
		t.Errorf("cooldown 0 = %d", rec.Code)
	}

	// 测试消息：发到假 Bot API，Token 在路径里；一分钟内第二次 429。
	rec = hn.do("POST", apiPath+"/notify/test", "{}", withCookie(cookie))
	if rec.Code != http.StatusOK || decodeBody[notifyResponse](t, rec).Status.Sent != 1 {
		t.Fatalf("test = %d %s", rec.Code, rec.Body)
	}
	if paths := hn.telegram.got(); len(paths) != 1 || paths[0] != "/bot"+tgToken+"/sendMessage" {
		t.Errorf("bot api got %v", paths)
	}
	rec = hn.do("POST", apiPath+"/notify/test", "{}", withCookie(cookie))
	if rec.Code != http.StatusTooManyRequests || errorCode(t, rec) != "rate_limited" || rec.Header().Get("Retry-After") != "60" {
		t.Errorf("second test = %d %s %v", rec.Code, rec.Body, rec.Header())
	}
	hn.clock.Advance(time.Minute)
	if rec := hn.do("POST", apiPath+"/notify/test", "{}", withCookie(cookie)); rec.Code != http.StatusOK {
		t.Errorf("test after a minute = %d %s", rec.Code, rec.Body)
	}
}
