package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/selfupdate"
)

// fakePanelUpdate 记下更新请求。
type fakePanelUpdate struct {
	view      selfupdate.View
	updateErr error // service 里不运行程序的检查失败
	updated   []string
	repo      string
}

func (f *fakePanelUpdate) Status(context.Context) (selfupdate.View, error) { return f.view, nil }

func (f *fakePanelUpdate) SetRepo(_ context.Context, repo string) (string, error) {
	if !strings.Contains(repo, "/") {
		return "", &selfupdate.InputError{Msg: "repository must look like owner/repo"}
	}
	f.repo = repo
	return repo, nil
}

func (f *fakePanelUpdate) Update(_ context.Context, version string) error {
	if f.updateErr != nil {
		return f.updateErr
	}
	f.updated = append(f.updated, version)
	return nil
}

func TestPanelVersionRoutes(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	_, token := hn.createToken(t, cookie, "monitor")

	for _, ep := range []struct{ method, path string }{{"GET", "/panel/version"}, {"POST", "/panel/update"}, {"PUT", "/panel/release-source"}} {
		if rec := hn.do(ep.method, apiPath+ep.path, "{}"); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without credentials = %d, want 401", ep.method, ep.path, rec.Code)
		}
	}

	// 令牌可以读；Docker 部署时带上更新命令。
	hn.pupd.view = selfupdate.View{Version: "0.6.0", Deploy: selfupdate.DeployDocker, Repo: "o/r", Reason: selfupdate.ReasonDocker,
		Latest: &selfupdate.Release{Version: "0.7.0", Tag: "v0.7.0", Asset: "cantabox-linux-amd64.tar.gz", SHA256: "ab"}, Newer: true}
	rec := hn.do("GET", apiPath+"/panel/version", "", withBearer(token))
	var got panelVersionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != 200 {
		t.Fatalf("get = %d %s (%v)", rec.Code, rec.Body, err)
	}
	if got.Version != "0.6.0" || got.Deploy != "docker" || !got.Newer || got.CanUpdate || got.Reason != "docker" ||
		got.DockerCommand != selfupdate.DockerCommand || got.Latest == nil || !got.Latest.HasDigest || got.Op != nil || got.Last != nil {
		t.Errorf("get = %+v", got)
	}
	hn.pupd.view.Deploy = selfupdate.DeploySystemd
	if rec := hn.do("GET", apiPath+"/panel/version", "", withBearer(token)); strings.Contains(rec.Body.String(), "docker_command") {
		t.Errorf("systemd deployment got a docker command: %s", rec.Body)
	}

	// 更新与改仓库只认会话。
	for _, ep := range []struct{ method, path, body string }{
		{"POST", "/panel/update", `{"version":"0.7.0"}`},
		{"PUT", "/panel/release-source", `{"repo":"me/fork"}`},
	} {
		if rec := hn.do(ep.method, apiPath+ep.path, ep.body, withBearer(token)); rec.Code != 403 || errorCode(t, rec) != "session_required" {
			t.Errorf("%s %s with a token = %d %s, want 403 session_required", ep.method, ep.path, rec.Code, rec.Body)
		}
	}

	// 成功 202。
	if rec := hn.do("POST", apiPath+"/panel/update", `{"version":"0.7.0"}`, withCookie(cookie)); rec.Code != 202 || len(hn.pupd.updated) != 1 || hn.pupd.updated[0] != "0.7.0" {
		t.Errorf("update = %d %s (calls %v)", rec.Code, rec.Body, hn.pupd.updated)
	}

	// service 的拒绝按类型映射。
	for _, tt := range []struct {
		err    error
		status int
		code   string
	}{
		{&selfupdate.UnsupportedError{Reason: selfupdate.ReasonDocker}, 409, "panel_update_unsupported"},
		{&selfupdate.InputError{Msg: "the panel is already at 0.7.0"}, 400, "invalid_input"},
		{selfupdate.ErrBusy, 409, "conflict"},
		{selfupdate.ErrBackupPending, 409, "conflict"},
		{selfupdate.ErrReleasesUnavailable, 502, "releases_unavailable"},
	} {
		hn.pupd.updateErr = tt.err
		rec := hn.do("POST", apiPath+"/panel/update", `{"version":"0.7.0"}`, withCookie(cookie))
		if rec.Code != tt.status || errorCode(t, rec) != tt.code {
			t.Errorf("update with %v = %d %s, want %d %s", tt.err, rec.Code, rec.Body, tt.status, tt.code)
		}
	}

	if rec := hn.do("PUT", apiPath+"/panel/release-source", `{"repo":"me/fork"}`, withCookie(cookie)); rec.Code != 200 || hn.pupd.repo != "me/fork" {
		t.Errorf("set repo = %d %s", rec.Code, rec.Body)
	}
	if rec := hn.do("PUT", apiPath+"/panel/release-source", `{"repo":"nope"}`, withCookie(cookie)); rec.Code != 400 || errorCode(t, rec) != "invalid_input" {
		t.Errorf("set a bad repo = %d %s", rec.Code, rec.Body)
	}
}
