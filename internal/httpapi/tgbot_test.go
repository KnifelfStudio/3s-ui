package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/tgbot"
)

type noCore struct{}

func (noCore) Status(context.Context) tgbot.CoreStatus { return tgbot.CoreStatus{} }

func TestTgBotRoutes(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	_, token := hn.createToken(t, cookie, "ci")

	for _, r := range []struct{ method, body string }{{"GET", ""}, {"PUT", `{"enabled":false}`}} {
		if rec := hn.do(r.method, apiPath+"/tgbot", r.body); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s without auth = %d", r.method, rec.Code)
		}
		if rec := hn.do(r.method, apiPath+"/tgbot", r.body, withBearer(token)); rec.Code != http.StatusForbidden || errorCode(t, rec) != "session_required" {
			t.Errorf("%s with a token = %d %s", r.method, rec.Code, rec.Body)
		}
	}

	rec := hn.do("GET", apiPath+"/tgbot", "", withCookie(cookie))
	if v := decodeBody[tgbotResponse](t, rec); rec.Code != http.StatusOK || v.Enabled || v.TokenReady || v.MaxAllowed != 5 || v.AllowedChatIDs == nil || v.Status.State != "off" {
		t.Fatalf("GET = %d %s", rec.Code, rec.Body)
	}
	put := func(body map[string]any, opts ...reqOpt) *httptest.ResponseRecorder {
		b, _ := json.Marshal(body)
		return hn.do("PUT", apiPath+"/tgbot", string(b), append([]reqOpt{withCookie(cookie)}, opts...)...)
	}
	// 通知里还没有 Token：打开是 400 notify_not_configured。
	if rec := put(map[string]any{"enabled": true, "allowed_chat_ids": []int64{42}}); rec.Code != http.StatusBadRequest || errorCode(t, rec) != "notify_not_configured" {
		t.Errorf("enable without a token = %d %s", rec.Code, rec.Body)
	}
	saveNotify := map[string]any{"enabled": true, "channel": "telegram", "config": map[string]string{"bot_token": tgToken, "chat_id": "42"}, "cooldown_minutes": 30}
	b, _ := json.Marshal(saveNotify)
	if rec := hn.do("PUT", apiPath+"/notify", string(b), withCookie(cookie)); rec.Code != http.StatusOK {
		t.Fatalf("save notify = %d %s", rec.Code, rec.Body)
	}
	// 群组 id、超过 5 个、空名单都是 400。
	for _, ids := range [][]int64{{-100123}, {1, 2, 3, 4, 5, 6}, {}} {
		if rec := put(map[string]any{"enabled": true, "allowed_chat_ids": ids}); rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_input" {
			t.Errorf("ids %v = %d %s", ids, rec.Code, rec.Body)
		}
	}
	rec = put(map[string]any{"enabled": true, "allowed_chat_ids": []int64{42, 7}})
	v := decodeBody[tgbotResponse](t, rec)
	if rec.Code != http.StatusOK || !v.Enabled || !v.TokenReady || len(v.AllowedChatIDs) != 2 || v.AllowedChatIDs[0] != 7 || v.Status.State != "starting" {
		t.Fatalf("enable = %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "SECRET") {
		t.Errorf("the bot token is in the response: %s", rec.Body)
	}
	if rec := put(map[string]any{"enabled": true, "allowed_chat_ids": []int64{42}}); rec.Code != http.StatusOK {
		t.Errorf("remove = %d %s", rec.Code, rec.Body)
	}
	if rec := put(map[string]any{"enabled": false, "allowed_chat_ids": []int64{42}}); rec.Code != http.StatusOK || decodeBody[tgbotResponse](t, rec).Status.State != "off" {
		t.Errorf("disable = %d %s", rec.Code, rec.Body)
	}
}
