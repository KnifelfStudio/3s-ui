package httpapi

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/diag"
)

type fakeDiag struct {
	report diag.Report
	host   string
}

func (f *fakeDiag) Run(_ context.Context, requestHost string) (diag.Report, error) {
	f.host = requestHost
	return f.report, nil
}

func TestDiagnostics(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	_, token := hn.createToken(t, cookie, "monitor")
	path := apiPath + "/diagnostics"

	if rec := hn.do("POST", path, "{}"); rec.Code != http.StatusUnauthorized {
		t.Errorf("without credentials = %d, want 401", rec.Code)
	}
	if rec := hn.do("POST", path, "{}", withBearer(token)); rec.Code != http.StatusForbidden || errorCode(t, rec) != "session_required" {
		t.Errorf("token = %d %s, want 403 session_required", rec.Code, rec.Body)
	}

	hn.diag.report = diag.Report{RanAt: time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC), Subjects: []diag.Subject{
		{Kind: "inbound", ID: 3, Name: "vless-ws", Findings: []diag.Finding{
			{Check: "cdn", Status: diag.StatusFail, Code: "cdn_port", Params: map[string]string{"port": "31842", "allowed": "2053 / 8443"},
				Link: &diag.Link{Target: "edit-inbound", ID: 3, Tab: "basic"}},
			{Check: "listen", Status: diag.StatusOK, Code: "listen_ok"},
		}},
		{Kind: "panel", Findings: []diag.Finding{{Check: "https", Status: diag.StatusSkip, Code: "panel_no_domain", Link: &diag.Link{Target: "settings-general"}}}},
	}}
	rec := hn.do("POST", path, "{}", withCookie(cookie))
	want := `{"ran_at":"2026-12-11T00:00:00Z","subjects":[` +
		`{"kind":"inbound","id":3,"name":"vless-ws","findings":[` +
		`{"check":"cdn","status":"fail","code":"cdn_port","params":{"allowed":"2053 / 8443","port":"31842"},"link":{"target":"edit-inbound","id":3,"tab":"basic"}},` +
		`{"check":"listen","status":"ok","code":"listen_ok","params":{},"link":null}]},` +
		`{"kind":"panel","id":0,"name":"","findings":[` +
		`{"check":"https","status":"skip","code":"panel_no_domain","params":{},"link":{"target":"settings-general"}}]}]}`
	if got := strings.TrimSpace(rec.Body.String()); rec.Code != 200 || got != want {
		t.Errorf("got %d %s\nwant %s", rec.Code, got, want)
	}
	if hn.diag.host != "example.com" { // httptest 请求的 Host
		t.Errorf("request host = %q", hn.diag.host)
	}
}
