package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/core"
)

// fakeCore 记录被调用的操作；HTTP 层只关心"调用了什么、错误怎么映射"，核心本身的行为在 core 包里测。
type fakeCore struct {
	mu       sync.Mutex
	status   core.Status
	err      error
	calls    []string
	ctxErrAt map[string]error // 各操作被调用时 ctx 的状态
	onCall   func()           // 操作被调用时先执行（测试用它模拟"此刻客户端断开"）
}

func (f *fakeCore) Status(context.Context) core.Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status
}

func (f *fakeCore) record(ctx context.Context, op string) error {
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

func (f *fakeCore) Start(ctx context.Context) error   { return f.record(ctx, "start") }
func (f *fakeCore) Stop(ctx context.Context) error    { return f.record(ctx, "stop") }
func (f *fakeCore) Restart(ctx context.Context) error { return f.record(ctx, "restart") }

func (f *fakeCore) called() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.calls, ",")
}

func TestCoreRoutesRequireAuth(t *testing.T) {
	hn := newHarness(t)
	for _, ep := range []struct{ method, path, body string }{
		{"GET", "/core", ""},
		{"POST", "/core/start", `{}`},
		{"POST", "/core/stop", `{}`},
		{"POST", "/core/restart", `{}`},
	} {
		t.Run(ep.method+" "+ep.path, func(t *testing.T) {
			rec := hn.do(ep.method, apiPath+ep.path, ep.body)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", rec.Code)
			}
		})
	}
	if got := hn.core.called(); got != "" {
		t.Errorf("unauthenticated requests reached the core: %q", got)
	}
}

func TestCoreStatusAndActions(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	_, token := hn.createToken(t, cookie, "ops")
	hn.core.status = core.Status{State: core.StateRunning, PID: 4242, Version: "1.14.4", Uptime: 90*time.Second + 400*time.Millisecond, Restarts: 2, LastError: "boom"}
	want := coreStatusResponse{State: "running", PID: 4242, Version: "1.14.4", UptimeSeconds: 90, Restarts: 2, LastError: "boom"}

	// 会话与令牌都可以：核心的状态与启停不属于"只许会话"的端点。
	for name, auth := range map[string]reqOpt{"session": withCookie(cookie), "token": withBearer(token)} {
		t.Run(name, func(t *testing.T) {
			hn.core.calls = nil
			rec := hn.do("GET", apiPath+"/core", "", auth)
			if rec.Code != 200 || decodeBody[coreStatusResponse](t, rec) != want {
				t.Fatalf("GET /core = %d %s, want 200 %+v", rec.Code, rec.Body, want)
			}
			for _, op := range []string{"start", "stop", "restart"} {
				rec := hn.do("POST", apiPath+"/core/"+op, `{}`, auth)
				if rec.Code != 200 || decodeBody[coreStatusResponse](t, rec) != want {
					t.Errorf("POST /core/%s = %d %s, want 200 with the fresh status", op, rec.Code, rec.Body)
				}
			}
			if got := hn.core.called(); got != "start,stop,restart" {
				t.Errorf("calls = %q", got)
			}
		})
	}
}

func TestCoreActionErrorMapping(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
		wantInBody string // 必须出现在响应消息里
		notInBody  string // 不能泄露到响应里
	}{
		{"not installed", fmt.Errorf("start: %w", core.ErrNotInstalled), 409, "core_not_installed", "not installed", ""},
		{"config rejected", &core.CheckError{Output: "unknown outbound type: nope"}, 422, "config_rejected", "unknown outbound type: nope", ""},
		{
			"core would not start",
			&core.ActivationError{Cause: &core.StartupError{Reason: "exit status 1: FATAL address already in use"}, Restored: true},
			500, "core_start_failed", "address already in use", "",
		},
		{"unexpected", errors.New("disk exploded: /secret/path"), 500, "internal", "internal error", "/secret/path"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hn := newHarness(t)
			cookie := hn.mustLogin(t)
			hn.core.err = tt.err
			rec := hn.do("POST", apiPath+"/core/restart", `{}`, withCookie(cookie))
			if rec.Code != tt.wantStatus || errorCode(t, rec) != tt.wantCode {
				t.Fatalf("status = %d code %q body %s, want %d %q", rec.Code, errorCode(t, rec), rec.Body, tt.wantStatus, tt.wantCode)
			}
			if !strings.Contains(rec.Body.String(), tt.wantInBody) {
				t.Errorf("body %s lacks %q", rec.Body, tt.wantInBody)
			}
			if tt.notInBody != "" && strings.Contains(rec.Body.String(), tt.notInBody) {
				t.Errorf("body %s leaks %q", rec.Body, tt.notInBody)
			}
		})
	}
}

// 客户端中途断开不能让操作半途而废（比如重启停了旧进程还没拉起新的）。
func TestCoreActionsSurviveClientDisconnect(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)

	// 请求已通过鉴权、操作开始执行的那一刻，客户端断开。
	reqCtx, disconnect := context.WithCancel(context.Background())
	defer disconnect()
	hn.core.onCall = disconnect
	hn.do("POST", apiPath+"/core/restart", `{}`, withCookie(cookie), func(r *http.Request) { *r = *r.WithContext(reqCtx) })

	hn.core.mu.Lock()
	defer hn.core.mu.Unlock()
	err, called := hn.core.ctxErrAt["restart"]
	if !called {
		t.Fatal("restart was never called")
	}
	if reqCtx.Err() == nil {
		t.Fatal("test setup: the request context was not cancelled")
	}
	if err != nil {
		t.Errorf("restart's ctx error = %v, want it detached from the request's cancellation", err)
	}
}
