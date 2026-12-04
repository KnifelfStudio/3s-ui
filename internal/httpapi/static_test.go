package httpapi

import (
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

const testBase = "/testpanel/"

func TestSPA(t *testing.T) {
	built := fstest.MapFS{
		"index.html":    {Data: []byte(`<html><head><title>x</title></head><body>app</body></html>`)},
		"assets/app.js": {Data: []byte("console.log(1)")},
	}
	notBuilt := fstest.MapFS{".gitkeep": {}}
	noHead := fstest.MapFS{"index.html": {Data: []byte("<html>app</html>")}}

	tests := []struct {
		name       string
		fsys       fstest.MapFS
		method     string
		target     string
		wantStatus int
		wantBody   string // 为空则不检查
	}{
		{"root serves index", built, "GET", "/", 200, "app"},
		{"existing asset", built, "GET", "/assets/app.js", 200, "console.log(1)"},
		{"client route falls back to index", built, "GET", "/inbounds/3", 200, "app"},
		{"directory falls back to index", built, "GET", "/assets", 200, "app"},
		{"missing asset is a real 404", built, "GET", "/assets/gone.js", 404, ""},
		{"traversal rejected", built, "GET", "/../../etc/passwd", 400, ""},
		{"head allowed", built, "HEAD", "/", 200, ""},
		{"post rejected", built, "POST", "/", 405, ""},
		{"frontend not built", notBuilt, "GET", "/", 503, "make build"},
		{"index without <head> is refused", noHead, "GET", "/", 500, "<head>"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			spa(tt.fsys, testBase).ServeHTTP(rec, httptest.NewRequest(tt.method, tt.target, nil))

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if !strings.Contains(rec.Body.String(), tt.wantBody) {
				t.Errorf("body = %q, want it to contain %q", rec.Body.String(), tt.wantBody)
			}
		})
	}
}

// 每一条会落到 index.html 的路径都必须带上 <base href>，否则深层前端路由下相对资源路径会错位。
func TestSPAInjectsBase(t *testing.T) {
	fsys := fstest.MapFS{"index.html": {Data: []byte(`<html><head><script src="./assets/a.js"></script></head></html>`)}}
	wantBase := `<head><base href="/testpanel/">`

	for _, target := range []string{"/", "/login", "/inbounds/3", "/index.html"} {
		t.Run(target, func(t *testing.T) {
			rec := httptest.NewRecorder()
			spa(fsys, testBase).ServeHTTP(rec, httptest.NewRequest("GET", target, nil))
			if rec.Code != 200 {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			if !strings.Contains(rec.Body.String(), wantBase) {
				t.Errorf("body = %q, want it to contain %q", rec.Body.String(), wantBase)
			}
			if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
				t.Errorf("Content-Type = %q, want text/html", ct)
			}
		})
	}

	t.Run("base is escaped", func(t *testing.T) {
		rec := httptest.NewRecorder()
		spa(fsys, `/"><script>/`).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
		if strings.Contains(rec.Body.String(), `"><script>`) {
			t.Errorf("base was injected unescaped: %q", rec.Body.String())
		}
	})
}
