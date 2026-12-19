package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/conns"
)

type fakeConns struct {
	report     conns.Report
	err        error
	closed     []string
	closedUser int64
}

func (f *fakeConns) List(context.Context) (conns.Report, error) { return f.report, f.err }

func (f *fakeConns) Close(_ context.Context, id string) error {
	if f.err != nil {
		return f.err
	}
	f.closed = append(f.closed, id)
	return nil
}

func (f *fakeConns) CloseUser(_ context.Context, id int64) (int, error) {
	f.closedUser = id
	return 2, f.err
}

func TestConnectionRoutes(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	_, token := hn.createToken(t, cookie, "monitor")

	// 列表里有客户端 IP 与访问的域名：令牌不能读，更不能断开。
	for _, ep := range []struct{ method, path, body string }{
		{"GET", "/connections", ""},
		{"DELETE", "/connections/x", "{}"},
		{"DELETE", "/users/1/connections", "{}"},
	} {
		if rec := hn.do(ep.method, apiPath+ep.path, ep.body); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without credentials = %d, want 401", ep.method, ep.path, rec.Code)
		}
		if rec := hn.do(ep.method, apiPath+ep.path, ep.body, withBearer(token)); rec.Code != http.StatusForbidden || errorCode(t, rec) != "session_required" {
			t.Errorf("%s %s with a token = %d %s, want 403 session_required", ep.method, ep.path, rec.Code, rec.Body)
		}
	}

	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	hn.conns.report = conns.Report{Available: true, Now: now, Conns: []conns.Conn{{
		ID: "c1", Network: "tcp", InboundID: 2, UserID: 7, Source: netip.MustParseAddrPort("[2001:db8::1]:5000"),
		Destination: "example.com:443", Outbound: "direct", Start: now.Add(-time.Minute), Up: 10, Down: 20,
	}}}
	rec := hn.do("GET", apiPath+"/connections", "", withCookie(cookie))
	if rec.Code != 200 {
		t.Fatalf("list = %d %s", rec.Code, rec.Body)
	}
	var got connsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := connResponse{ID: "c1", Network: "tcp", InboundID: 2, UserID: 7, SourceIP: "2001:db8::1", SourcePort: 5000,
		Destination: "example.com:443", Outbound: "direct", Start: now.Add(-time.Minute), UpBytes: 10, DownBytes: 20}
	if !got.Available || !got.Now.Equal(now) || len(got.Connections) != 1 || got.Connections[0] != want {
		t.Errorf("list = %+v", got)
	}

	hn.conns.report = conns.Report{Reason: conns.ReasonUnsupported, Conns: []conns.Conn{}}
	rec = hn.do("GET", apiPath+"/connections", "", withCookie(cookie))
	if !strings.Contains(rec.Body.String(), `"available":false`) || !strings.Contains(rec.Body.String(), `"reason":"unsupported"`) || !strings.Contains(rec.Body.String(), `"connections":[]`) {
		t.Errorf("unsupported: %s", rec.Body)
	}

	if rec := hn.do("DELETE", apiPath+"/connections/c1", "{}", withCookie(cookie)); rec.Code != http.StatusNoContent || len(hn.conns.closed) != 1 || hn.conns.closed[0] != "c1" {
		t.Errorf("close = %d %s, closed %v", rec.Code, rec.Body, hn.conns.closed)
	}
	rec = hn.do("DELETE", apiPath+"/users/7/connections", "{}", withCookie(cookie))
	if rec.Code != 200 || hn.conns.closedUser != 7 || !strings.Contains(rec.Body.String(), `"closed":2`) {
		t.Errorf("close user = %d %s", rec.Code, rec.Body)
	}

	for _, tt := range []struct {
		err    error
		status int
		code   string
	}{
		{conns.ErrNotFound, http.StatusNotFound, "connection_not_found"},
		{conns.ErrNotRunning, http.StatusServiceUnavailable, "core_not_running"},
		{conns.ErrUnsupported, http.StatusServiceUnavailable, "clash_api_unsupported"},
	} {
		hn.conns.err = tt.err
		if rec := hn.do("DELETE", apiPath+"/connections/c1", "{}", withCookie(cookie)); rec.Code != tt.status || errorCode(t, rec) != tt.code {
			t.Errorf("%v: %d %s, want %d %s", tt.err, rec.Code, rec.Body, tt.status, tt.code)
		}
	}
}
