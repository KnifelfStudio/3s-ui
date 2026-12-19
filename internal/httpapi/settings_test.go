package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/settings"
	"github.com/KnifelfStudio/cantabox/internal/share"
	"github.com/KnifelfStudio/cantabox/internal/store"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

// testSettingsTx 把设置的写入放进数据库事务，与 app 里的 settingsTx 一样。
type testSettingsTx struct{ db *store.DB }

func (t testSettingsTx) InTx(ctx context.Context, fn func(settings.Writer) error) error {
	return t.db.WithTx(ctx, func(q store.Querier) error { return fn(store.NewSettings(q)) })
}

// fakeShare 记录收到的请求；链接的格式在 share 包里测，这里只关心 HTTP 层：谁能调、怎么转发。
type fakeShare struct {
	mu    sync.Mutex
	got   []share.Request
	reply []share.UserLinks
	err   error
}

func (f *fakeShare) Links(_ context.Context, req share.Request) ([]share.UserLinks, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = append(f.got, req)
	return f.reply, f.err
}

func (f *fakeShare) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.got)
}

func (hn *harness) getSettings(t *testing.T, cookie *http.Cookie) settingsResponse {
	t.Helper()
	rec := hn.do("GET", apiPath+"/settings", "", withCookie(cookie))
	if rec.Code != 200 {
		t.Fatalf("GET /settings = %d, body %s", rec.Code, rec.Body)
	}
	return decodeBody[settingsResponse](t, rec)
}

func (hn *harness) putSettings(cookie *http.Cookie, req settingsRequest) *httptest.ResponseRecorder {
	body, _ := json.Marshal(req)
	return hn.do("PUT", apiPath+"/settings", string(body), withCookie(cookie))
}

// fresh 是还没保存过任何设置时的响应：端口取缺省值，面板这次启动就在这个端口上，HTTPS 是关的。
var fresh = settingsResponse{Port: testActivePort, ActivePort: testActivePort, HTTPS: httpsResponse{State: "off"}}

func TestSettingsDefaultsAndAddressChange(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	if got := hn.getSettings(t, cookie); got != fresh {
		t.Fatalf("fresh settings = %+v, want %+v", got, fresh)
	}
	rec := hn.putSettings(cookie, settingsRequest{NodeAddress: "node.example.com", Domain: " Panel.Example.com ", PanelPath: "/new-panel/"})
	if rec.Code != 200 {
		t.Fatalf("PUT = %d, body %s", rec.Code, rec.Body)
	}
	want := settingsResponse{NodeAddress: "node.example.com", Domain: "panel.example.com", Port: testActivePort, PanelPath: "new-panel", ActivePort: testActivePort, HTTPS: httpsResponse{State: "no_cert"}}
	if got := decodeBody[settingsResponse](t, rec); got != want {
		t.Errorf("PUT response = %+v, want %+v", got, want)
	}
	if got := hn.getSettings(t, cookie); got != want {
		t.Errorf("GET after PUT = %+v, want %+v", got, want)
	}
}

// 改端口只落库，重启面板后生效：响应里 active_port 还是这次启动用的，并标出要重启。
func TestSettingsPortNeedsRestart(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	rec := hn.putSettings(cookie, settingsRequest{PanelPath: "p", Port: 9000})
	if rec.Code != 200 {
		t.Fatalf("PUT = %d, body %s", rec.Code, rec.Body)
	}
	if got := decodeBody[settingsResponse](t, rec); got.Port != 9000 || got.ActivePort != testActivePort || !got.RestartRequired {
		t.Errorf("response = %+v, want port 9000 saved, active %d, restart required", got, testActivePort)
	}
	// 改回此刻在用的端口：不再需要重启。
	rec = hn.putSettings(cookie, settingsRequest{PanelPath: "p", Port: testActivePort})
	if got := decodeBody[settingsResponse](t, rec); rec.Code != 200 || got.RestartRequired {
		t.Errorf("back to the active port: %d %+v", rec.Code, got)
	}
}

func TestSettingsRejectInvalidInput(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	for name, req := range map[string]settingsRequest{
		"node address with a port": {PanelPath: "p", NodeAddress: "node.example.com:8443"},
		"domain with a scheme":     {PanelPath: "p", Domain: "https://panel.example.com"},
		"domain with a port":       {PanelPath: "p", Domain: "panel.example.com:9527"},
		"port out of range":        {PanelPath: "p", Port: 65536},
		"port that is taken":       {PanelPath: "p", Port: busyPort},
		"missing panel path":       {},
		"panel path sub":           {PanelPath: "sub"},
	} {
		rec := hn.putSettings(cookie, req)
		if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_input" {
			t.Errorf("%s: %d %s, want 400 invalid_input", name, rec.Code, rec.Body)
		}
	}
	if got := hn.getSettings(t, cookie); got != fresh {
		t.Errorf("invalid requests changed settings: %+v", got)
	}
}

// 旧客户端还在发的 PROXY protocol 与核心路径字段：不再是设置项，严格解码拒绝未知字段。
func TestSettingsRejectsRemovedFields(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	for _, body := range []string{
		`{"panel_path":"p","proxy_protocol":true}`,
		`{"panel_path":"p","core_binary_path":"/opt/sing-box"}`,
		`{"panel_path":"p","public_url":"https://panel.example.com"}`,
	} {
		if rec := hn.do("PUT", apiPath+"/settings", body, withCookie(cookie)); rec.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s, want 400", body, rec.Code, rec.Body)
		}
	}
}

func (hn *harness) postShareLinks(cookie *http.Cookie, body string, opts ...reqOpt) *httptest.ResponseRecorder {
	return hn.do("POST", apiPath+"/share-links", body, append([]reqOpt{withCookie(cookie)}, opts...)...)
}

func TestShareLinksResponse(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	hn.share.reply = []share.UserLinks{
		{UserID: 1, Name: "alice", Links: []share.Link{{InboundID: 10, InboundName: "anytls", Protocol: "anytls", Enabled: true, URL: "anytls://x@h:1#anytls"}}},
		{UserID: 2, Name: "bob"}, // 没有绑定：links 要是 []，不是 null
	}
	rec := hn.postShareLinks(cookie, `{"user_ids":[1,2]}`, func(r *http.Request) { r.Host = "panel.example.com:8443" })
	if rec.Code != 200 {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Error("credentials must not be cacheable")
	}
	if hn.share.got[0].RequestHost != "panel.example.com:8443" || len(hn.share.got[0].UserIDs) != 2 {
		t.Errorf("request forwarded = %+v", hn.share.got[0])
	}
	var raw []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil || len(raw) != 2 {
		t.Fatalf("body %s: %v", rec.Body, err)
	}
	links, ok := raw[1]["links"].([]any)
	if !ok || len(links) != 0 {
		t.Errorf("bob's links = %#v, want []", raw[1]["links"])
	}
	first := raw[0]["links"].([]any)[0].(map[string]any)
	if first["url"] != "anytls://x@h:1#anytls" || first["inbound_name"] != "anytls" || first["protocol"] != "anytls" || first["enabled"] != true {
		t.Errorf("link = %v", first)
	}
}

func TestShareLinksErrorMapping(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	body := `{}`

	hn.share.err = fmt.Errorf("node host: %w", settings.ErrNodeAddressRequired)
	if rec := hn.postShareLinks(cookie, body); rec.Code != http.StatusBadRequest || errorCode(t, rec) != "node_address_required" {
		t.Errorf("no node address: %d %s, want 400 node_address_required", rec.Code, rec.Body)
	}
	hn.share.err = user.ErrNotFound
	if rec := hn.postShareLinks(cookie, body); rec.Code != http.StatusNotFound || errorCode(t, rec) != "user_not_found" {
		t.Errorf("unknown user: %d %s, want 404 user_not_found", rec.Code, rec.Body)
	}
}
