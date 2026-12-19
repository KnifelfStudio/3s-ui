package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/health"
)

type fakeHealth struct {
	report health.Report
	err    error
	checks int
}

func (f *fakeHealth) Report() health.Report { return f.report }

func (f *fakeHealth) Refresh(context.Context) (health.Report, error) {
	f.checks++
	return f.report, f.err
}

func TestHealthRoutes(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	_, token := hn.createToken(t, cookie, "monitor")

	for _, ep := range []struct{ method, path string }{{"GET", "/health"}, {"POST", "/health/check"}} {
		if rec := hn.do(ep.method, apiPath+ep.path, "{}"); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without credentials = %d, want 401", ep.method, ep.path, rec.Code)
		}
	}

	// 还没检查过：不是错误，页面显示"正在检查"。
	hn.hlth.report = health.Report{Reason: health.ReasonPending, Results: []health.Result{}}
	rec := hn.do("GET", apiPath+"/health", "", withBearer(token))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"reason":"pending"`) || !strings.Contains(rec.Body.String(), `"checked_at":null`) || !strings.Contains(rec.Body.String(), `"inbounds":[]`) {
		t.Fatalf("pending = %d %s", rec.Code, rec.Body)
	}

	at := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	hn.hlth.report = health.Report{Available: true, CheckedAt: at, Results: []health.Result{
		{Target: health.Target{ID: 3, Name: "hy2", Protocol: "hysteria2", Port: 8444, Network: "udp"}, State: health.StateOccupied, Detail: "taken"},
	}}
	// 令牌可以读缓存。
	rec = hn.do("GET", apiPath+"/health", "", withBearer(token))
	var got healthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != 200 {
		t.Fatalf("get = %d %s (%v)", rec.Code, rec.Body, err)
	}
	want := inboundHealthResponse{InboundID: 3, Name: "hy2", Protocol: "hysteria2", Port: 8444, Network: "udp", State: "occupied_by_other", Detail: "taken"}
	if !got.Available || got.CheckedAt == nil || !got.CheckedAt.Equal(at) || len(got.Inbounds) != 1 || got.Inbounds[0] != want {
		t.Errorf("get = %+v", got)
	}

	// 立即重查：令牌不行，会话可以；限频的错误带 Retry-After。
	if rec := hn.do("POST", apiPath+"/health/check", "{}", withBearer(token)); rec.Code != http.StatusForbidden || errorCode(t, rec) != "session_required" {
		t.Errorf("recheck with a token = %d %s, want 403 session_required", rec.Code, rec.Body)
	}
	if rec := hn.do("POST", apiPath+"/health/check", "{}", withCookie(cookie)); rec.Code != 200 || hn.hlth.checks != 1 {
		t.Errorf("recheck = %d %s (checks %d)", rec.Code, rec.Body, hn.hlth.checks)
	}
	hn.hlth.err = &health.TooSoonError{RetryAfter: 3 * time.Second}
	rec = hn.do("POST", apiPath+"/health/check", "{}", withCookie(cookie))
	if rec.Code != http.StatusTooManyRequests || errorCode(t, rec) != "rate_limited" || rec.Header().Get("Retry-After") != "3" {
		t.Errorf("too soon = %d %s retry-after %q", rec.Code, rec.Body, rec.Header().Get("Retry-After"))
	}
}
