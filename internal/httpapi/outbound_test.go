package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/core"
	"github.com/KnifelfStudio/cantabox/internal/route"
	"github.com/KnifelfStudio/cantabox/internal/store"
)

// testOutboundTx 与 app 里的 outboundTx 一样用真实的数据库事务，只是"应用配置"返回 *err（nil 即 sing-box 接受）。
type testOutboundTx struct {
	db  *store.DB
	err *error
}

func (t testOutboundTx) InTx(ctx context.Context, fn func(route.Store, func(context.Context) error) error) error {
	return t.db.WithTx(ctx, func(q store.Querier) error {
		return fn(store.NewOutbounds(q), func(context.Context) error { return *t.err })
	})
}

func TestOutboundRoutesRequireAuth(t *testing.T) {
	hn := newHarness(t)
	for _, ep := range []struct{ method, path, body string }{
		{"GET", "/outbounds", ""},
		{"GET", "/outbounds/types", ""},
		{"POST", "/outbounds", `{"tag":"x","type":"direct"}`},
		{"GET", "/outbounds/1", ""},
		{"PUT", "/outbounds/1", `{"tag":"x","type":"direct"}`},
		{"DELETE", "/outbounds/1", "{}"},
	} {
		if rec := hn.do(ep.method, apiPath+ep.path, ep.body); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s = %d, want 401", ep.method, ep.path, rec.Code)
		}
	}
}

func TestOutboundRoutes(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	_, token := hn.createToken(t, cookie, "ops")
	session, bearer := withCookie(cookie), withBearer(token)

	rec := hn.do("POST", apiPath+"/outbounds", `{"tag":"up","type":"socks","options":{"server":"proxy.example.com","port":1080,"username":"u","password":"secret"}}`, session)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body)
	}
	up := decodeBody[route.Outbound](t, rec)
	if up.Options.Password != "secret" {
		t.Errorf("create response = %+v", up)
	}
	rec = hn.do("POST", apiPath+"/outbounds", `{"tag":"group","type":"selector","options":{"members":["up","direct"]}}`, session)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create group = %d %s", rec.Code, rec.Body)
	}

	// 会话读到完整的密码（编辑表单要原样回传），令牌读到的是空串。
	for name, tt := range map[string]struct {
		opt  reqOpt
		want string
	}{"session": {session, "secret"}, "token": {bearer, ""}} {
		rec := hn.do("GET", apiPath+"/outbounds", "", tt.opt)
		list := decodeBody[[]route.Outbound](t, rec)
		if rec.Code != 200 || len(list) != 2 || list[0].Options.Password != tt.want || list[0].Options.Username != "u" {
			t.Errorf("%s: list = %d %+v", name, rec.Code, list)
		}
		rec = hn.do("GET", apiPath+"/outbounds/1", "", tt.opt)
		if got := decodeBody[route.Outbound](t, rec); rec.Code != 200 || got.Options.Password != tt.want {
			t.Errorf("%s: get = %d %+v", name, rec.Code, got)
		}
		if rec := hn.do("GET", apiPath+"/outbounds/types", "", tt.opt); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"builtin":["direct"]`) {
			t.Errorf("%s: types = %d %s", name, rec.Code, rec.Body)
		}
	}

	// 创建与编辑只认登录会话。
	if rec := hn.do("POST", apiPath+"/outbounds", `{"tag":"t","type":"direct"}`, bearer); rec.Code != http.StatusForbidden || errorCode(t, rec) != "session_required" {
		t.Errorf("token create = %d %s", rec.Code, rec.Body)
	}
	if rec := hn.do("PUT", apiPath+"/outbounds/1", `{"tag":"up","type":"direct"}`, bearer); rec.Code != http.StatusForbidden || errorCode(t, rec) != "session_required" {
		t.Errorf("token update = %d %s", rec.Code, rec.Body)
	}

	// 被分组引用的出站删不掉，信息里有引用者。令牌可以删除（这里被引用保护挡住）。
	rec = hn.do("DELETE", apiPath+"/outbounds/1", "{}", bearer)
	if rec.Code != http.StatusConflict || errorCode(t, rec) != "conflict" || !strings.Contains(rec.Body.String(), `group`) {
		t.Errorf("delete referenced = %d %s", rec.Code, rec.Body)
	}

	for _, tt := range []struct {
		name, method, path, body string
		applyErr                 error
		status                   int
		code                     string
	}{
		{"invalid", "POST", "/outbounds", `{"tag":"Bad Tag","type":"direct"}`, nil, 400, "invalid_input"},
		{"duplicate tag", "POST", "/outbounds", `{"tag":"up","type":"direct"}`, nil, 409, "conflict"},
		{"unknown member", "POST", "/outbounds", `{"tag":"g2","type":"urltest","options":{"members":["nope"]}}`, nil, 400, "invalid_input"},
		{"missing", "GET", "/outbounds/99", "", nil, 404, "outbound_not_found"},
		{"non-numeric id", "GET", "/outbounds/abc", "", nil, 404, "outbound_not_found"},
		{"update missing", "PUT", "/outbounds/99", `{"tag":"x","type":"direct"}`, nil, 404, "outbound_not_found"},
		{"delete missing", "DELETE", "/outbounds/99", "{}", nil, 404, "outbound_not_found"},
		{"rejected by sing-box", "POST", "/outbounds", `{"tag":"d2","type":"direct"}`, &core.CheckError{Output: "bad"}, 422, "config_rejected"},
		{"core failed to start", "POST", "/outbounds", `{"tag":"d3","type":"direct"}`, &core.ActivationError{Cause: context.DeadlineExceeded}, 500, "core_start_failed"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			*hn.outApplyErr = tt.applyErr
			defer func() { *hn.outApplyErr = nil }()
			rec := hn.do(tt.method, apiPath+tt.path, tt.body, session)
			if rec.Code != tt.status || errorCode(t, rec) != tt.code {
				t.Errorf("= %d %s, want %d %s", rec.Code, rec.Body, tt.status, tt.code)
			}
		})
	}
	// sing-box 拒绝的写入整体回滚。
	if rec := hn.do("GET", apiPath+"/outbounds", "", session); len(decodeBody[[]route.Outbound](t, rec)) != 2 {
		t.Errorf("rejected writes were kept: %s", rec.Body)
	}

	rec = hn.do("PUT", apiPath+"/outbounds/2", `{"tag":"group","type":"selector","options":{"members":["direct"]}}`, session)
	if rec.Code != 200 || decodeBody[route.Outbound](t, rec).Options.Members[0] != "direct" {
		t.Fatalf("update group = %d %s", rec.Code, rec.Body)
	}
	if rec := hn.do("DELETE", apiPath+"/outbounds/1", "{}", bearer); rec.Code != http.StatusNoContent {
		t.Errorf("delete unreferenced = %d %s", rec.Code, rec.Body)
	}
	if rec := hn.do("DELETE", apiPath+"/outbounds/2", "{}", session); rec.Code != http.StatusNoContent {
		t.Errorf("delete group = %d %s", rec.Code, rec.Body)
	}
}

type fakeWarp struct {
	calls int
	reg   route.WarpRegistration
	err   error
}

func (f *fakeWarp) Register(context.Context, string) (route.WarpRegistration, error) {
	f.calls++
	return f.reg, f.err
}

const (
	wgPrivateKey = "CIx8DPBbVxHJx5TFsQikiK1uQTRQKCn/M2yGXrZjB3I="
	wgPublicKey  = "LusiDhPVXTGWcXdfcFL4WznZxhdjmNeS/YPAeDT2Lno="
	wgPeerKey    = "bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wPfgyo="
)

// WireGuard 的私钥只写不读：会话与令牌读到的都只有公钥；编辑时留空保持原值。
func TestWireGuardOutboundRoutes(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	_, token := hn.createToken(t, cookie, "ops")
	session, bearer := withCookie(cookie), withBearer(token)

	body := `{"tag":"wg","type":"wireguard","options":{"server":"203.0.113.7","port":51820,"address":["10.8.0.2/24"],"private_key":"` + wgPrivateKey + `","peer_public_key":"` + wgPeerKey + `"}}`
	if rec := hn.do("POST", apiPath+"/outbounds", body, bearer); rec.Code != http.StatusForbidden || errorCode(t, rec) != "session_required" {
		t.Errorf("token create = %d %s", rec.Code, rec.Body)
	}
	rec := hn.do("POST", apiPath+"/outbounds", body, session)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body)
	}
	created := decodeBody[route.Outbound](t, rec)
	check := func(name string, rec *httptest.ResponseRecorder) {
		t.Helper()
		if strings.Contains(rec.Body.String(), wgPrivateKey) || strings.Contains(rec.Body.String(), "private_key") || strings.Contains(rec.Body.String(), "sealed") {
			t.Errorf("%s leaks the private key: %s", name, rec.Body)
		}
		if !strings.Contains(rec.Body.String(), `"public_key":"`+wgPublicKey+`"`) {
			t.Errorf("%s has no public key: %s", name, rec.Body)
		}
	}
	check("create", rec)
	for name, opt := range map[string]reqOpt{"session": session, "token": bearer} {
		check(name+" list", hn.do("GET", apiPath+"/outbounds", "", opt))
		check(name+" get", hn.do("GET", apiPath+"/outbounds/"+strconv.FormatInt(created.ID, 10), "", opt))
	}

	// 编辑时不带私钥：保持原值，公钥不变。
	rec = hn.do("PUT", apiPath+"/outbounds/"+strconv.FormatInt(created.ID, 10),
		`{"tag":"wg","type":"wireguard","options":{"server":"203.0.113.7","port":51820,"address":["10.8.0.2/24"],"peer_public_key":"`+wgPeerKey+`","mtu":1420}}`, session)
	if rec.Code != 200 {
		t.Fatalf("update = %d %s", rec.Code, rec.Body)
	}
	check("update", rec)

	// 私钥格式不对是 400，信息里没有填的值。
	rec = hn.do("POST", apiPath+"/outbounds", strings.Replace(strings.Replace(body, wgPrivateKey, "c2VjcmV0LXZhbHVl", 1), `"wg"`, `"wg2"`, 1), session)
	if rec.Code != 400 || errorCode(t, rec) != "invalid_input" || strings.Contains(rec.Body.String(), "c2VjcmV0LXZhbHVl") {
		t.Errorf("bad key = %d %s", rec.Code, rec.Body)
	}
}

func TestRegisterWarpRoute(t *testing.T) {
	hn := newHarness(t)
	if rec := hn.do("POST", apiPath+"/outbounds/warp", `{"tag":"warp","accept_terms":true}`); rec.Code != http.StatusUnauthorized {
		t.Errorf("anonymous = %d", rec.Code)
	}
	cookie := hn.mustLogin(t)
	_, token := hn.createToken(t, cookie, "ops")
	session := withCookie(cookie)
	if rec := hn.do("POST", apiPath+"/outbounds/warp", `{"tag":"warp","accept_terms":true}`, withBearer(token)); rec.Code != http.StatusForbidden || errorCode(t, rec) != "session_required" {
		t.Errorf("token = %d %s", rec.Code, rec.Body)
	}
	if hn.warp.calls != 0 {
		t.Fatalf("registered %d times before a session asked", hn.warp.calls)
	}

	hn.warp.reg = route.WarpRegistration{Server: "engage.cloudflareclient.com", Port: 2408, Address: []string{"172.16.0.2/32"}, PeerPublicKey: wgPeerKey, Reserved: "1,2,3"}
	rec := hn.do("POST", apiPath+"/outbounds/warp", `{"tag":"warp","accept_terms":true}`, session)
	if rec.Code != http.StatusCreated {
		t.Fatalf("register = %d %s", rec.Code, rec.Body)
	}
	o := decodeBody[route.Outbound](t, rec)
	if o.Tag != "warp" || o.Type != route.WireGuard || o.Options.PublicKey == "" || strings.Contains(rec.Body.String(), "private_key") {
		t.Errorf("registered = %s", rec.Body)
	}

	for _, tt := range []struct {
		name, body string
		err        error
		status     int
		code       string
	}{
		{"terms not accepted", `{"tag":"w2"}`, nil, 400, "invalid_input"},
		{"duplicate tag", `{"tag":"warp","accept_terms":true}`, nil, 409, "conflict"},
		{"unreachable", `{"tag":"w2","accept_terms":true}`, &route.WarpError{Kind: route.WarpUnreachable, Msg: "cannot reach"}, 502, "warp_unreachable"},
		{"rejected", `{"tag":"w2","accept_terms":true}`, &route.WarpError{Kind: route.WarpRejected, Msg: "429 Too Many Requests"}, 502, "warp_rejected"},
		{"bad response", `{"tag":"w2","accept_terms":true}`, &route.WarpError{Kind: route.WarpBadResponse, Msg: "no peer"}, 502, "warp_bad_response"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			hn.warp.err = tt.err
			defer func() { hn.warp.err = nil }()
			rec := hn.do("POST", apiPath+"/outbounds/warp", tt.body, session)
			if rec.Code != tt.status || errorCode(t, rec) != tt.code {
				t.Errorf("= %d %s, want %d %s", rec.Code, rec.Body, tt.status, tt.code)
			}
			if we, ok := tt.err.(*route.WarpError); ok && !strings.Contains(rec.Body.String(), we.Msg) {
				t.Errorf("message lost: %s", rec.Body)
			}
		})
	}
	if rec := hn.do("GET", apiPath+"/outbounds", "", session); len(decodeBody[[]route.Outbound](t, rec)) != 1 {
		t.Errorf("failed registrations left outbounds: %s", rec.Body)
	}
}
