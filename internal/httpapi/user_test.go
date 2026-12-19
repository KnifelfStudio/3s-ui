package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/core"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

// fakeUsers 记录收到的调用；用户的业务规则在 user 包里测，这里只关心 HTTP 层怎么转发、怎么映射错误。
type fakeUsers struct {
	mu       sync.Mutex
	list     []user.User
	err      error
	calls    []string
	ctxErrAt map[string]error
	onCall   func()
	got      user.Input // 最近一次收到的 Input
	enabled  bool       // 最近一次 SetEnabled 的参数
}

func (f *fakeUsers) record(ctx context.Context, op string) error {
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

func (f *fakeUsers) List(ctx context.Context) ([]user.User, error) {
	return f.list, f.record(ctx, "list")
}

func (f *fakeUsers) Get(ctx context.Context, id int64) (user.User, error) {
	return user.User{ID: id, Name: "got", Enabled: true, InboundIDs: []int64{1}}, f.record(ctx, fmt.Sprintf("get %d", id))
}

func (f *fakeUsers) Create(ctx context.Context, in user.Input) (user.User, error) {
	f.got = in
	return user.User{ID: 5, Name: in.Name, Enabled: true, QuotaBytes: in.QuotaBytes, ExpiresAt: in.ExpiresAt, ResetDay: in.ResetDay, InboundIDs: in.InboundIDs, SubToken: "SUB-TOKEN"}, f.record(ctx, "create")
}

func (f *fakeUsers) Update(ctx context.Context, id int64, in user.Input) (user.User, error) {
	f.got = in
	return user.User{ID: id, Name: in.Name, Enabled: true, InboundIDs: in.InboundIDs}, f.record(ctx, fmt.Sprintf("update %d", id))
}

func (f *fakeUsers) SetEnabled(ctx context.Context, id int64, enabled bool) (user.User, error) {
	f.enabled = enabled
	return user.User{ID: id, Enabled: enabled}, f.record(ctx, fmt.Sprintf("enable %d", id))
}

func (f *fakeUsers) Delete(ctx context.Context, id int64) error {
	return f.record(ctx, fmt.Sprintf("delete %d", id))
}

func (f *fakeUsers) called() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.calls, ",")
}

var userEndpoints = []struct{ method, path, body string }{
	{"GET", "/users", ""},
	{"POST", "/users", `{"name":"x"}`},
	{"GET", "/users/1", ""},
	{"PUT", "/users/1", `{"name":"x"}`},
	{"PATCH", "/users/1", `{"enabled":false}`},
	{"DELETE", "/users/1", "{}"},
	{"POST", "/users/1/subscription/reset", "{}"},
}

func TestUserRoutesRequireAuth(t *testing.T) {
	hn := newHarness(t)
	for _, ep := range userEndpoints {
		t.Run(ep.method+" "+ep.path, func(t *testing.T) {
			if rec := hn.do(ep.method, apiPath+ep.path, ep.body); rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", rec.Code)
			}
		})
	}
	if got := hn.users.called(); got != "" || len(hn.subs.resets) != 0 {
		t.Errorf("unauthenticated requests reached the service: %q, resets %v", got, hn.subs.resets)
	}
}

// 用户管理等于发放代理访问权，API Token 一概不行（包括读取）。
func TestUserRoutesAreSessionOnly(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	_, token := hn.createToken(t, cookie, "ops")
	for _, ep := range userEndpoints {
		t.Run(ep.method+" "+ep.path, func(t *testing.T) {
			rec := hn.do(ep.method, apiPath+ep.path, ep.body, withBearer(token))
			if rec.Code != http.StatusForbidden || errorCode(t, rec) != "session_required" {
				t.Fatalf("with a token = %d %s, want 403 session_required", rec.Code, rec.Body)
			}
		})
	}
	if got := hn.users.called(); got != "" || len(hn.subs.resets) != 0 {
		t.Errorf("token requests reached the service: %q, resets %v", got, hn.subs.resets)
	}
}

func TestUserCRUDRoutes(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	opt := withCookie(cookie)

	rec := hn.do("POST", apiPath+"/users",
		`{"name":"alice","quota_bytes":1024,"expires_at":"2027-01-02T03:04:05Z","reset_day":7,"inbound_ids":[1,2]}`, opt)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body)
	}
	if got := hn.users.got; got.Name != "alice" || got.QuotaBytes != 1024 || got.ResetDay != 7 || len(got.InboundIDs) != 2 ||
		got.ExpiresAt == nil || !got.ExpiresAt.Equal(time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)) {
		t.Errorf("service got %+v", got)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["id"] != float64(5) || body["name"] != "alice" || body["enabled"] != true || body["expires_at"] != "2027-01-02T03:04:05Z" {
		t.Errorf("create body = %s", rec.Body)
	}
	// 响应里没有凭据，也没有订阅令牌。
	if strings.Contains(rec.Body.String(), "SUB-TOKEN") || strings.Contains(rec.Body.String(), "sub_token") ||
		strings.Contains(rec.Body.String(), "uuid") || strings.Contains(rec.Body.String(), "password") {
		t.Errorf("create body leaks secrets: %s", rec.Body)
	}

	if rec := hn.do("GET", apiPath+"/users/3", "", opt); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"id":3`) {
		t.Errorf("get = %d %s", rec.Code, rec.Body)
	}
	if rec := hn.do("PUT", apiPath+"/users/3", `{"name":"bob","inbound_ids":[]}`, opt); rec.Code != 200 || hn.users.got.Name != "bob" {
		t.Errorf("put = %d %s, service got %+v", rec.Code, rec.Body, hn.users.got)
	}
	rec = hn.do("PATCH", apiPath+"/users/3", `{"enabled":false}`, opt)
	if rec.Code != 200 || hn.users.enabled || !strings.Contains(rec.Body.String(), `"enabled":false`) {
		t.Errorf("patch = %d %s, enabled = %v", rec.Code, rec.Body, hn.users.enabled)
	}
	if rec := hn.do("DELETE", apiPath+"/users/3", "{}", opt); rec.Code != http.StatusNoContent {
		t.Errorf("delete = %d %s", rec.Code, rec.Body)
	}
	if got, want := hn.users.called(), "create,get 3,update 3,enable 3,delete 3"; got != want {
		t.Errorf("calls = %q, want %q", got, want)
	}
}

func TestListUsersEncodesEmptyAsArray(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	if rec := hn.do("GET", apiPath+"/users", "", withCookie(cookie)); strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Errorf("empty list body = %q, want []", rec.Body)
	}
	// 没有绑定入站的用户，inbound_ids 也是 []，不是 null。
	hn.users.list = []user.User{{ID: 1, Name: "a"}}
	rec := hn.do("GET", apiPath+"/users", "", withCookie(cookie))
	if !strings.Contains(rec.Body.String(), `"inbound_ids":[]`) {
		t.Errorf("body = %s, want inbound_ids as []", rec.Body)
	}
}

// 用户响应带本周期已用流量和状态，前端据此显示标记；字符串取值是 API 约定。
func TestUserResponseCarriesUsageAndState(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	hn.users.list = []user.User{
		{ID: 1, Name: "a", Enabled: true, QuotaBytes: 100, Used: 100, State: user.StateExhausted},
		{ID: 2, Name: "b", Enabled: true, State: user.StateExpiring},
		{ID: 3, Name: "c", State: user.StateDisabled},
		{ID: 4, Name: "d", Enabled: true, State: user.StateExpired},
		{ID: 5, Name: "e", Enabled: true, State: user.StateActive},
	}
	rec := hn.do("GET", apiPath+"/users", "", withCookie(cookie))
	var got []struct {
		UsedBytes int64  `json:"used_bytes"`
		State     string `json:"state"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	wantStates := []string{"exhausted", "expiring", "disabled", "expired", "active"}
	for i, w := range wantStates {
		if got[i].State != w {
			t.Errorf("user %d state = %q, want %q", i+1, got[i].State, w)
		}
	}
	if got[0].UsedBytes != 100 {
		t.Errorf("used_bytes = %d, want 100", got[0].UsedBytes)
	}
}

func TestUserErrorMapping(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
		wantInBody string
	}{
		{"invalid input", &user.InputError{Msg: "name must be 1-64 characters"}, 400, "invalid_input", "name must be"},
		{"conflict", &user.ConflictError{Msg: `a user named "a" already exists`}, 409, "conflict", "already exists"},
		{"not found", fmt.Errorf("get: %w", user.ErrNotFound), 404, "user_not_found", "no such user"},
		{"sing-box rejected", &core.CheckError{Output: "bad config"}, 422, "config_rejected", "bad config"},
		{"core would not start", &core.ActivationError{Cause: errors.New("address already in use"), Restored: true}, 500, "core_start_failed", "address already in use"},
		{"unexpected", errors.New("disk exploded: /secret"), 500, "internal", "internal error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hn := newHarness(t)
			cookie := hn.mustLogin(t)
			hn.users.err = tt.err
			rec := hn.do("POST", apiPath+"/users", `{"name":"x"}`, withCookie(cookie))
			if rec.Code != tt.wantStatus || errorCode(t, rec) != tt.wantCode {
				t.Fatalf("status = %d code %q body %s, want %d %q", rec.Code, errorCode(t, rec), rec.Body, tt.wantStatus, tt.wantCode)
			}
			if !strings.Contains(rec.Body.String(), tt.wantInBody) || strings.Contains(rec.Body.String(), "/secret") {
				t.Errorf("body = %s", rec.Body)
			}
		})
	}
}

func TestUserRequestValidation(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	tests := []struct {
		name, method, path, body string
		wantStatus               int
		wantCode                 string
	}{
		{"unknown field is rejected", "POST", "/users", `{"name":"x","enabled":false}`, 400, "bad_request"},
		{"not json", "POST", "/users", `nope`, 400, "bad_request"},
		{"bad expiry time", "POST", "/users", `{"name":"x","expires_at":"tomorrow"}`, 400, "bad_request"},
		// PUT 是整体替换：漏写 inbound_ids 会解除全部绑定、销毁凭据，所以必须显式给出（空数组表示有意全部解除）。
		{"put without inbound_ids", "PUT", "/users/1", `{"name":"x","quota_bytes":1}`, 400, "bad_request"},
		{"put with null inbound_ids", "PUT", "/users/1", `{"name":"x","inbound_ids":null}`, 400, "bad_request"},
		{"enabled is required", "PATCH", "/users/1", `{}`, 400, "bad_request"},
		{"id is not a number", "GET", "/users/abc", "", 404, "user_not_found"},
		{"id is not a number on update", "PUT", "/users/abc", `{"name":"x"}`, 404, "user_not_found"},
		{"id is not a number on patch", "PATCH", "/users/abc", `{"enabled":true}`, 404, "user_not_found"},
		{"id is not a number on delete", "DELETE", "/users/abc", "{}", 404, "user_not_found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hn.users.calls = nil
			rec := hn.do(tt.method, apiPath+tt.path, tt.body, withCookie(cookie))
			if rec.Code != tt.wantStatus || errorCode(t, rec) != tt.wantCode {
				t.Fatalf("status = %d code %q body %s, want %d %q", rec.Code, errorCode(t, rec), rec.Body, tt.wantStatus, tt.wantCode)
			}
			if got := hn.users.called(); got != "" {
				t.Errorf("a bad request reached the service: %q", got)
			}
		})
	}
}

// 改用户会重启核心；客户端中途断开不能让它半途而废。
func TestUserWritesSurviveClientDisconnect(t *testing.T) {
	for _, ep := range []struct{ method, path, body, op string }{
		{"POST", "/users", `{"name":"x"}`, "create"},
		{"PUT", "/users/3", `{"name":"x","inbound_ids":[]}`, "update 3"},
		{"PATCH", "/users/3", `{"enabled":false}`, "enable 3"},
		{"DELETE", "/users/3", "{}", "delete 3"},
	} {
		t.Run(ep.op, func(t *testing.T) {
			hn := newHarness(t)
			cookie := hn.mustLogin(t)
			reqCtx, disconnect := context.WithCancel(context.Background())
			defer disconnect()
			hn.users.onCall = disconnect
			hn.do(ep.method, apiPath+ep.path, ep.body, withCookie(cookie), func(r *http.Request) { *r = *r.WithContext(reqCtx) })

			hn.users.mu.Lock()
			defer hn.users.mu.Unlock()
			err, called := hn.users.ctxErrAt[ep.op]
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

// 手填凭据（默认密码、各入站的 UUID 或密码）原样交给 service，格式由 service 检查。
func TestUserTypedCredentialsReachTheService(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	opt := withCookie(cookie)
	const uuid = `{"inbound_id":1,"uuid":"0b8f3a52-6c1d-4f0e-9a77-3d2f5c1e8b90"}`

	for _, tc := range []struct{ name, method, path, body string }{
		{"create with a default password", "POST", "/users", `{"name":"a","default_password":"Sup3r-secret.pw","inbound_ids":[1]}`},
		{"create with a typed uuid", "POST", "/users", `{"name":"a","inbound_ids":[1],"credentials":[` + uuid + `]}`},
		{"update with a typed uuid", "PUT", "/users/3", `{"name":"a","inbound_ids":[1],"credentials":[` + uuid + `]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if rec := hn.do(tc.method, apiPath+tc.path, tc.body, opt); rec.Code/100 != 2 {
				t.Fatalf("= %d %s", rec.Code, rec.Body)
			}
			got := hn.users.got
			if got.DefaultPassword == "" && len(got.Credentials) == 0 {
				t.Errorf("the service did not get the typed credentials: %+v", got)
			}
			hn.users.calls = nil
		})
	}
}
