package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/backup"
)

// fakeBackup 记下收到的东西。
type fakeBackup struct {
	importErr  error
	exports    int
	imports    int
	passphrase string
	archive    string
}

func (f *fakeBackup) Export(_ context.Context, passphrase string) (*backup.Archive, error) {
	f.exports++
	f.passphrase = passphrase
	file, err := os.CreateTemp("", "fake-backup-*")
	if err != nil {
		return nil, err
	}
	_ = os.Remove(file.Name())
	n, _ := file.WriteString("archive bytes")
	_, _ = file.Seek(0, io.SeekStart)
	return &backup.Archive{File: file, Name: "cantabox-backup-20260101-000000.tar.gz.enc", Size: int64(n)}, nil
}

func (f *fakeBackup) Import(_ context.Context, r io.Reader, passphrase string) (backup.Restored, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return backup.Restored{}, err
	}
	f.imports++
	f.passphrase, f.archive = passphrase, string(b)
	if f.importErr != nil {
		return backup.Restored{}, f.importErr
	}
	return backup.Restored{
		DBInfo:     backup.DBInfo{PanelPath: "restored-path", Username: "boss"},
		CreatedAt:  time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		PreRestore: "backups/pre-restore-20260102-000000.tar.gz",
	}, nil
}

type part struct{ name, value string }

// multipartBody 按给定顺序写各个字段；文件也是一个 part（名字 archive），用 file 标出。
func multipartBody(t *testing.T, parts ...part) (string, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, p := range parts {
		var w io.Writer
		var err error
		if p.name == "archive" {
			w, err = mw.CreateFormFile("archive", "backup.tar.gz")
		} else {
			w, err = mw.CreateFormField(p.name)
		}
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(w, p.value)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.String(), mw.FormDataContentType()
}

func (hn *harness) importBackup(body, contentType string, opts ...reqOpt) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", apiPath+"/backup/import", strings.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	req.Header.Set(uploadHeader, "test")
	for _, o := range opts {
		o(req)
	}
	rec := httptest.NewRecorder()
	hn.h.ServeHTTP(rec, req)
	return rec
}

func TestBackupRequiresSession(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	_, token := hn.createToken(t, cookie, "ci")
	exportBody := `{}`
	body, ct := multipartBody(t, part{"archive", "x"})

	if rec := hn.do("POST", apiPath+"/backup/export", exportBody); rec.Code != http.StatusUnauthorized {
		t.Errorf("export without auth = %d", rec.Code)
	}
	if rec := hn.importBackup(body, ct); rec.Code != http.StatusUnauthorized {
		t.Errorf("import without auth = %d", rec.Code)
	}
	if rec := hn.do("POST", apiPath+"/backup/export", exportBody, withBearer(token)); rec.Code != http.StatusForbidden || errorCode(t, rec) != "session_required" {
		t.Errorf("export with a token = %d %s", rec.Code, rec.Body)
	}
	if rec := hn.importBackup(body, ct, withBearer(token)); rec.Code != http.StatusForbidden || errorCode(t, rec) != "session_required" {
		t.Errorf("import with a token = %d %s", rec.Code, rec.Body)
	}
	if hn.bak.exports != 0 || hn.bak.imports != 0 {
		t.Errorf("a token reached the backup service: %+v", hn.bak)
	}
}

func TestExportBackup(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)

	rec := hn.do("POST", apiPath+"/backup/export", `{"passphrase":"long enough"}`, withCookie(cookie))
	if rec.Code != http.StatusOK || rec.Body.String() != "archive bytes" {
		t.Fatalf("export = %d %q", rec.Code, rec.Body)
	}
	h := rec.Header()
	for k, want := range map[string]string{
		"Content-Type":        "application/octet-stream",
		"Content-Disposition": "attachment; filename=cantabox-backup-20260101-000000.tar.gz.enc",
		"Content-Length":      "13",
		"Cache-Control":       "no-store",
	} {
		if got := h.Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	if hn.bak.passphrase != "long enough" {
		t.Errorf("passphrase = %q", hn.bak.passphrase)
	}
}

// multipart 上传是"简单请求"：没有自定义请求头的（跨站表单发得出来的）一律拒绝，不碰 service。
func TestUploadsRequireCustomHeader(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	for path, field := range map[string]string{"/backup/import": "archive", "/core/versions/upload": "binary"} {
		body, ct := multipartBody(t, part{field, "x"})
		req := httptest.NewRequest("POST", apiPath+path, strings.NewReader(body))
		req.Header.Set("Content-Type", ct)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		hn.h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "bad_request" {
			t.Errorf("POST %s without the header = %d %s, want 400 bad_request", path, rec.Code, rec.Body)
		}
	}
	if hn.bak.imports != 0 || hn.vers.called() != "" {
		t.Errorf("a request without the header reached a service")
	}
}

func TestImportBackup(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)

	body, ct := multipartBody(t, part{"passphrase", "long enough"}, part{"archive", "the archive"})
	rec := hn.importBackup(body, ct, withCookie(cookie))
	if rec.Code != http.StatusOK {
		t.Fatalf("import = %d %s", rec.Code, rec.Body)
	}
	got := decodeBody[restoreResponse](t, rec)
	if got.PanelPath != "restored-path" || got.Username != "boss" || got.PreRestore == "" || got.CreatedAt.IsZero() {
		t.Errorf("response = %+v", got)
	}
	if hn.bak.archive != "the archive" || hn.bak.passphrase != "long enough" {
		t.Errorf("service got archive %q passphrase %q", hn.bak.archive, hn.bak.passphrase)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Error("response is cacheable")
	}

	t.Run("rejected requests", func(t *testing.T) {
		before := hn.bak.imports
		noFile, noFileCT := multipartBody(t, part{"passphrase", "long enough"})
		unknown, unknownCT := multipartBody(t, part{"extra", "1"}, part{"archive", "x"})
		oldField, oldFieldCT := multipartBody(t, part{"password", "x"}, part{"archive", "x"})
		repeated, repeatedCT := multipartBody(t, part{"passphrase", "long enough"}, part{"passphrase", "long enough"}, part{"archive", "x"})
		tests := []struct {
			name, body, ct string
			status         int
			code           string
		}{
			{"JSON instead of multipart", `{}`, "application/json", http.StatusUnsupportedMediaType, "unsupported_media_type"},
			{"no file", noFile, noFileCT, http.StatusBadRequest, "bad_request"},
			{"unknown field", unknown, unknownCT, http.StatusBadRequest, "bad_request"},
			{"the old password field", oldField, oldFieldCT, http.StatusBadRequest, "bad_request"},
			{"repeated field", repeated, repeatedCT, http.StatusBadRequest, "bad_request"},
		}
		for i, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				rec := hn.importBackup(tt.body, tt.ct, withCookie(cookie), fromIP("192.0.2."+string(rune('1'+i))+"0:1"))
				if rec.Code != tt.status || errorCode(t, rec) != tt.code {
					t.Errorf("= %d %s, want %d %s", rec.Code, rec.Body, tt.status, tt.code)
				}
			})
		}
		if hn.bak.imports != before {
			t.Errorf("a rejected request reached the import (%d → %d)", before, hn.bak.imports)
		}
	})

	t.Run("error mapping", func(t *testing.T) {
		tests := []struct {
			err    error
			status int
			code   string
		}{
			{&backup.InvalidError{Msg: "the archive is damaged"}, http.StatusBadRequest, "invalid_backup"},
			{backup.ErrPassphraseRequired, http.StatusBadRequest, "passphrase_required"},
			{backup.ErrBadPassphrase, http.StatusBadRequest, "bad_passphrase"},
			{errors.Join(backup.ErrTooNew, errors.New("archive format 99")), http.StatusUnprocessableEntity, "backup_too_new"},
			{backup.ErrBusy, http.StatusConflict, "conflict"},
			{backup.ErrTooLarge, http.StatusRequestEntityTooLarge, "too_large"},
			{&http.MaxBytesError{Limit: 1}, http.StatusRequestEntityTooLarge, "too_large"},
		}
		for _, tt := range tests {
			t.Run(tt.code, func(t *testing.T) {
				hn.bak.importErr = tt.err
				defer func() { hn.bak.importErr = nil }()
				body, ct := multipartBody(t, part{"archive", "x"})
				rec := hn.importBackup(body, ct, withCookie(cookie))
				var e errorBody
				_ = json.Unmarshal(rec.Body.Bytes(), &e)
				if rec.Code != tt.status || e.Error.Code != tt.code {
					t.Errorf("%v → %d %s, want %d %s", tt.err, rec.Code, rec.Body, tt.status, tt.code)
				}
			})
		}
	})
}

func TestBackupScheduleRoutes(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	_, token := hn.createToken(t, cookie, "ci")
	dir := t.TempDir()

	for _, r := range []struct{ method, path, body string }{
		{"GET", "/backup/schedule", ""},
		{"PUT", "/backup/schedule", `{"every_hours":24,"keep":7,"target":"local","config":{"dir":"/tmp"}}`},
		{"POST", "/backup/run", "{}"},
	} {
		if rec := hn.do(r.method, apiPath+r.path, r.body); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without auth = %d", r.method, r.path, rec.Code)
		}
		if rec := hn.do(r.method, apiPath+r.path, r.body, withBearer(token)); rec.Code != http.StatusForbidden || errorCode(t, rec) != "session_required" {
			t.Errorf("%s %s with a token = %d %s", r.method, r.path, rec.Code, rec.Body)
		}
	}

	rec := hn.do("GET", apiPath+"/backup/schedule", "", withCookie(cookie))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET = %d %s", rec.Code, rec.Body)
	}
	got := decodeBody[scheduleResponse](t, rec)
	if got.Configured || got.EveryHours != 24 || got.Keep != 7 || got.Target != "local" || got.NextRunAt != nil || len(got.Targets) != 3 {
		t.Errorf("default schedule = %+v", got)
	}
	if rec := hn.do("POST", apiPath+"/backup/run", "{}", withCookie(cookie)); rec.Code != http.StatusBadRequest {
		t.Errorf("run before saving = %d %s", rec.Code, rec.Body)
	}

	put := func(body map[string]any, opts ...reqOpt) *httptest.ResponseRecorder {
		b, _ := json.Marshal(body)
		return hn.do("PUT", apiPath+"/backup/schedule", string(b), append([]reqOpt{withCookie(cookie)}, opts...)...)
	}
	local := map[string]any{"enabled": true, "every_hours": 12, "keep": 2, "target": "local", "config": map[string]string{"dir": dir}}
	if rec := put(local); rec.Code != http.StatusOK || !decodeBody[scheduleResponse](t, rec).Configured {
		t.Fatalf("save = %d %s", rec.Code, rec.Body)
	}

	// 远端目标没口令：400。
	dav := map[string]any{"every_hours": 12, "keep": 2, "target": "webdav", "config": map[string]string{"url": "https://dav.example.com/b/", "username": "me", "password": "dav-SECRET"}}
	if rec := put(dav); rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_input" {
		t.Errorf("remote target without a passphrase = %d %s", rec.Code, rec.Body)
	}
	dav["passphrase"] = "pass-SECRET"
	rec = put(dav)
	if rec.Code != http.StatusOK {
		t.Fatalf("save webdav = %d %s", rec.Code, rec.Body)
	}
	// 口令与目标密码绝不回显，只有"已设置"。
	for _, r := range []*httptest.ResponseRecorder{rec, hn.do("GET", apiPath+"/backup/schedule", "", withCookie(cookie))} {
		if strings.Contains(r.Body.String(), "SECRET") {
			t.Errorf("a secret is in the response: %s", r.Body)
		}
		v := decodeBody[scheduleResponse](t, r)
		if !v.PassphraseSet || !v.Set["password"] || v.Config["username"] != "me" || v.Config["url"] != "https://dav.example.com/b/" {
			t.Errorf("response = %+v", v)
		}
	}

	// 只改启停与份数、秘密留空：保持原值。
	same := map[string]any{"enabled": true, "every_hours": 6, "keep": 5, "target": "webdav", "config": map[string]string{"url": "https://dav.example.com/b/", "username": "me"}}
	if rec := put(same); rec.Code != http.StatusOK {
		t.Errorf("schedule-only change = %d %s", rec.Code, rec.Body)
	}

	// 立即备份：202，进行中再点 409（harness 没启动 Run，第一次一直在排队）。
	rec = hn.do("POST", apiPath+"/backup/run", "{}", withCookie(cookie))
	if rec.Code != http.StatusAccepted || !decodeBody[scheduleResponse](t, rec).Running {
		t.Errorf("run = %d %s", rec.Code, rec.Body)
	}
	if rec := hn.do("POST", apiPath+"/backup/run", "{}", withCookie(cookie)); rec.Code != http.StatusConflict || errorCode(t, rec) != "conflict" {
		t.Errorf("second run = %d %s", rec.Code, rec.Body)
	}
}
