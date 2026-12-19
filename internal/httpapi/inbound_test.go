package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/core"
	"github.com/KnifelfStudio/cantabox/internal/inbound"
)

// fakeInbounds 记录收到的调用；入站的业务规则在 inbound 包里测，这里只关心 HTTP 层怎么转发、怎么映射错误。
type fakeInbounds struct {
	mu       sync.Mutex
	list     []inbound.Inbound
	err      error
	calls    []string
	ctxErrAt map[string]error
	onCall   func()
	got      inbound.Inbound // 最近一次收到的入站
	enabled  bool            // 最近一次 SetEnabled 的参数

	getResult        *inbound.Inbound // 非空时 Get / SetEnabled 返回它
	setEnabledResult *inbound.Inbound
}

func (f *fakeInbounds) record(ctx context.Context, op string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, op)
	if f.onCall != nil {
		f.onCall()
	}
	if f.ctxErrAt == nil {
		f.ctxErrAt = map[string]error{}
	}
	f.ctxErrAt[op] = ctx.Err()
	return f.err
}

func (f *fakeInbounds) List(ctx context.Context) ([]inbound.Inbound, error) {
	return f.list, f.record(ctx, "list")
}

func (f *fakeInbounds) Get(ctx context.Context, id int64) (inbound.Inbound, error) {
	if f.getResult != nil {
		return *f.getResult, f.record(ctx, fmt.Sprintf("get %d", id))
	}
	return inbound.Inbound{ID: id, Name: "got", Protocol: inbound.VMess, Port: 20000}, f.record(ctx, fmt.Sprintf("get %d", id))
}

func (f *fakeInbounds) Create(ctx context.Context, in inbound.Inbound) (inbound.Inbound, error) {
	f.got = in
	in.ID = 5
	return in, f.record(ctx, "create")
}

func (f *fakeInbounds) Update(ctx context.Context, id int64, in inbound.Inbound) (inbound.Inbound, error) {
	f.got = in
	in.ID = id
	return in, f.record(ctx, fmt.Sprintf("update %d", id))
}

func (f *fakeInbounds) SetEnabled(ctx context.Context, id int64, enabled bool) (inbound.Inbound, error) {
	f.enabled = enabled
	if f.setEnabledResult != nil {
		return *f.setEnabledResult, f.record(ctx, fmt.Sprintf("enable %d", id))
	}
	return inbound.Inbound{ID: id, Enabled: enabled}, f.record(ctx, fmt.Sprintf("enable %d", id))
}

func (f *fakeInbounds) Delete(ctx context.Context, id int64) error {
	return f.record(ctx, fmt.Sprintf("delete %d", id))
}

func (f *fakeInbounds) called() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.calls, ",")
}

func TestInboundRoutesRequireAuth(t *testing.T) {
	hn := newHarness(t)
	for _, ep := range []struct{ method, path, body string }{
		{"GET", "/inbounds", ""},
		{"GET", "/inbounds/protocols", ""},
		{"POST", "/inbounds", `{"name":"x","protocol":"vless"}`},
		{"GET", "/inbounds/1", ""},
		{"PUT", "/inbounds/1", `{"name":"x"}`},
		{"PATCH", "/inbounds/1", `{"enabled":false}`},
		{"DELETE", "/inbounds/1", "{}"},
	} {
		t.Run(ep.method+" "+ep.path, func(t *testing.T) {
			rec := hn.do(ep.method, apiPath+ep.path, ep.body)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", rec.Code)
			}
		})
	}
	if got := hn.ins.called(); got != "" {
		t.Errorf("unauthenticated requests reached the service: %q", got)
	}
}

func TestInboundCRUDRoutes(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	_, token := hn.createToken(t, cookie, "ops")

	// 会话什么都可以。
	t.Run("session", func(t *testing.T) {
		authOpt := withCookie(cookie)
		rec := hn.do("POST", apiPath+"/inbounds", `{"name":"main","protocol":"vless","tls":{"mode":"reality"}}`, authOpt)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create = %d %s", rec.Code, rec.Body)
		}
		created := decodeBody[inbound.Inbound](t, rec)
		if created.ID != 5 || created.Name != "main" || created.Protocol != inbound.VLESS || hn.ins.got.TLS.Mode != inbound.TLSReality {
			t.Errorf("create body = %+v, service got %+v", created, hn.ins.got)
		}

		rec = hn.do("PUT", apiPath+"/inbounds/5", `{"name":"renamed","port":23456}`, authOpt)
		if rec.Code != 200 || decodeBody[inbound.Inbound](t, rec).Name != "renamed" || hn.ins.got.Port != 23456 {
			t.Errorf("update = %d %s", rec.Code, rec.Body)
		}
		// 面板证书以 tls.cert_id 引用，原样转给 service 并出现在响应里。
		rec = hn.do("PUT", apiPath+"/inbounds/5", `{"name":"t","port":23456,"tls":{"mode":"tls","cert_id":3}}`, authOpt)
		if rec.Code != 200 || hn.ins.got.TLS.CertID != 3 || decodeBody[inbound.Inbound](t, rec).TLS.CertID != 3 {
			t.Errorf("update with cert_id = %d %s, service got %+v", rec.Code, rec.Body, hn.ins.got.TLS)
		}
		rec = hn.do("PATCH", apiPath+"/inbounds/5", `{"enabled":true}`, authOpt)
		if rec.Code != 200 || !hn.ins.enabled || !decodeBody[inbound.Inbound](t, rec).Enabled {
			t.Errorf("enable = %d %s", rec.Code, rec.Body)
		}
		if rec = hn.do("GET", apiPath+"/inbounds/5", "", authOpt); rec.Code != 200 || decodeBody[inbound.Inbound](t, rec).Name != "got" {
			t.Errorf("get = %d %s", rec.Code, rec.Body)
		}
		if rec = hn.do("DELETE", apiPath+"/inbounds/5", "{}", authOpt); rec.Code != http.StatusNoContent {
			t.Errorf("delete = %d %s", rec.Code, rec.Body)
		}
	})

	// 令牌可以读、启停、删除，但不能创建或编辑：创建/编辑接受证书文件路径和伪装网址，
	// 让令牌持有者能探测服务器上的文件、让服务器去访问内网地址。
	t.Run("token", func(t *testing.T) {
		authOpt := withBearer(token)
		hn.ins.calls = nil
		for _, ep := range []struct{ method, path, body string }{
			{"POST", "/inbounds", `{"name":"x","protocol":"vless"}`},
			{"PUT", "/inbounds/5", `{"name":"x","port":23456}`},
			{"PUT", "/inbounds/5", `{"name":"x","port":23456,"tls":{"mode":"tls","cert_id":3}}`},
		} {
			rec := hn.do(ep.method, apiPath+ep.path, ep.body, authOpt)
			if rec.Code != http.StatusForbidden || errorCode(t, rec) != "session_required" {
				t.Errorf("%s %s with a token = %d %s, want 403 session_required", ep.method, ep.path, rec.Code, rec.Body)
			}
		}
		if got := hn.ins.called(); got != "" {
			t.Errorf("a refused token write reached the service: %q", got)
		}
		if rec := hn.do("GET", apiPath+"/inbounds", "", authOpt); rec.Code != 200 {
			t.Errorf("list = %d", rec.Code)
		}
		if rec := hn.do("GET", apiPath+"/inbounds/5", "", authOpt); rec.Code != 200 {
			t.Errorf("get = %d", rec.Code)
		}
		if rec := hn.do("PATCH", apiPath+"/inbounds/5", `{"enabled":false}`, authOpt); rec.Code != 200 {
			t.Errorf("enable/disable = %d", rec.Code)
		}
		if rec := hn.do("DELETE", apiPath+"/inbounds/5", "{}", authOpt); rec.Code != http.StatusNoContent {
			t.Errorf("delete = %d", rec.Code)
		}
	})
}

// Reality 私钥是服务端的密钥：令牌从任何响应里都拿不到它，会话可以（编辑表单要原样回传）。
func TestInboundResponsesHideRealityKeyFromTokens(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	_, token := hn.createToken(t, cookie, "ops")
	withKey := inbound.Inbound{ID: 5, Name: "r", Protocol: inbound.VLESS, Port: 20000, TLS: inbound.TLS{
		Mode: inbound.TLSReality, Reality: &inbound.Reality{HandshakeServer: "a.com", PrivateKey: "SECRET-KEY", PublicKey: "pub"},
	}}
	hn.ins.list = []inbound.Inbound{withKey}
	hn.ins.getResult = &withKey
	hn.ins.setEnabledResult = &withKey

	for _, ep := range []struct{ name, method, path, body string }{
		{"list", "GET", "/inbounds", ""},
		{"get", "GET", "/inbounds/5", ""},
		{"enable", "PATCH", "/inbounds/5", `{"enabled":true}`},
	} {
		t.Run(ep.name, func(t *testing.T) {
			rec := hn.do(ep.method, apiPath+ep.path, ep.body, withBearer(token))
			if rec.Code != 200 {
				t.Fatalf("token request = %d %s", rec.Code, rec.Body)
			}
			if strings.Contains(rec.Body.String(), "SECRET-KEY") {
				t.Errorf("token response leaks the Reality private key: %s", rec.Body)
			}
			if !strings.Contains(rec.Body.String(), `"public_key":"pub"`) {
				t.Errorf("the public key must stay visible: %s", rec.Body)
			}

			rec = hn.do(ep.method, apiPath+ep.path, ep.body, withCookie(cookie))
			if !strings.Contains(rec.Body.String(), "SECRET-KEY") {
				t.Errorf("session response lost the private key: %s", rec.Body)
			}
		})
	}
	// 脱敏作用在副本上，不能改动 service 返回的对象本身。
	if withKey.TLS.Reality.PrivateKey != "SECRET-KEY" {
		t.Error("redaction mutated the service's object")
	}
}

// Snell 的 PSK 同样是服务端的密钥：令牌拿到的是空串，会话照常读到。
func TestInboundResponsesHideSnellPSKFromTokens(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	_, token := hn.createToken(t, cookie, "ops")
	snell := inbound.Inbound{ID: 6, Name: "s", Protocol: inbound.Snell, Port: 20001, Options: inbound.Options{SnellVersion: 5, PSK: "SECRET-PSK-1234", ObfsMode: "http"}}
	hn.ins.list = []inbound.Inbound{snell}
	hn.ins.getResult = &snell

	for _, path := range []string{"/inbounds", "/inbounds/6"} {
		rec := hn.do("GET", apiPath+path, "", withBearer(token))
		if rec.Code != 200 || strings.Contains(rec.Body.String(), "SECRET-PSK-1234") {
			t.Errorf("token GET %s = %d, leaks the psk: %s", path, rec.Code, rec.Body)
		}
		if !strings.Contains(rec.Body.String(), `"obfs_mode":"http"`) {
			t.Errorf("the other options must stay visible: %s", rec.Body)
		}
		rec = hn.do("GET", apiPath+path, "", withCookie(cookie))
		if !strings.Contains(rec.Body.String(), "SECRET-PSK-1234") {
			t.Errorf("session GET %s lost the psk: %s", path, rec.Body)
		}
	}
	if snell.Options.PSK != "SECRET-PSK-1234" {
		t.Error("redaction mutated the service's object")
	}
}

func TestListInboundsEncodesEmptyAsArray(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	rec := hn.do("GET", apiPath+"/inbounds", "", withCookie(cookie))
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Errorf("empty list = %d %q, want 200 []", rec.Code, rec.Body)
	}
	hn.ins.list = []inbound.Inbound{{ID: 1, Name: "a", Protocol: inbound.VMess, Port: 20000, Enabled: true}}
	rec = hn.do("GET", apiPath+"/inbounds", "", withCookie(cookie))
	if got := decodeBody[[]inbound.Inbound](t, rec); len(got) != 1 || got[0].Name != "a" {
		t.Errorf("list = %+v", got)
	}
}

func TestInboundProtocolsEndpoint(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	rec := hn.do("GET", apiPath+"/inbounds/protocols", "", withCookie(cookie))
	if rec.Code != 200 {
		t.Fatalf("status = %d %s", rec.Code, rec.Body)
	}
	got := decodeBody[[]inbound.ProtocolInfo](t, rec)
	if len(got) != len(inbound.Protocols()) || got[0].Protocol != inbound.VLESS || got[0].TLSModes[0] != inbound.TLSReality {
		t.Errorf("protocols = %+v", got)
	}
	if !strings.Contains(rec.Body.String(), `"transports":[]`) {
		t.Errorf("protocols without a transport layer must encode transports as []: %s", rec.Body)
	}
	if !strings.Contains(rec.Body.String(), `"user_routing":true`) {
		t.Errorf("protocols must say whether route rules can match their users: %s", rec.Body)
	}
	// 页面据此决定显示哪些控件：TCP 选项只给 TCP 协议，TLS 调节项按协议逐项给。
	byProtocol := map[inbound.Protocol]inbound.ProtocolInfo{}
	for _, p := range got {
		byProtocol[p.Protocol] = p
	}
	for p, want := range map[inbound.Protocol]struct {
		network string
		tuning  inbound.TLSTuning
	}{
		inbound.Trojan:    {"tcp", inbound.TLSTuning{SNI: true, ALPN: true, Versions: true}},
		inbound.Hysteria2: {"udp", inbound.TLSTuning{SNI: true}},
		inbound.TUIC:      {"udp", inbound.TLSTuning{SNI: true, ALPN: true}},
		inbound.Naive:     {"tcp", inbound.TLSTuning{SNI: true}},
	} {
		if g := byProtocol[p]; g.Network != want.network || g.TLSTuning != want.tuning {
			t.Errorf("%s: network %q tuning %+v, want %q %+v", p, g.Network, g.TLSTuning, want.network, want.tuning)
		}
	}
	if hn.ins.called() != "" {
		t.Error("the protocol table is static and must not hit the service")
	}
}

func TestInboundErrorMapping(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
		wantInBody string
	}{
		{"invalid input", &inbound.InputError{Msg: "port must be between 1 and 65535"}, 400, "invalid_input", "port must be"},
		{"conflict", &inbound.ConflictError{Msg: `port 1 is already used by inbound "a"`}, 409, "conflict", "already used"},
		{"not found", fmt.Errorf("get: %w", inbound.ErrNotFound), 404, "inbound_not_found", "no such inbound"},
		{"sing-box rejected", &core.CheckError{Output: "bad config"}, 422, "config_rejected", "bad config"},
		{"core would not start", &core.ActivationError{Cause: errors.New("address already in use"), Restored: true}, 500, "core_start_failed", "address already in use"},
		{"unexpected", errors.New("disk exploded: /secret"), 500, "internal", "internal error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hn := newHarness(t)
			cookie := hn.mustLogin(t)
			hn.ins.err = tt.err
			rec := hn.do("POST", apiPath+"/inbounds", `{"name":"x","protocol":"vmess"}`, withCookie(cookie))
			if rec.Code != tt.wantStatus || errorCode(t, rec) != tt.wantCode {
				t.Fatalf("status = %d code %q body %s, want %d %q", rec.Code, errorCode(t, rec), rec.Body, tt.wantStatus, tt.wantCode)
			}
			if !strings.Contains(rec.Body.String(), tt.wantInBody) || strings.Contains(rec.Body.String(), "/secret") {
				t.Errorf("body = %s", rec.Body)
			}
		})
	}
}

func TestInboundRequestValidation(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	tests := []struct {
		name, method, path, body string
		wantStatus               int
		wantCode                 string
	}{
		{"unknown field is rejected", "POST", "/inbounds", `{"name":"x","protocol":"vmess","prot":1}`, 400, "bad_request"},
		{"not json", "POST", "/inbounds", `nope`, 400, "bad_request"},
		{"enabled is required", "PATCH", "/inbounds/1", `{}`, 400, "bad_request"},
		{"id is not a number", "GET", "/inbounds/abc", "", 404, "inbound_not_found"},
		{"id is not a number on update", "PUT", "/inbounds/abc", `{"name":"x"}`, 404, "inbound_not_found"},
		{"id is not a number on delete", "DELETE", "/inbounds/abc", "{}", 404, "inbound_not_found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hn.ins.calls = nil
			rec := hn.do(tt.method, apiPath+tt.path, tt.body, withCookie(cookie))
			if rec.Code != tt.wantStatus || errorCode(t, rec) != tt.wantCode {
				t.Fatalf("status = %d code %q body %s, want %d %q", rec.Code, errorCode(t, rec), rec.Body, tt.wantStatus, tt.wantCode)
			}
			if got := hn.ins.called(); got != "" {
				t.Errorf("a bad request reached the service: %q", got)
			}
		})
	}
}

// 改入站会重启核心；客户端中途断开不能让它半途而废。
func TestInboundWritesSurviveClientDisconnect(t *testing.T) {
	for _, ep := range []struct{ method, path, body, op string }{
		{"POST", "/inbounds", `{"name":"x","protocol":"vmess"}`, "create"},
		{"PUT", "/inbounds/3", `{"name":"x"}`, "update 3"},
		{"PATCH", "/inbounds/3", `{"enabled":false}`, "enable 3"},
		{"DELETE", "/inbounds/3", "{}", "delete 3"},
	} {
		t.Run(ep.op, func(t *testing.T) {
			hn := newHarness(t)
			cookie := hn.mustLogin(t)
			reqCtx, disconnect := context.WithCancel(context.Background())
			defer disconnect()
			hn.ins.onCall = disconnect
			hn.do(ep.method, apiPath+ep.path, ep.body, withCookie(cookie), func(r *http.Request) { *r = *r.WithContext(reqCtx) })

			hn.ins.mu.Lock()
			defer hn.ins.mu.Unlock()
			err, called := hn.ins.ctxErrAt[ep.op]
			if !called {
				t.Fatalf("%s was never called", ep.op)
			}
			if reqCtx.Err() == nil {
				t.Fatal("test setup: the request context was not cancelled")
			}
			if err != nil {
				t.Errorf("ctx error = %v, want it detached from the request's cancellation", err)
			}
		})
	}
}
