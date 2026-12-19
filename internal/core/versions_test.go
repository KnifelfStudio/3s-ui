package core

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/store"
)

func TestNormalizeVersion(t *testing.T) {
	for in, want := range map[string]string{
		"1.14.4": "1.14.4", "v1.14.4": "1.14.4", " v1.15.0-beta.3 ": "1.15.0-beta.3", "1.15.0-rc-1": "1.15.0-rc-1",
		"": "", "unknown": "", "1.14": "", "1.14.4.1": "", "v": "", "1.14.4-": "", "1.14.4+abc": "", "1.14.4-a/b": "", "../1.0.0": "",
	} {
		got, err := NormalizeVersion(in)
		if (err != nil) != (want == "") || got != want {
			t.Errorf("NormalizeVersion(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestValidVersionID(t *testing.T) {
	for id, want := range map[string]bool{
		"1.14.4+0123abcd": true, "1.15.0-beta.3+0123abcd": true,
		"1.14.4": false, "1.14.4+0123ABCD": false, "1.14.4+0123abc": false, "1.14.4+0123abcde": false,
		"..": false, ".": false, "../1.14.4+0123abcd": false, "1.14.4+0123abcd/..": false, "1.14.4-../x+0123abcd": false,
		".staging-1": false, "": false,
	} {
		if got := validVersionID(id); got != want {
			t.Errorf("validVersionID(%q) = %v, want %v", id, got, want)
		}
	}
}

func TestCompareVersions(t *testing.T) {
	tests := []struct {
		a, b string
		want int // 只看符号
	}{
		{"1.14.4", "1.14.4", 0},
		{"1.14.5", "1.14.4", 1},
		{"1.14.10", "1.14.9", 1},
		{"2.0.0", "1.99.99", 1},
		{"1.15.0", "1.15.0-rc.1", 1},
		{"1.15.0-beta.2", "1.15.0-beta.10", -1},
		{"1.15.0-alpha.1", "1.15.0-beta.1", -1},
		{"1.15.0-beta", "1.15.0-beta.1", -1},
		{"1.15.0-1", "1.15.0-beta", -1},
		{"1.15.0-rc.1", "1.14.9", 1},
	}
	sign := func(n int) int { return min(max(n, -1), 1) }
	for _, tt := range tests {
		if got := sign(CompareVersions(tt.a, tt.b)); got != tt.want {
			t.Errorf("CompareVersions(%q, %q) = %d, want %d", tt.a, tt.b, got, tt.want)
		}
		if got := sign(CompareVersions(tt.b, tt.a)); got != -tt.want {
			t.Errorf("CompareVersions(%q, %q) = %d, want %d", tt.b, tt.a, got, -tt.want)
		}
	}
}

func TestPruneVersions(t *testing.T) {
	at := func(day int) time.Time { return time.Date(2026, 1, day, 0, 0, 0, 0, time.UTC) }
	all := []InstalledVersion{
		{ID: "a", InstalledAt: at(1)}, {ID: "b", InstalledAt: at(2)}, {ID: "c", InstalledAt: at(3)},
		{ID: "d", InstalledAt: at(4)}, {ID: "e", InstalledAt: at(5)},
	}
	tests := []struct {
		name              string
		current, previous string
		keep              int
		want              string
	}{
		{"newest two plus current", "e", "d", 3, "b,a"},
		{"old current and previous are never dropped", "a", "b", 3, "d,c"},
		{"keep smaller than the protected ones", "a", "c", 1, "e,d,b"},
		{"nothing to drop", "e", "d", 5, ""},
		{"no current yet", "", "", 2, "c,b,a"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := strings.Join(pruneVersions(all, tt.current, tt.previous, tt.keep), ",")
			if got != tt.want {
				t.Errorf("drop = %q, want %q", got, tt.want)
			}
		})
	}
}

type tarEntry struct {
	name string
	body string
	typ  byte
}

func makeTarGz(t *testing.T, entries ...tarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for _, e := range entries {
		hdr := &tar.Header{Name: e.name, Mode: 0o755, Size: int64(len(e.body)), Typeflag: e.typ}
		if e.typ == 0 {
			hdr.Typeflag = tar.TypeReg
		}
		if hdr.Typeflag == tar.TypeSymlink || hdr.Typeflag == tar.TypeLink {
			hdr.Linkname, hdr.Size = e.body, 0
		}
		if hdr.Typeflag == tar.TypeDir {
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if hdr.Size > 0 {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestReadPackage(t *testing.T) {
	const elf = "\x7fELF-binary"
	official := makeTarGz(t,
		tarEntry{name: "sing-box-1.14.4-linux-amd64/", typ: tar.TypeDir},
		tarEntry{name: "sing-box-1.14.4-linux-amd64/LICENSE", body: "GPL"},
		tarEntry{name: "sing-box-1.14.4-linux-amd64/sing-box", body: elf})
	many := []tarEntry{}
	for i := 0; i <= maxTarEntries; i++ {
		many = append(many, tarEntry{name: fmt.Sprintf("f%d", i), body: "x"})
	}
	tests := []struct {
		name    string
		pkg     []byte
		limit   int64
		want    string // 解出的内容；空表示应当失败
		wantErr string
	}{
		{"official layout", official, 1 << 20, elf, ""},
		{"binary at the root", makeTarGz(t, tarEntry{name: "./sing-box", body: elf}), 1 << 20, elf, ""},
		{"raw ELF", []byte(elf), 1 << 20, elf, ""},
		{"raw script", []byte("#!/bin/sh\necho hi\n"), 1 << 20, "#!/bin/sh\necho hi\n", ""},
		{"raw text", []byte("hello world"), 1 << 20, "", "not a sing-box binary"},
		{"zip", []byte("PK\x03\x04..."), 1 << 20, "", "not a sing-box binary"},
		{"raw too large", []byte(elf), 4, "", "larger than"},
		{"entry too large", official, 4, "", "larger than"},
		{"no sing-box", makeTarGz(t, tarEntry{name: "dir/other", body: elf}), 1 << 20, "", "no sing-box"},
		{"two sing-box", makeTarGz(t, tarEntry{name: "a/sing-box", body: elf}, tarEntry{name: "b/sing-box", body: elf}), 1 << 20, "", "more than one"},
		{"symlink", makeTarGz(t, tarEntry{name: "sing-box", body: "/bin/sh", typ: tar.TypeSymlink}), 1 << 20, "", "not a regular file"},
		{"hard link", makeTarGz(t, tarEntry{name: "x", body: elf}, tarEntry{name: "sing-box", body: "x", typ: tar.TypeLink}), 1 << 20, "", "not a regular file"},
		{"traversal", makeTarGz(t, tarEntry{name: "../sing-box", body: elf}), 1 << 20, "", "suspicious path"},
		{"absolute", makeTarGz(t, tarEntry{name: "/usr/bin/sing-box", body: elf}), 1 << 20, "", "suspicious path"},
		{"too deep", makeTarGz(t, tarEntry{name: "a/b/sing-box", body: elf}), 1 << 20, "", "suspicious path"},
		{"not executable", makeTarGz(t, tarEntry{name: "sing-box", body: "plain text"}), 1 << 20, "", "not an executable"},
		{"too many entries", makeTarGz(t, many...), 1 << 20, "", "more than"},
		{"truncated", official[:len(official)/2], 1 << 20, "", "damaged"},
		{"not gzip after all", []byte{0x1f, 0x8b, 0, 0, 1, 2, 3}, 1 << 20, "", "not a valid .tar.gz"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			err := readPackage(bytes.NewReader(tt.pkg), &out, tt.limit)
			if tt.wantErr == "" {
				if err != nil || out.String() != tt.want {
					t.Fatalf("readPackage = %q, %v; want %q", out.String(), err, tt.want)
				}
				return
			}
			var ie *InputError
			if !errors.As(err, &ie) || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("readPackage = %v, want an InputError containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestReleaseSourceNormalize(t *testing.T) {
	tests := []struct {
		in      ReleaseSourceConfig
		wantErr bool
	}{
		{DefaultReleaseSource, false},
		{ReleaseSourceConfig{Repo: " me/sing-box-stats ", Asset: "sing-box-{version}-{os}-{arch}.tar.gz"}, false},
		{ReleaseSourceConfig{Repo: "me/core", Asset: "sing-box-v{version}"}, false},
		{ReleaseSourceConfig{Repo: "me", Asset: "a-{version}"}, true},
		{ReleaseSourceConfig{Repo: "me/..", Asset: "a-{version}"}, true},
		{ReleaseSourceConfig{Repo: "me/a/b", Asset: "a-{version}"}, true},
		{ReleaseSourceConfig{Repo: "-me/a", Asset: "a-{version}"}, true},
		{ReleaseSourceConfig{Repo: "me/a?x=1", Asset: "a-{version}"}, true},
		{ReleaseSourceConfig{Repo: "me/a", Asset: "a.tar.gz"}, true},
		{ReleaseSourceConfig{Repo: "me/a", Asset: "a-{version}-{tag}"}, true},
		{ReleaseSourceConfig{Repo: "me/a", Asset: "../{version}"}, true},
	}
	for _, tt := range tests {
		got, err := tt.in.Normalize()
		if (err != nil) != tt.wantErr {
			t.Errorf("Normalize(%+v) = %+v, %v; wantErr %v", tt.in, got, err, tt.wantErr)
		}
	}
}

func TestParseReleases(t *testing.T) {
	digest := strings.Repeat("ab", 32)
	raw := []githubRelease{
		{TagName: "v1.15.0-beta.1", Prerelease: true, Assets: []githubAsset{{Name: "sing-box-1.15.0-beta.1-linux-amd64.tar.gz", URL: "https://x/b", Size: 10, Digest: "sha256:" + digest}}},
		{TagName: "v1.14.5", Assets: []githubAsset{
			{Name: "sing-box-1.14.5-linux-amd64-glibc.tar.gz", URL: "https://x/glibc"},
			{Name: "sing-box-1.14.5-linux-amd64.tar.gz", URL: "https://x/a", Size: 20, Digest: "sha256:" + strings.ToUpper(digest)},
			{Name: "sing-box-1.14.5-linux-arm64.tar.gz", URL: "https://x/arm"},
		}},
		{TagName: "v1.14.4", Assets: []githubAsset{{Name: "sing-box-1.14.4-linux-amd64.tar.gz", URL: "https://x/old"}}}, // 没有摘要
		{TagName: "v1.14.3", Assets: []githubAsset{{Name: "other.zip"}}},
		{TagName: "v1.16.0", Draft: true},
		{TagName: "nightly"},
	}
	got := parseReleases(raw, DefaultReleaseSource, "linux", "amd64")
	want := []Release{
		{Version: "1.15.0-beta.1", Tag: "v1.15.0-beta.1", Prerelease: true, Asset: "sing-box-1.15.0-beta.1-linux-amd64.tar.gz", URL: "https://x/b", Size: 10, SHA256: digest},
		{Version: "1.14.5", Tag: "v1.14.5", Asset: "sing-box-1.14.5-linux-amd64.tar.gz", URL: "https://x/a", Size: 20, SHA256: digest},
		{Version: "1.14.4", Tag: "v1.14.4", Asset: "sing-box-1.14.4-linux-amd64.tar.gz", URL: "https://x/old"},
		{Version: "1.14.3", Tag: "v1.14.3"},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("parseReleases =\n%+v\nwant\n%+v", got, want)
	}
}

func TestGitHubSource(t *testing.T) {
	var gotUA, gotAuth, gotPath string
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/SagerNet/sing-box/releases", func(w http.ResponseWriter, r *http.Request) {
		gotUA, gotAuth, gotPath = r.Header.Get("User-Agent"), r.Header.Get("Authorization"), r.URL.RequestURI()
		fmt.Fprint(w, `[{"tag_name":"v1.14.5","assets":[{"name":"sing-box-1.14.5-linux-amd64.tar.gz","size":3,"browser_download_url":"x","digest":"sha256:`+strings.Repeat("0", 64)+`"}]}]`)
	})
	mux.HandleFunc("/repos/me/limited/releases", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "rate limited", http.StatusForbidden) })
	mux.HandleFunc("/file", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "package") })
	mux.HandleFunc("/to-http", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://example.com/file", http.StatusFound)
	})
	mux.HandleFunc("/to-https", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/file", http.StatusFound) })
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	client := srv.Client()
	client.CheckRedirect = httpsOnlyRedirect
	g := &GitHub{API: srv.URL, Client: client}
	ctx := context.Background()

	rels, err := g.Releases(ctx, DefaultReleaseSource, "linux", "amd64")
	if err != nil || len(rels) != 1 || rels[0].Version != "1.14.5" || rels[0].SHA256 != strings.Repeat("0", 64) {
		t.Fatalf("Releases = %+v, %v", rels, err)
	}
	if gotUA != userAgent || gotAuth != "" || gotPath != "/repos/SagerNet/sing-box/releases?per_page=30" {
		t.Errorf("request UA %q auth %q path %q", gotUA, gotAuth, gotPath)
	}
	if _, err := g.Releases(ctx, ReleaseSourceConfig{Repo: "me/limited", Asset: "{version}"}, "linux", "amd64"); err == nil || !strings.Contains(err.Error(), "403") {
		t.Errorf("Releases on 403 = %v, want the status in the error", err)
	}

	var buf bytes.Buffer
	if err := g.Download(ctx, srv.URL+"/to-https", &buf, 100); err != nil || buf.String() != "package" {
		t.Errorf("Download via an https redirect = %q, %v", buf.String(), err)
	}
	for name, tt := range map[string]struct {
		url   string
		limit int64
		want  string
	}{
		"http url":         {"http://example.com/file", 100, "only https"},
		"redirect to http": {srv.URL + "/to-http", 100, "non-https"},
		"too large":        {srv.URL + "/file", 3, "larger than"},
		"not found":        {srv.URL + "/nope", 100, "404"},
	} {
		if err := g.Download(ctx, tt.url, io.Discard, tt.limit); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: Download = %v, want %q", name, err, tt.want)
		}
	}
}

// fakeSource 是假的发行版来源：版本列表与各 URL 的内容由测试指定。
type fakeSource struct {
	mu       sync.Mutex
	releases []Release
	err      error
	files    map[string][]byte
	lists    atomic.Int32
}

func (s *fakeSource) Releases(context.Context, ReleaseSourceConfig, string, string) ([]Release, error) {
	s.lists.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.releases, s.err
}

func (s *fakeSource) Download(_ context.Context, url string, w io.Writer, _ int64) error {
	s.mu.Lock()
	b, ok := s.files[url]
	s.mu.Unlock()
	if !ok {
		return errors.New("unexpected status 404 Not Found")
	}
	_, err := w.Write(b)
	return err
}

// versionsFixture 是没有自定义核心路径的 Manager（数据目录里放着 1.0.0 的假核心，带统计）加上 Versions 与它的 Run 协程。
type versionsFixture struct {
	*fixture
	v        *Versions
	src      *fakeSource
	features chan Features // 每次生成配置时核心的能力
}

func newVersionsFixture(t *testing.T) *versionsFixture {
	t.Helper()
	f := newFixture(t, testHealth, nil)
	ctx := context.Background()
	if _, err := f.db.ExecContext(ctx, "DELETE FROM settings WHERE key = ?", SettingBinaryPath); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(f.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	fakeVersionBinary(t, f.dir, "1.0.0", "with_v2ray_api")
	vf := &versionsFixture{fixture: f, src: &fakeSource{files: map[string][]byte{}}, features: make(chan Features, 64)}
	f.mgr.opts.Builder = builderFunc(func(ctx context.Context, q store.Querier, ft Features) ([]byte, error) {
		select {
		case vf.features <- ft:
		default:
		}
		return f.build(ctx, q, ft)
	})
	clock := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	v, err := NewVersions(VersionsConfig{Manager: f.mgr, Source: vf.src, Now: func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		clock = clock.Add(time.Minute) // 每次安装的时间都不同，保留策略才有先后
		return clock
	}})
	if err != nil {
		t.Fatal(err)
	}
	vf.v = v
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); v.Run(runCtx) }()
	t.Cleanup(func() { cancel(); <-done })
	return vf
}

// fakePackage 返回一个假核心脚本的内容（上传用）。
func fakePackage(t *testing.T, ver, tags string, env ...string) []byte {
	t.Helper()
	b, err := os.ReadFile(fakeVersionBinary(t, t.TempDir(), ver, tags, env...))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// wait 等到进行中的操作结束，返回它的结果。
func (vf *versionsFixture) wait() *OpResult {
	vf.t.Helper()
	var last *OpResult
	waitFor(vf.t, "the core version operation to finish", func() bool {
		view, err := vf.v.List(context.Background())
		if err != nil {
			vf.t.Fatal(err)
		}
		last = view.Last
		return view.Op == nil && !vf.v.busy.Load()
	})
	return last
}

func (vf *versionsFixture) upload(pkg []byte, accept bool) *OpResult {
	vf.t.Helper()
	if err := vf.v.Upload(context.Background(), bytes.NewReader(pkg), accept); err != nil {
		vf.t.Fatalf("Upload: %v", err)
	}
	return vf.wait()
}

func (vf *versionsFixture) view() VersionsView {
	vf.t.Helper()
	view, err := vf.v.List(context.Background())
	if err != nil {
		vf.t.Fatal(err)
	}
	return view
}

// prepared 纳管数据目录里的 1.0.0 并启动核心。
func (vf *versionsFixture) prepared() string {
	vf.t.Helper()
	ctx := context.Background()
	if err := vf.v.Prepare(ctx); err != nil {
		vf.t.Fatalf("Prepare: %v", err)
	}
	vf.startWith(fakeOpts{Marker: "cfg"})
	view := vf.view()
	if view.Current == "" || versionOfID(view.Current) != "1.0.0" || view.Previous != "" || len(view.Installed) != 1 || view.Installed[0].Source != "adopted" {
		vf.t.Fatalf("after Prepare view = %+v, want 1.0.0 adopted as the current version", view)
	}
	if st := vf.mgr.Status(ctx); st.Version != "1.0.0" || !st.Features.V2RayAPI {
		vf.t.Fatalf("status = %+v, want the adopted 1.0.0 running", st)
	}
	return view.Current
}

func TestVersionsAdoptUploadSwitchRollback(t *testing.T) {
	vf := newVersionsFixture(t)
	ctx := context.Background()
	adopted := vf.prepared()
	// 原文件留在原处：Docker 入口脚本只在它不存在时才复制内置核心。
	if _, err := os.Stat(filepath.Join(vf.dir, defaultBinaryName)); err != nil {
		t.Errorf("the adopted binary was moved away: %v", err)
	}
	if err := vf.v.Prepare(ctx); err != nil || len(vf.view().Installed) != 1 {
		t.Fatalf("a second Prepare = %v, installed %d; want a no-op", err, len(vf.view().Installed))
	}

	drain(vf.features)
	res := vf.upload(fakePackage(t, "1.1.0", "with_quic,with_v2ray_api"), false)
	if res == nil || res.Err != nil || versionOfID(res.ID) != "1.1.0" || res.Kind != OpUpload {
		t.Fatalf("upload result = %+v", res)
	}
	view := vf.view()
	if view.Current != res.ID || view.Previous != adopted {
		t.Fatalf("view = %+v, want 1.1.0 current and the adopted one previous", view)
	}
	if st := vf.mgr.Status(ctx); st.State != StateRunning || st.Version != "1.1.0" {
		t.Fatalf("status = %+v, want 1.1.0 running", st)
	}
	if ft := <-vf.features; !ft.V2RayAPI {
		t.Errorf("config was built with %+v, want the new core's features", ft)
	}
	if info, err := os.Stat(filepath.Join(vf.dir, versionsDirName, res.ID, defaultBinaryName)); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("installed binary = %v, %v; want mode 0700", info, err)
	}

	// 同一个二进制再传一次：落到同一个目录，什么也不换。
	pid := vf.mgr.Status(ctx).PID
	if again := vf.upload(fakePackage(t, "1.1.0", "with_quic,with_v2ray_api"), false); again.Err != nil || again.ID != res.ID {
		t.Fatalf("re-upload = %+v, want the same version", again)
	}
	if got := vf.mgr.Status(ctx).PID; got != pid || len(vf.view().Installed) != 2 {
		t.Errorf("re-upload restarted the core (pid %d → %d) or added a version (%d)", pid, got, len(vf.view().Installed))
	}

	// 回滚两次：回到 1.0.0，再回到 1.1.0。
	if err := vf.v.Rollback(ctx, false); err != nil {
		t.Fatal(err)
	}
	if r := vf.wait(); r.Err != nil || r.ID != adopted || r.Kind != OpRollback {
		t.Fatalf("rollback = %+v", r)
	}
	if st := vf.mgr.Status(ctx); st.Version != "1.0.0" || vf.view().Previous != res.ID {
		t.Fatalf("after rollback status %+v view %+v", st, vf.view())
	}
	if err := vf.v.Rollback(ctx, false); err != nil {
		t.Fatal(err)
	}
	if r := vf.wait(); r.Err != nil || vf.mgr.Status(ctx).Version != "1.1.0" {
		t.Fatalf("second rollback = %+v, status %+v", r, vf.mgr.Status(ctx))
	}
}

func TestVersionsCheckFailureDoesNotSwitch(t *testing.T) {
	vf := newVersionsFixture(t)
	ctx := context.Background()
	adopted := vf.prepared()
	pid := vf.mgr.Status(ctx).PID

	res := vf.upload(fakePackage(t, "1.2.0", "with_v2ray_api", "CORE_FAKE_CHECK_FAIL"), false)
	var ce *CheckError
	if !errors.As(res.Err, &ce) || !strings.Contains(ce.Output, "rejects every config") {
		t.Fatalf("result = %+v, want *CheckError", res)
	}
	if view := vf.view(); view.Current != adopted || view.Previous != "" {
		t.Errorf("view = %+v, want nothing switched", view)
	}
	if st := vf.mgr.Status(ctx); st.PID != pid || st.Version != "1.0.0" {
		t.Errorf("status = %+v, want the old core untouched (pid %d)", st, pid)
	}
}

// 验收：新核心通过了 check 却起不来（"损坏的包"装上之后的情形），自动回到旧版本，旧核心照常运行。
func TestVersionsHealthFailureRollsBack(t *testing.T) {
	vf := newVersionsFixture(t)
	ctx := context.Background()
	adopted := vf.prepared()

	res := vf.upload(fakePackage(t, "1.2.0", "with_v2ray_api", "CORE_FAKE_RUN_FAIL"), false)
	var ae *ActivationError
	if !errors.As(res.Err, &ae) || !ae.Restored || ae.RestoreErr != nil || !strings.Contains(res.Err.Error(), "cannot start") {
		t.Fatalf("result = %+v, want *ActivationError restored cleanly", res)
	}
	if view := vf.view(); view.Current != adopted || view.Previous != "" {
		t.Errorf("view = %+v, want the switch rolled back", view)
	}
	if st := vf.mgr.Status(ctx); st.State != StateRunning || st.Version != "1.0.0" || vf.lastMarker() != "cfg" {
		t.Errorf("status = %+v marker %q, want 1.0.0 running again", st, vf.lastMarker())
	}
	// 装上的版本留着（可以删），之后照样能换到好的版本。
	if len(vf.view().Installed) != 2 {
		t.Errorf("installed = %+v", vf.view().Installed)
	}
	if r := vf.upload(fakePackage(t, "1.3.0", "with_v2ray_api"), false); r.Err != nil || vf.mgr.Status(ctx).Version != "1.3.0" {
		t.Fatalf("a good upload after the failure = %+v", r)
	}
}

func TestVersionsCorruptPackageIsRejected(t *testing.T) {
	vf := newVersionsFixture(t)
	ctx := context.Background()
	adopted := vf.prepared()
	pkg := makeTarGz(t, tarEntry{name: "sing-box", body: "#!/bin/sh\n"})
	err := vf.v.Upload(ctx, bytes.NewReader(pkg[:len(pkg)-10]), false)
	var ie *InputError
	if !errors.As(err, &ie) {
		t.Fatalf("Upload of a truncated package = %v, want an InputError", err)
	}
	if view := vf.view(); view.Current != adopted || len(view.Installed) != 1 || view.Op != nil || vf.v.busy.Load() {
		t.Errorf("view = %+v, want nothing changed and the slot released", view)
	}
	entries, _ := os.ReadDir(filepath.Join(vf.dir, versionsDirName))
	if len(entries) != 1 {
		t.Errorf("versions dir = %v, want the staging dir cleaned up", entries)
	}
}

func TestVersionsWithoutStatsNeedAcceptance(t *testing.T) {
	vf := newVersionsFixture(t)
	ctx := context.Background()
	adopted := vf.prepared()

	res := vf.upload(fakePackage(t, "1.4.0", ""), false)
	if !errors.Is(res.Err, ErrNoStats) || res.ID == "" {
		t.Fatalf("result = %+v, want ErrNoStats with the version installed", res)
	}
	if view := vf.view(); view.Current != adopted || len(view.Installed) != 2 {
		t.Fatalf("view = %+v, want installed but not switched", view)
	}
	if err := vf.v.Switch(ctx, res.ID, false); !errors.Is(err, ErrNoStats) {
		t.Fatalf("Switch without accepting = %v, want ErrNoStats", err)
	}
	if err := vf.v.Switch(ctx, res.ID, true); err != nil {
		t.Fatal(err)
	}
	if r := vf.wait(); r.Err != nil {
		t.Fatalf("Switch accepting = %+v", r)
	}
	if st := vf.mgr.Status(ctx); st.Version != "1.4.0" || st.Features.V2RayAPI {
		t.Errorf("status = %+v, want 1.4.0 without stats", st)
	}
}

func TestVersionsPruneAndDelete(t *testing.T) {
	vf := newVersionsFixture(t)
	ctx := context.Background()
	adopted := vf.prepared()
	var ids []string
	for _, ver := range []string{"1.1.0", "1.2.0", "1.3.0"} {
		r := vf.upload(fakePackage(t, ver, "with_v2ray_api"), false)
		if r.Err != nil {
			t.Fatal(r.Err)
		}
		ids = append(ids, r.ID)
	}
	view := vf.view()
	var got []string
	for _, iv := range view.Installed {
		got = append(got, iv.Version)
	}
	if strings.Join(got, ",") != "1.3.0,1.2.0,1.1.0" || view.Current != ids[2] || view.Previous != ids[1] {
		t.Fatalf("installed %v view %+v, want the newest three kept, newest first", got, view)
	}
	if _, err := os.Stat(filepath.Join(vf.dir, versionsDirName, adopted)); !os.IsNotExist(err) {
		t.Errorf("the pruned version is still there: %v", err)
	}

	for _, id := range []string{ids[2], ids[1]} {
		if err := vf.v.Delete(ctx, id); !errors.Is(err, ErrVersionInUse) {
			t.Errorf("Delete(%s) = %v, want ErrVersionInUse", id, err)
		}
	}
	for _, id := range []string{"../../core", "1.0.0", adopted} {
		if err := vf.v.Delete(ctx, id); !errors.Is(err, ErrVersionNotFound) {
			t.Errorf("Delete(%q) = %v, want ErrVersionNotFound", id, err)
		}
	}
	if err := vf.v.Delete(ctx, ids[0]); err != nil {
		t.Fatal(err)
	}
	if n := len(vf.view().Installed); n != 2 {
		t.Errorf("after Delete %d versions installed, want 2", n)
	}

	// 装上却没切换的版本（这里是缺统计）同样计入份数，不会越积越多。
	for _, ver := range []string{"1.4.0", "1.5.0"} {
		if r := vf.upload(fakePackage(t, ver, ""), false); !errors.Is(r.Err, ErrNoStats) {
			t.Fatalf("upload %s = %+v, want ErrNoStats", ver, r)
		}
	}
	got = got[:0]
	for _, iv := range vf.view().Installed {
		got = append(got, iv.Version)
	}
	if strings.Join(got, ",") != "1.5.0,1.3.0,1.2.0" {
		t.Errorf("installed %v, want the unswitched uploads pruned too", got)
	}
}

// gateReader 在第一次被读取时停住，直到 release 关闭：让上传占着操作位，测试别的操作被拒绝。
type gateReader struct {
	r       io.Reader
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (g *gateReader) Read(p []byte) (int, error) {
	g.once.Do(func() { close(g.entered); <-g.release })
	return g.r.Read(p)
}

func TestVersionsOperationsAreExclusive(t *testing.T) {
	vf := newVersionsFixture(t)
	ctx := context.Background()
	adopted := vf.prepared()
	pkg := fakePackage(t, "1.1.0", "with_v2ray_api")

	entered, release := make(chan struct{}), make(chan struct{})
	errc := make(chan error, 1)
	go func() {
		errc <- vf.v.Upload(ctx, &gateReader{r: bytes.NewReader(pkg), entered: entered, release: release}, false)
	}()
	<-entered
	// 前一个还在读取上传的文件（占着操作位）：别的操作都是 409。
	for name, err := range map[string]error{
		"upload":   vf.v.Upload(ctx, bytes.NewReader(pkg), false),
		"switch":   vf.v.Switch(ctx, adopted, false),
		"rollback": vf.v.Rollback(ctx, false),
		"delete":   vf.v.Delete(ctx, adopted),
	} {
		if name == "rollback" {
			// 还没有上一个版本，先报这个。
			if !errors.Is(err, ErrVersionNotFound) {
				t.Errorf("%s = %v, want ErrVersionNotFound", name, err)
			}
			continue
		}
		if !errors.Is(err, ErrUpgradeBusy) {
			t.Errorf("%s = %v, want ErrUpgradeBusy", name, err)
		}
	}
	close(release)
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	if r := vf.wait(); r.Err != nil {
		t.Fatalf("the first upload = %+v", r)
	}
}

func TestVersionsCustomBinaryPathIsNotManaged(t *testing.T) {
	vf := newVersionsFixture(t)
	ctx := context.Background()
	if err := store.NewSettings(vf.db).Set(ctx, SettingBinaryPath, vf.bin); err != nil {
		t.Fatal(err)
	}
	if err := vf.v.Prepare(ctx); err != nil {
		t.Fatal(err)
	}
	if view := vf.view(); view.CustomPath != vf.bin || view.Current != "" || len(view.Installed) != 0 {
		t.Fatalf("view = %+v, want nothing adopted under a custom path", view)
	}
	if err := vf.v.Upload(ctx, bytes.NewReader(fakePackage(t, "1.1.0", "")), true); !errors.Is(err, ErrCustomBinary) {
		t.Errorf("Upload = %v, want ErrCustomBinary", err)
	}
	if err := vf.v.Install(ctx, "1.1.0", true); !errors.Is(err, ErrCustomBinary) {
		t.Errorf("Install = %v, want ErrCustomBinary", err)
	}
}

func TestVersionsInstallFromSource(t *testing.T) {
	vf := newVersionsFixture(t)
	ctx := context.Background()
	adopted := vf.prepared()
	pkg := makeTarGz(t, tarEntry{name: "sing-box-1.5.0-x/sing-box", body: string(fakePackage(t, "1.5.0", "with_v2ray_api"))})
	sum := sha256.Sum256(pkg)
	good := hex.EncodeToString(sum[:])
	vf.src.releases = []Release{
		{Version: "1.4.0", Tag: "v1.4.0", Asset: "a", URL: "https://x/1.4.0", SHA256: good},
		{Version: "1.5.0", Tag: "v1.5.0", Asset: "a", URL: "https://x/1.5.0", SHA256: good},
		{Version: "1.6.0", Tag: "v1.6.0", Asset: "a", URL: "https://x/1.6.0"},
		{Version: "1.7.0", Tag: "v1.7.0"},
		{Version: "1.8.0", Tag: "v1.8.0", Asset: "a", URL: "https://x/1.8.0", SHA256: strings.Repeat("0", 64)},
	}
	vf.src.files = map[string][]byte{"https://x/1.5.0": pkg, "https://x/1.8.0": pkg}

	list, err := vf.v.Releases(ctx)
	if err != nil || list.Err != nil || len(list.Releases) != 5 || list.Releases[0].Version != "1.8.0" || !list.Releases[0].Newer {
		t.Fatalf("Releases = %+v, %v; want newest first", list, err)
	}
	if _, _ = vf.v.Releases(ctx); vf.src.lists.Load() != 1 {
		t.Errorf("the release list was fetched %d times, want it cached", vf.src.lists.Load())
	}

	for ver, want := range map[string]string{"1.6.0": "no sha256 digest", "1.7.0": "no asset", "9.9.9": "not in the releases", "x": "not a version"} {
		if err := vf.v.Install(ctx, ver, false); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Install(%s) = %v, want %q", ver, err, want)
		}
	}

	// 摘要对不上：不安装。
	if err := vf.v.Install(ctx, "1.8.0", false); err != nil {
		t.Fatal(err)
	}
	var ie *InputError
	if r := vf.wait(); !errors.As(r.Err, &ie) || !strings.Contains(r.Err.Error(), "does not match") || len(vf.view().Installed) != 1 {
		t.Fatalf("install with a wrong digest = %+v", r)
	}

	if err := vf.v.Install(ctx, "v1.5.0", false); err != nil {
		t.Fatal(err)
	}
	r := vf.wait()
	if r.Err != nil || r.Kind != OpInstall || r.Target != "1.5.0" {
		t.Fatalf("install = %+v", r)
	}
	view := vf.view()
	if view.Current != r.ID || view.Previous != adopted || view.Installed[0].Source != "github:SagerNet/sing-box" {
		t.Errorf("view = %+v", view)
	}
	if st := vf.mgr.Status(ctx); st.Version != "1.5.0" {
		t.Errorf("status = %+v, want 1.5.0", st)
	}

	// 来源出错：列表照常返回，Err 里是原因；安装直接报这个错。
	vf.src.mu.Lock()
	vf.src.err = errors.New("dial tcp: i/o timeout")
	vf.src.mu.Unlock()
	if _, err := vf.v.SetSource(ctx, ReleaseSourceConfig{Repo: "me/core", Asset: "core-{version}"}); err != nil {
		t.Fatal(err)
	}
	list, err = vf.v.Releases(ctx)
	if err != nil || !errors.Is(list.Err, ErrReleasesUnavailable) || list.Source.Repo != "me/core" {
		t.Fatalf("Releases with a failing source = %+v, %v", list, err)
	}
	if err := vf.v.Install(ctx, "1.5.0", false); !errors.Is(err, ErrReleasesUnavailable) {
		t.Errorf("Install = %v, want ErrReleasesUnavailable", err)
	}
}

// 换核心的回滚要把旧二进制拉回来，哪怕配置字节没变（新旧核心能力相同）。
func TestSwitchBinaryRollbackRestartsTheOldBinary(t *testing.T) {
	vf := newVersionsFixture(t)
	ctx := context.Background()
	vf.prepared()
	before := vf.mgr.Status(ctx)
	res := vf.upload(fakePackage(t, "1.0.1", "with_v2ray_api", "CORE_FAKE_RUN_FAIL"), false)
	if res.Err == nil {
		t.Fatal("want the broken core to fail")
	}
	after := vf.mgr.Status(ctx)
	if after.State != StateRunning || after.Version != before.Version || after.PID == before.PID {
		t.Errorf("before %+v after %+v, want the old binary restarted", before, after)
	}
}

// 真实核心：纳管、上传同一个核心的一份包装（报告另一个版本号）、切换、回滚。没有 .tools/sing-box/sing-box 时跳过。
func TestVersionsWithRealSingBox(t *testing.T) {
	real := realSingBox(t)
	vf := newVersionsFixture(t)
	ctx := context.Background()
	vf.mgr.opts.Builder = Builder{}
	b, err := os.ReadFile(real)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vf.dir, defaultBinaryName), b, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := vf.v.Prepare(ctx); err != nil {
		t.Fatal(err)
	}
	if err := vf.mgr.Start(ctx); err != nil {
		t.Fatal(err)
	}
	adopted := vf.view().Current
	wrapper := fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = version ]; then %q version | sed 's/^sing-box version .*/sing-box version 99.0.0/'; exit; fi\nexec %q \"$@\"\n", real, real)
	if r := vf.upload([]byte(wrapper), false); r.Err != nil || vf.mgr.Status(ctx).Version != "99.0.0" {
		t.Fatalf("upload = %+v status %+v", r, vf.mgr.Status(ctx))
	}
	if err := vf.v.Rollback(ctx, false); err != nil {
		t.Fatal(err)
	}
	if r := vf.wait(); r.Err != nil || vf.view().Current != adopted || vf.mgr.Status(ctx).State != StateRunning {
		t.Fatalf("rollback = %+v view %+v", r, vf.view())
	}
}
