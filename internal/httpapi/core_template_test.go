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

	"github.com/knifelf/3s-ui/internal/core"
)

// fakeCoreTemplate 与 app 的实现一样先检查形状，只是不碰数据库与核心；err 非 nil 时模拟核心拒绝或起不来（模板不变）。
type fakeCoreTemplate struct {
	mu   sync.Mutex
	text string
	err  error
}

func (f *fakeCoreTemplate) Template(context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.text, nil
}

func (f *fakeCoreTemplate) SetTemplate(_ context.Context, text string) (string, error) {
	text = strings.TrimSpace(text)
	if err := core.CheckTemplate(text); err != nil {
		return "", err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return "", f.err
	}
	f.text = text
	return text, nil
}

func TestCoreTemplateRoutesNeedSession(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	_, token := hn.createToken(t, cookie, "ci")
	for _, r := range []struct{ method, body string }{
		{"GET", ""},
		{"PUT", `{"template":"{}"}`},
	} {
		if rec := hn.do(r.method, apiPath+"/core/template", r.body); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s without auth = %d", r.method, rec.Code)
		}
		if rec := hn.do(r.method, apiPath+"/core/template", r.body, withBearer(token)); rec.Code != http.StatusForbidden || errorCode(t, rec) != "session_required" {
			t.Errorf("%s with a token = %d %s", r.method, rec.Code, rec.Body)
		}
	}
}

type templateBody struct {
	Template string `json:"template"`
}

func TestCoreTemplateRoundTrip(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	const ntp = `{"ntp":{}}`

	rec := hn.do("GET", apiPath+"/core/template", "", withCookie(cookie))
	if rec.Code != http.StatusOK || decodeBody[templateBody](t, rec).Template != "" {
		t.Fatalf("GET before saving = %d %s, want an empty template", rec.Code, rec.Body)
	}
	body, _ := json.Marshal(templateBody{Template: " " + ntp + "\n"})
	rec = hn.do("PUT", apiPath+"/core/template", string(body), withCookie(cookie))
	if rec.Code != http.StatusOK || decodeBody[templateBody](t, rec).Template != ntp {
		t.Fatalf("PUT = %d %s, want the saved text without surrounding whitespace", rec.Code, rec.Body)
	}
	rec = hn.do("GET", apiPath+"/core/template", "", withCookie(cookie))
	if got := decodeBody[templateBody](t, rec).Template; got != ntp {
		t.Errorf("GET after saving = %q", got)
	}

	// 一份接近上限、引号多的模板：转义之后的请求体仍要放得下 JSON 请求体的上限。
	var big strings.Builder
	big.WriteString("{\n")
	for i := 0; big.Len() < core.MaxTemplateBytes-64; i++ {
		fmt.Fprintf(&big, "  \"key%04d\": \"v\",\n", i)
	}
	big.WriteString("  \"end\": 1\n}")
	body, _ = json.Marshal(templateBody{Template: big.String()})
	if rec := hn.do("PUT", apiPath+"/core/template", string(body), withCookie(cookie)); rec.Code != http.StatusOK {
		t.Errorf("PUT of a %d-byte template = %d %s", big.Len(), rec.Code, rec.Body)
	}
}

func TestCoreTemplateErrors(t *testing.T) {
	const ntp = `{"ntp":{}}`
	tests := []struct {
		name       string
		body       string
		injected   error
		wantStatus int
		wantCode   string
		wantMsg    string // message 里要有的子串
	}{
		{"not an object", `{"template":"[1]"}`, nil, 400, "invalid_input", "JSON object"},
		{"managed key", `{"template":"{\"inbounds\":[]}"}`, nil, 400, "invalid_input", "inbounds"},
		{"unknown field", `{"template":"{}","extra":1}`, nil, 400, "bad_request", ""},
		{"sing-box rejects", `{"template":"{\"ntp\":{\"x\":1}}"}`, &core.CheckError{Output: "bad ntp"}, 422, "config_rejected", "bad ntp"},
		{"core cannot start", `{"template":"{\"ntp\":{\"x\":1}}"}`, &core.ActivationError{Cause: errors.New("boom")}, 500, "core_start_failed", "boom"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hn := newHarness(t)
			cookie := hn.mustLogin(t)
			seed, _ := json.Marshal(templateBody{Template: ntp})
			if rec := hn.do("PUT", apiPath+"/core/template", string(seed), withCookie(cookie)); rec.Code != http.StatusOK {
				t.Fatalf("seeding the template = %d %s", rec.Code, rec.Body)
			}
			hn.ctpl.err = tt.injected
			rec := hn.do("PUT", apiPath+"/core/template", tt.body, withCookie(cookie))
			if rec.Code != tt.wantStatus || errorCode(t, rec) != tt.wantCode || !strings.Contains(rec.Body.String(), tt.wantMsg) {
				t.Fatalf("PUT = %d %s; want %d %s containing %q", rec.Code, rec.Body, tt.wantStatus, tt.wantCode, tt.wantMsg)
			}
			// 失败的保存不改动已有的模板。
			rec = hn.do("GET", apiPath+"/core/template", "", withCookie(cookie))
			if got := decodeBody[templateBody](t, rec).Template; got != ntp {
				t.Errorf("template after a failed save = %q, want it unchanged", got)
			}
		})
	}
}
