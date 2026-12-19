package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/share"
	"github.com/KnifelfStudio/cantabox/internal/subscription"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

// fakeSubscriptions 只认一个令牌 "good"；令牌规则、节点选择在 subscription 包里测，这里只关心 HTTP 层。
type fakeSubscriptions struct {
	mu        sync.Mutex
	renders   []subscription.Request
	renderErr error
	infos     int // Info 被调用的次数：资源文件只该验令牌，不该读用量
	urlPaths  []string
	resets    []int64
	resetErr  error
	ruleDir   string // RuleSet 从这里开文件
	custom    string
}

func (f *fakeSubscriptions) Template(context.Context, string) (string, error) { return "", nil }
func (f *fakeSubscriptions) SetTemplate(_ context.Context, _, text string) (string, error) {
	return text, nil
}

func (f *fakeSubscriptions) CustomRules(context.Context) (string, error) { return f.custom, nil }
func (f *fakeSubscriptions) SetCustomRules(_ context.Context, text string) (string, error) {
	f.custom = text
	return text, nil
}

func (f *fakeSubscriptions) Render(_ context.Context, req subscription.Request) (subscription.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.renders = append(f.renders, req)
	if f.renderErr != nil {
		return subscription.Result{}, f.renderErr
	}
	if req.Token != "good" {
		return subscription.Result{}, subscription.ErrNotFound
	}
	return subscription.Result{ContentType: "text/plain; charset=utf-8", Body: []byte("node-1\n"), Headers: map[string]string{"Subscription-Userinfo": "upload=1; download=2; total=3; expire=0"}}, nil
}

// fakeInfoName 带着能跳出 <script> 与属性的字符：注入页面的数据必须转义它们。
const fakeInfoName = "a</script><b>\"x"

func (f *fakeSubscriptions) Info(_ context.Context, token string) (subscription.Info, error) {
	f.mu.Lock()
	f.infos++
	f.mu.Unlock()
	if token != "good" {
		return subscription.Info{}, subscription.ErrNotFound
	}
	return subscription.Info{Name: fakeInfoName, State: user.StateActive, Up: 1, Down: 2, QuotaBytes: 3}, nil
}

func (f *fakeSubscriptions) Valid(_ context.Context, token string) error {
	if token != "good" {
		return subscription.ErrNotFound
	}
	return nil
}

func (f *fakeSubscriptions) RuleSet(_ context.Context, token, file string) (subscription.RuleSetFile, error) {
	if token != "good" {
		return subscription.RuleSetFile{}, subscription.ErrNotFound
	}
	fh, err := os.Open(filepath.Join(f.ruleDir, filepath.Base(file)))
	if errors.Is(err, os.ErrNotExist) {
		return subscription.RuleSetFile{}, subscription.ErrNotFound
	}
	return subscription.RuleSetFile{File: fh, ContentType: "application/octet-stream"}, err
}

func (f *fakeSubscriptions) URLs(_ context.Context, path string) (map[int64]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.urlPaths = append(f.urlPaths, path)
	return map[int64]string{1: path + "tok-1"}, nil
}

func (f *fakeSubscriptions) Reset(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resets = append(f.resets, id)
	return f.resetErr
}

// sameNotFound 要求 rec 与面板之外不存在的路径（other）是同一个 404：状态、正文与整份响应头都相同，
// 多一个头（如 Vary、Allow）都能让扫描的人认出这里有端点。
func sameNotFound(rec, other *httptest.ResponseRecorder) bool {
	return rec.Code == http.StatusNotFound && rec.Body.String() == other.Body.String() &&
		maps.EqualFunc(rec.Header(), other.Header(), slices.Equal)
}

// subPath 在面板路径（/testpanel/）之外：订阅地址不能透露面板入口。
const subPath = "/sub/"

// 验收：有效令牌返回内容，无效令牌 404。端点不要会话也不认 API Token：客户端只有地址。
func TestSubscriptionEndpoint(t *testing.T) {
	hn := newHarness(t)
	rec := hn.do("GET", subPath+"good", "", func(r *http.Request) { r.Host = "sub.example.com" })
	if rec.Code != http.StatusOK || rec.Body.String() != "node-1\n" {
		t.Fatalf("valid token = %d %q", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Errorf("Content-Type = %q", ct)
	}
	if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("headers = %v, want no-store and the panel's security headers", rec.Header())
	}
	if got := hn.subs.renders[0]; got.Token != "good" || got.Host != "sub.example.com" {
		t.Errorf("request forwarded = %+v", got)
	}
	if got := rec.Header().Get("Subscription-Userinfo"); got != "upload=1; download=2; total=3; expire=0" {
		t.Errorf("Subscription-Userinfo = %q, want the service's headers copied", got)
	}
	// ?format= 与 User-Agent 原样交给 service 去选格式。
	hn.do("GET", subPath+"good?format=v2ray", "", func(r *http.Request) { r.Header.Set("User-Agent", "v2rayN/7") })
	if got := hn.subs.renders[len(hn.subs.renders)-1]; got.Format != "v2ray" || got.UserAgent != "v2rayN/7" {
		t.Errorf("format/UA forwarded = %+v", got)
	}

	for _, target := range []string{subPath + "bad", subPath + "good/extra", subPath, "/testpanel/sub/good"} {
		if rec := hn.do("GET", target, ""); rec.Code == http.StatusOK && rec.Body.String() == "node-1\n" {
			t.Errorf("%s served the subscription", target)
		}
	}
	// 无效令牌、以及用 GET 之外的方法拿有效令牌，得到的 404 都与面板路径之外任何不存在的路径一模一样（没有 405 与 Allow 头）：
	// 扫描的人看不出这里有端点。
	other := hn.do("GET", "/nothing-here", "")
	for _, tc := range []struct{ method, token string }{{"GET", "bad"}, {"POST", "good"}, {"PUT", "good"}, {"DELETE", "good"}, {"OPTIONS", "good"}} {
		rec := hn.do(tc.method, subPath+tc.token, "")
		if !sameNotFound(rec, other) {
			t.Errorf("%s %s = %d %q %v, want the same 404 as an unknown path (%d %q)", tc.method, tc.token, rec.Code, rec.Body, rec.Header(), other.Code, other.Body)
		}
	}
	// HEAD 与 GET 一样带着全部的头：有的客户端先用 HEAD 读剩余流量与配置名。
	head := hn.do("HEAD", subPath+"good", "")
	for _, k := range []string{"Subscription-Userinfo", "Content-Type", "Cache-Control", "X-Content-Type-Options"} {
		if head.Code != http.StatusOK || head.Header().Get(k) != rec.Header().Get(k) {
			t.Errorf("HEAD %s = %d %q, want 200 and the GET value %q", k, head.Code, head.Header().Get(k), rec.Header().Get(k))
		}
	}
	// 订阅里规则集的下载地址指向这个令牌下的 rules/。
	if got := hn.subs.renders[0].RuleSetPath; got != subPath+"good/rules/" {
		t.Errorf("RuleSetPath = %q", got)
	}
	// 没设置面板对外地址时规则集地址用客户端拉订阅的源，代理终止 TLS 时按 X-Forwarded-Proto 认出 https。
	if got := hn.subs.renders[0].Origin; got != "http://sub.example.com" {
		t.Errorf("Origin = %q", got)
	}
	hn.do("GET", subPath+"good", "", func(r *http.Request) { r.Host = "sub.example.com"; r.Header.Set("X-Forwarded-Proto", "https") })
	if got := hn.subs.renders[len(hn.subs.renders)-1].Origin; got != "https://sub.example.com" {
		t.Errorf("Origin behind TLS proxy = %q", got)
	}
}

// 规则集文件凭令牌下载：有效令牌拿到文件（支持 HEAD 与条件请求），其余情况与面板之外不存在的路径同样是 404。
func TestRuleSetEndpoint(t *testing.T) {
	hn := newHarness(t)
	if err := os.WriteFile(filepath.Join(hn.subs.ruleDir, "geosite-gfw.srs"), []byte("SRS-data"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := subPath + "good/rules/geosite-gfw.srs"
	rec := hn.do("GET", path, "")
	if rec.Code != http.StatusOK || rec.Body.String() != "SRS-data" || rec.Header().Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("GET = %d %q %v", rec.Code, rec.Body, rec.Header())
	}
	lastMod := rec.Header().Get("Last-Modified")
	if rec := hn.do("GET", path, "", withHeader("If-Modified-Since", lastMod)); rec.Code != http.StatusNotModified {
		t.Errorf("conditional GET = %d, want 304", rec.Code)
	}
	if rec := hn.do("HEAD", path, ""); rec.Code != http.StatusOK || rec.Header().Get("Content-Length") != "8" {
		t.Errorf("HEAD = %d %v", rec.Code, rec.Header())
	}
	other := hn.do("GET", "/nothing-here", "")
	for _, tc := range []struct{ method, target string }{
		{"GET", subPath + "bad/rules/geosite-gfw.srs"},
		{"GET", subPath + "good/rules/geosite-cn.srs"},
		{"GET", subPath + "good/rules/"},
		{"POST", path},
		{"DELETE", path},
	} {
		rec := hn.do(tc.method, tc.target, "")
		if !sameNotFound(rec, other) {
			t.Errorf("%s %s = %d %q, want the same 404 as an unknown path", tc.method, tc.target, rec.Code, rec.Body)
		}
	}
}

const browserAccept = "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"

// 浏览器打开订阅地址看到详情页（注入了数据与 <base>），客户端与带 ?format= 的地址照旧拿到订阅。
func TestSubscriptionPage(t *testing.T) {
	hn := newHarness(t)
	rec := hn.do("GET", subPath+"good", "", withHeader("Accept", browserAccept))
	body := rec.Body.String()
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/html; charset=utf-8" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("page = %d %v %q", rec.Code, rec.Header(), body)
	}
	if !strings.Contains(rec.Header().Get("Vary"), "Accept") {
		t.Errorf("Vary = %q, want Accept", rec.Header().Get("Vary"))
	}
	if !strings.Contains(body, `<base href="/sub/good/">`) {
		t.Errorf("page has no <base>: %q", body)
	}
	if n := strings.Count(body, "</script>"); n != 1 {
		t.Errorf("page has %d </script>, want exactly the one closing the data: %q", n, body)
	}
	_, data, ok := strings.Cut(body, `id="sub-data">`)
	data, _, ok2 := strings.Cut(data, "</script>")
	var got struct {
		Name      string  `json:"name"`
		State     string  `json:"state"`
		Used      int64   `json:"used_bytes"`
		Up        int64   `json:"up_bytes"`
		Quota     int64   `json:"quota_bytes"`
		ExpiresAt *string `json:"expires_at"`
		ResetDay  int     `json:"reset_day"`
	}
	if !ok || !ok2 || json.Unmarshal([]byte(data), &got) != nil {
		t.Fatalf("page data %q is not JSON", data)
	}
	if got.Name != fakeInfoName || got.State != "active" || got.Used != 3 || got.Up != 1 || got.Quota != 3 || got.ExpiresAt != nil {
		t.Errorf("page data = %+v", got)
	}
	if len(hn.subs.renders) != 0 {
		t.Errorf("the page rendered the subscription too: %+v", hn.subs.renders)
	}

	// 显式格式（含空值）与不发 text/html 的客户端拿到订阅，响应也带 Vary: Accept。
	for _, tc := range []struct {
		target string
		opts   []reqOpt
	}{
		{subPath + "good?format=clash", []reqOpt{withHeader("Accept", browserAccept)}},
		{subPath + "good?format=", []reqOpt{withHeader("Accept", browserAccept)}},
		{subPath + "good", nil},
		{subPath + "good", []reqOpt{withHeader("Accept", "*/*")}},
	} {
		rec := hn.do("GET", tc.target, "", tc.opts...)
		if rec.Body.String() != "node-1\n" || !strings.Contains(rec.Header().Get("Vary"), "Accept") {
			t.Errorf("%s %v = %q Vary %q, want the subscription", tc.target, tc.opts, rec.Body, rec.Header().Get("Vary"))
		}
	}

	other := hn.do("GET", "/nothing-here", "")
	if rec := hn.do("GET", subPath+"bad", "", withHeader("Accept", browserAccept)); !sameNotFound(rec, other) {
		t.Errorf("bad token page = %d %q %v, want the default 404 %v", rec.Code, rec.Body, rec.Header(), other.Header())
	}

	// 没构建前端时浏览器拿到的是订阅本身，不是错误。
	delete(hn.static, "sub.html")
	if rec := hn.do("GET", subPath+"good", "", withHeader("Accept", browserAccept)); rec.Code != http.StatusOK || rec.Body.String() != "node-1\n" {
		t.Errorf("no sub.html = %d %q, want the subscription", rec.Code, rec.Body)
	}
}

// 页面资源凭令牌取：没有有效令牌、文件不存在都与面板之外不存在的路径一样是 404，固定的资源地址不能成为面板的指纹。
func TestSubscriptionAssets(t *testing.T) {
	hn := newHarness(t)
	path := subPath + "good/assets/app.js"
	if rec := hn.do("GET", path, ""); rec.Code != http.StatusOK || rec.Body.String() != "console.log(1)" {
		t.Fatalf("GET = %d %q", rec.Code, rec.Body)
	}
	if rec := hn.do("HEAD", path, ""); rec.Code != http.StatusOK {
		t.Errorf("HEAD = %d", rec.Code)
	}
	if hn.subs.infos != 0 {
		t.Errorf("asset requests read the usage %d times, want only the token checked", hn.subs.infos)
	}
	other := hn.do("GET", "/nothing-here", "")
	for _, tc := range []struct{ method, target string }{
		{"GET", subPath + "bad/assets/app.js"},
		{"GET", subPath + "good/assets/nope.js"},
		// 字面的 .. 由 ServeMux 先清理并重定向（对任何路径都一样，到不了这里）；编码过的会解码进文件名。
		{"GET", subPath + "good/assets/%2e%2e%2findex.html"},
		{"GET", subPath + "good/assets/"},
		{"POST", path},
	} {
		rec := hn.do(tc.method, tc.target, "")
		if !sameNotFound(rec, other) {
			t.Errorf("%s %s = %d %q, want the same 404 as an unknown path", tc.method, tc.target, rec.Code, rec.Body)
		}
	}
}

// 内部错误不能把原因（可能含配置细节）发给拉订阅的客户端。
func TestSubscriptionInternalError(t *testing.T) {
	hn := newHarness(t)
	hn.subs.renderErr = errors.New("database is on fire")
	rec := hn.do("GET", subPath+"good", "")
	if rec.Code != http.StatusInternalServerError || rec.Body.String() != "internal error\n" {
		t.Errorf("internal error = %d %q", rec.Code, rec.Body)
	}
}

func TestResetSubscription(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	reset := func(id string) int {
		return hn.do("POST", apiPath+"/users/"+id+"/subscription/reset", "{}", withCookie(cookie)).Code
	}
	if code := reset("7"); code != http.StatusNoContent {
		t.Fatalf("reset = %d, want 204", code)
	}
	if len(hn.subs.resets) != 1 || hn.subs.resets[0] != 7 {
		t.Errorf("resets = %v, want [7]", hn.subs.resets)
	}
	hn.subs.resetErr = user.ErrNotFound
	if code := reset("8"); code != http.StatusNotFound {
		t.Errorf("unknown user = %d, want 404", code)
	}
	if code := reset("x"); code != http.StatusNotFound || len(hn.subs.resets) != 2 {
		t.Errorf("non-numeric id = %d (resets %v), want 404 without calling the service", code, hn.subs.resets)
	}
}

// 订阅地址与分享链接一起返回。
func TestShareLinksCarrySubscriptionURL(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)

	hn.share.reply = []share.UserLinks{{UserID: 1, Name: "alice"}, {UserID: 2, Name: "bob"}}
	rec := hn.postShareLinks(cookie, `{}`)
	if rec.Code != 200 {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	if hn.subs.urlPaths[0] != subPath {
		t.Errorf("path given to URLs = %q, want %q (the route the endpoint is served at)", hn.subs.urlPaths[0], subPath)
	}
	var got []userLinksResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got[0].SubscriptionURL != subPath+"tok-1" || got[1].SubscriptionURL != "" {
		t.Errorf("subscription URLs = %q, %q", got[0].SubscriptionURL, got[1].SubscriptionURL)
	}
}
