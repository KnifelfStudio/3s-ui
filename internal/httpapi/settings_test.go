package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/knifelf/3s-ui/internal/settings"
	"github.com/knifelf/3s-ui/internal/share"
	"github.com/knifelf/3s-ui/internal/store"
	"github.com/knifelf/3s-ui/internal/user"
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

func TestSettingsDefaultsAndAddressChange(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	if got := hn.getSettings(t, cookie); got != (settingsResponse{}) {
		t.Fatalf("fresh settings = %+v, want all defaults", got)
	}
	rec := hn.putSettings(cookie, settingsRequest{NodeAddress: "node.example.com", PublicURL: "https://panel.example.com/", PanelPath: "/new-panel/"})
	if rec.Code != 200 {
		t.Fatalf("PUT = %d, body %s", rec.Code, rec.Body)
	}
	want := settingsResponse{NodeAddress: "node.example.com", PublicURL: "https://panel.example.com", PanelPath: "new-panel"}
	if got := decodeBody[settingsResponse](t, rec); got != want {
		t.Errorf("PUT response = %+v, want %+v", got, want)
	}
	if got := hn.getSettings(t, cookie); got != want {
		t.Errorf("GET after PUT = %+v, want %+v", got, want)
	}
}

func TestSettingsRejectInvalidInput(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	for name, req := range map[string]settingsRequest{
		"node address with a port":  {PanelPath: "p", NodeAddress: "node.example.com:8443"},
		"public url without scheme": {PanelPath: "p", PublicURL: "panel.example.com"},
		"relative binary path":      {PanelPath: "p", CoreBinaryPath: "sing-box"},
		"missing panel path":        {},
		"panel path sub":            {PanelPath: "sub"},
	} {
		rec := hn.putSettings(cookie, req)
		if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_input" {
			t.Errorf("%s: %d %s, want 400 invalid_input", name, rec.Code, rec.Body)
		}
	}
	if got := hn.getSettings(t, cookie); got != (settingsResponse{}) {
		t.Errorf("invalid requests changed settings: %+v", got)
	}
}

// 改核心路径：先看文件本身，再运行它确认像 sing-box；不通过就什么都不保存。
func TestSettingsCoreBinaryPath(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)

	rec := hn.putSettings(cookie, settingsRequest{PanelPath: "p", CoreBinaryPath: "/opt/sing-box", ProxyProtocol: true})
	if rec.Code != 200 {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	if got := hn.getSettings(t, cookie); got.CoreBinaryPath != "/opt/sing-box" || !got.ProxyProtocol {
		t.Errorf("settings = %+v", got)
	}
	if fmt.Sprint(*hn.binaryChecks) != "[/opt/sing-box]" {
		t.Errorf("binary checks = %v", *hn.binaryChecks)
	}

	// 文件本身不对：直接 400，不运行它。
	before := len(*hn.binaryChecks)
	rec = hn.putSettings(cookie, settingsRequest{PanelPath: "p", CoreBinaryPath: "/missing/singbox", ProxyProtocol: true})
	if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_input" {
		t.Errorf("a missing binary: %d %s, want 400 invalid_input", rec.Code, rec.Body)
	}
	if len(*hn.binaryChecks) != before {
		t.Errorf("a missing binary was executed: %v", *hn.binaryChecks)
	}

	// 运行起来不像 sing-box：400，不保存。
	rec = hn.putSettings(cookie, settingsRequest{PanelPath: "p", CoreBinaryPath: "/not/singbox", ProxyProtocol: true})
	if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_input" {
		t.Errorf("a bad binary: %d %s, want 400 invalid_input", rec.Code, rec.Body)
	}
	if got := hn.getSettings(t, cookie); got.CoreBinaryPath != "/opt/sing-box" {
		t.Errorf("a rejected binary path was saved: %+v", got)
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
