package httpapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/core"
)

// fakeVersions 记录调用；err 模拟 service 的检查失败。
// 版本管理本身的行为在 core 包里测，这里只看路由、权限与错误映射。
type fakeVersions struct {
	mu       sync.Mutex
	view     core.VersionsView
	list     core.ReleaseList
	err      error
	calls    []string
	uploaded string
}

func (f *fakeVersions) record(call string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
	return f.err
}

func (f *fakeVersions) called() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.calls, ",")
}

func (f *fakeVersions) List(context.Context) (core.VersionsView, error) { return f.view, nil }
func (f *fakeVersions) Releases(context.Context) (core.ReleaseList, error) {
	return f.list, nil
}

func (f *fakeVersions) SetSource(_ context.Context, c core.ReleaseSourceConfig) (core.ReleaseSourceConfig, error) {
	if err := f.record("source " + c.Repo); err != nil {
		return core.ReleaseSourceConfig{}, err
	}
	return c, nil
}

func (f *fakeVersions) Install(_ context.Context, version string, accept bool) error {
	return f.record(fmt.Sprintf("install %s %v", version, accept))
}

func (f *fakeVersions) Upload(_ context.Context, r io.Reader, accept bool) error {
	b, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	f.mu.Lock()
	f.uploaded = string(b)
	f.mu.Unlock()
	return f.record(fmt.Sprintf("upload %v", accept))
}

func (f *fakeVersions) Switch(_ context.Context, id string, accept bool) error {
	return f.record(fmt.Sprintf("switch %s %v", id, accept))
}

func (f *fakeVersions) Rollback(_ context.Context, accept bool) error {
	return f.record(fmt.Sprintf("rollback %v", accept))
}

func (f *fakeVersions) Delete(_ context.Context, id string) error { return f.record("delete " + id) }

func (hn *harness) uploadCore(body, contentType string, opts ...reqOpt) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", apiPath+"/core/versions/upload", strings.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	req.Header.Set(uploadHeader, "test")
	for _, o := range opts {
		o(req)
	}
	rec := httptest.NewRecorder()
	hn.h.ServeHTTP(rec, req)
	return rec
}

func TestCoreVersionRoutesPermissions(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	_, token := hn.createToken(t, cookie, "ops")

	// 读取令牌也可以。
	for _, path := range []string{"/core/versions", "/core/releases"} {
		if rec := hn.do("GET", apiPath+path, "", withBearer(token)); rec.Code != 200 {
			t.Errorf("GET %s with a token = %d %s, want 200", path, rec.Code, rec.Body)
		}
	}
	// 会运行核心、改来源、删版本的只认会话。
	for _, ep := range []struct{ method, path, body string }{
		{"POST", "/core/versions/install", `{"version":"1.14.5"}`},
		{"POST", "/core/versions/switch", `{"id":"1.14.5+0123abcd"}`},
		{"POST", "/core/versions/rollback", `{}`},
		{"PUT", "/core/release-source", `{"repo":"me/core","asset":"x-{version}"}`},
		{"DELETE", "/core/versions/1.14.5+0123abcd", `{}`},
	} {
		if rec := hn.do(ep.method, apiPath+ep.path, ep.body, withBearer(token)); rec.Code != 403 || errorCode(t, rec) != "session_required" {
			t.Errorf("%s %s with a token = %d %s, want 403 session_required", ep.method, ep.path, rec.Code, rec.Body)
		}
	}
	body, ct := multipartBody(t, part{"binary", "x"})
	if rec := hn.uploadCore(body, ct, withBearer(token)); rec.Code != 403 || errorCode(t, rec) != "session_required" {
		t.Errorf("upload with a token = %d %s, want 403", rec.Code, rec.Body)
	}
	if got := hn.vers.called(); got != "" {
		t.Errorf("token requests reached the service: %q", got)
	}
}

func TestCoreVersionActions(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)

	for _, ep := range []struct{ path, body, call string }{
		{"/core/versions/install", `{"version":"1.14.5","accept_no_stats":true}`, "install 1.14.5 true"},
		{"/core/versions/switch", `{"id":"1.14.5+0123abcd"}`, "switch 1.14.5+0123abcd false"},
		{"/core/versions/rollback", `{}`, "rollback false"},
	} {
		hn.vers.calls = nil
		rec := hn.do("POST", apiPath+ep.path, ep.body, withCookie(cookie))
		if rec.Code != http.StatusAccepted || hn.vers.called() != ep.call {
			t.Errorf("POST %s = %d %s calls %q, want 202 and %q", ep.path, rec.Code, rec.Body, hn.vers.called(), ep.call)
		}
	}

	// 上传：字段在文件之前，接受缺统计的勾选随字段带上。
	hn.vers.calls = nil
	body, ct := multipartBody(t, part{"accept_no_stats", "true"}, part{"binary", "the core"})
	if rec := hn.uploadCore(body, ct, withCookie(cookie)); rec.Code != http.StatusAccepted || hn.vers.called() != "upload true" || hn.vers.uploaded != "the core" {
		t.Errorf("upload = %d %s calls %q uploaded %q", rec.Code, rec.Body, hn.vers.called(), hn.vers.uploaded)
	}
	noFile, noFileCT := multipartBody(t, part{"accept_no_stats", "true"})
	unknown, unknownCT := multipartBody(t, part{"extra", "1"}, part{"binary", "x"})
	oldField, oldFieldCT := multipartBody(t, part{"password", "x"}, part{"binary", "x"})
	for name, tt := range map[string]struct {
		body, ct   string
		wantStatus int
		wantCode   string
	}{
		"no file":                {noFile, noFileCT, 400, "bad_request"},
		"unknown field":          {unknown, unknownCT, 400, "bad_request"},
		"the old password field": {oldField, oldFieldCT, 400, "bad_request"},
		"json":                   {`{}`, "application/json", 415, "unsupported_media_type"},
	} {
		if rec := hn.uploadCore(tt.body, tt.ct, withCookie(cookie)); rec.Code != tt.wantStatus || errorCode(t, rec) != tt.wantCode {
			t.Errorf("%s: upload = %d %s, want %d %s", name, rec.Code, rec.Body, tt.wantStatus, tt.wantCode)
		}
	}

	if rec := hn.do("DELETE", apiPath+"/core/versions/1.14.4+0123abcd", `{}`, withCookie(cookie)); rec.Code != 204 || !strings.HasSuffix(hn.vers.called(), "delete 1.14.4+0123abcd") {
		t.Errorf("DELETE = %d, calls %q", rec.Code, hn.vers.called())
	}
}

func TestCoreVersionErrorMapping(t *testing.T) {
	tests := []struct {
		err        error
		wantStatus int
		wantCode   string
	}{
		{core.ErrUpgradeBusy, 409, "conflict"},
		{core.ErrVersionInUse, 409, "conflict"},
		{core.ErrNoStats, 400, "core_no_stats"},
		{core.ErrCustomBinary, 409, "core_custom_path"},
		{fmt.Errorf("%w: 9.9.9", core.ErrVersionNotFound), 404, "core_version_not_found"},
		{fmt.Errorf("%w: i/o timeout", core.ErrReleasesUnavailable), 502, "releases_unavailable"},
		{&core.InputError{Msg: "no sha256 digest"}, 400, "invalid_input"},
	}
	for _, tt := range tests {
		t.Run(tt.wantCode, func(t *testing.T) {
			hn := newHarness(t)
			cookie := hn.mustLogin(t)
			hn.vers.err = tt.err
			rec := hn.do("POST", apiPath+"/core/versions/install", `{"version":"9.9.9"}`, withCookie(cookie))
			if rec.Code != tt.wantStatus || errorCode(t, rec) != tt.wantCode {
				t.Fatalf("install = %d %s, want %d %s", rec.Code, rec.Body, tt.wantStatus, tt.wantCode)
			}
		})
	}
}

func TestCoreVersionsResponse(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	hn.vers.view = core.VersionsView{
		Current: "1.14.4+0123abcd", Previous: "1.14.3+0123abcd", Keep: 3,
		Installed: []core.InstalledVersion{{ID: "1.14.4+0123abcd", Version: "1.14.4", V2RayAPI: true, Source: "upload", InstalledAt: at, Size: 42}},
		Op:        &core.Op{Kind: core.OpInstall, Target: "1.14.5", Stage: core.StageDownloading, StartedAt: at},
		Last:      &core.OpResult{Kind: core.OpUpload, ID: "1.14.5+0123abcd", Err: &core.CheckError{Output: "unknown field"}, StartedAt: at, FinishedAt: at},
	}
	rec := hn.do("GET", apiPath+"/core/versions", "", withCookie(cookie))
	got := decodeBody[versionsResponse](t, rec)
	if rec.Code != 200 || got.Current != "1.14.4+0123abcd" || len(got.Installed) != 1 || !got.Installed[0].V2RayAPI || got.Installed[0].ID != "1.14.4+0123abcd" ||
		got.Op == nil || got.Op.Stage != "downloading" || got.Last == nil || got.Last.OK || got.Last.Code != "config_rejected" || !strings.Contains(got.Last.Message, "unknown field") {
		t.Fatalf("GET /core/versions = %d %+v", rec.Code, got)
	}

	hn.vers.list = core.ReleaseList{
		Source: core.DefaultReleaseSource, OS: "linux", Arch: "amd64", Err: errors.New("the release list is not available: timeout"),
		Releases: []core.AvailableRelease{{Release: core.Release{Version: "1.14.5", Tag: "v1.14.5", Asset: "a", SHA256: "ab"}, Newer: true}},
	}
	rec = hn.do("GET", apiPath+"/core/releases", "", withCookie(cookie))
	rel := decodeBody[releasesResponse](t, rec)
	if rec.Code != 200 || rel.Repo != "SagerNet/sing-box" || rel.Error == "" || len(rel.Releases) != 1 || !rel.Releases[0].HasDigest || !rel.Releases[0].Newer {
		t.Fatalf("GET /core/releases = %d %+v", rec.Code, rel)
	}
	if strings.Contains(rec.Body.String(), "sha256") {
		t.Errorf("the digest itself is not part of the response: %s", rec.Body)
	}
}
