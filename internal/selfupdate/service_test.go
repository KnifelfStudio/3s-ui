package selfupdate

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/core"
)

// fakeSource 是不走网络的发行版来源，数调用次数（缓存）。
type fakeSource struct {
	list  []core.Release
	err   error
	calls int
}

func (f *fakeSource) Releases(context.Context, core.ReleaseSourceConfig, string, string) ([]core.Release, error) {
	f.calls++
	return f.list, f.err
}

func (f *fakeSource) Download(context.Context, string, io.Writer, int64) error {
	return errors.New("not used")
}

type testClock struct{ t time.Time }

func (c *testClock) now() time.Time { return c.t }

func newTestService(t *testing.T, cfg Config) *Service {
	t.Helper()
	if cfg.DataDir == "" {
		cfg.DataDir = t.TempDir()
	}
	if cfg.DB == nil {
		cfg.DB = fileSnapshotter{cfg.DataDir}
	}
	if cfg.Settings == nil {
		cfg.Settings = &memSettings{m: map[string]string{SettingRepo: "o/r"}}
	}
	if cfg.Restart == nil {
		cfg.Restart = func() {}
	}
	if cfg.BackupPending == nil {
		cfg.BackupPending = func() bool { return false }
	}
	cfg.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func rel(version string, pre bool) core.Release {
	return core.Release{Version: version, Tag: "v" + version, Prerelease: pre, Asset: "cantabox-linux-amd64.tar.gz", URL: "https://x/a", Size: 1 << 20, SHA256: strings.Repeat("a", 64)}
}

func TestStatus(t *testing.T) {
	noAsset, noDigest, huge := rel("0.7.0", false), rel("0.7.0", false), rel("0.7.0", false)
	noAsset.Asset = ""
	noDigest.SHA256 = ""
	huge.Size = maxPackageBytes + 1
	tests := []struct {
		name      string
		version   string
		deploy    Deploy
		list      []core.Release
		latest    string
		newer     bool
		canUpdate bool
		reason    string
	}{
		{"systemd, newer", "0.6.0", DeploySystemd, []core.Release{rel("0.6.0", false), rel("0.7.0", false)}, "0.7.0", true, true, ""},
		{"prereleases are not offered", "0.6.0", DeploySystemd, []core.Release{rel("0.8.0-rc.1", true), rel("0.6.0", false)}, "0.6.0", false, false, ""},
		{"up to date", "0.7.0", DeploySystemd, []core.Release{rel("0.7.0", false)}, "0.7.0", false, false, ""},
		{"a newer local build", "0.8.0", DeploySystemd, []core.Release{rel("0.7.0", false)}, "0.7.0", false, false, ""},
		{"prerelease build sees the release", "0.7.0-rc.2", DeploySystemd, []core.Release{rel("0.7.0", false)}, "0.7.0", true, true, ""},
		{"docker only gets the hint", "0.6.0", DeployDocker, []core.Release{rel("0.7.0", false)}, "0.7.0", true, false, ReasonDocker},
		{"other deployments", "0.6.0", DeployOther, []core.Release{rel("0.7.0", false)}, "0.7.0", true, false, ReasonNotSystemd},
		{"dev build cannot compare", "dev", DeploySystemd, []core.Release{rel("0.7.0", false)}, "0.7.0", false, false, ReasonDevBuild},
		{"no asset for this machine", "0.6.0", DeploySystemd, []core.Release{noAsset}, "0.7.0", true, false, ReasonNoAsset},
		{"no digest", "0.6.0", DeploySystemd, []core.Release{noDigest}, "0.7.0", true, false, ReasonNoDigest},
		{"too large", "0.6.0", DeploySystemd, []core.Release{huge}, "0.7.0", true, false, ReasonTooLarge},
		{"no releases yet", "0.6.0", DeploySystemd, nil, "", false, false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newTestService(t, Config{Version: tt.version, Deploy: tt.deploy, Source: &fakeSource{list: tt.list}})
			v, err := s.Status(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			latest := ""
			if v.Latest != nil {
				latest = v.Latest.Version
			}
			if latest != tt.latest || v.Newer != tt.newer || v.CanUpdate != tt.canUpdate || v.Reason != tt.reason || v.Repo != "o/r" {
				t.Errorf("status = latest %q newer %v can %v reason %q repo %q; want %q %v %v %q", latest, v.Newer, v.CanUpdate, v.Reason, v.Repo, tt.latest, tt.newer, tt.canUpdate, tt.reason)
			}
		})
	}
}

func TestStatusCachesReleases(t *testing.T) {
	src := &fakeSource{list: []core.Release{rel("0.7.0", false)}}
	clock := &testClock{t: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)}
	s := newTestService(t, Config{Version: "0.6.0", Deploy: DeploySystemd, Source: src, Now: clock.now})
	ctx := context.Background()
	status := func() View {
		v, err := s.Status(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	status()
	clock.t = clock.t.Add(9 * time.Minute)
	status()
	if src.calls != 1 {
		t.Fatalf("calls within 10 minutes = %d, want 1", src.calls)
	}
	clock.t = clock.t.Add(2 * time.Minute)
	src.err = errors.New("timeout")
	if v := status(); !errors.Is(v.CheckErr, ErrReleasesUnavailable) || src.calls != 2 {
		t.Fatalf("expired cache: err %v, calls %d", v.CheckErr, src.calls)
	}
	// 失败只缓存一分钟。
	src.err = nil
	clock.t = clock.t.Add(30 * time.Second)
	status()
	clock.t = clock.t.Add(31 * time.Second)
	if v := status(); v.CheckErr != nil || src.calls != 3 {
		t.Fatalf("after the error ttl: err %v, calls %d", v.CheckErr, src.calls)
	}
	// 换了仓库立即重取。
	if _, err := s.SetRepo(ctx, "me/fork"); err != nil {
		t.Fatal(err)
	}
	if v := status(); v.Repo != "me/fork" || src.calls != 4 {
		t.Fatalf("new repo: %q, calls %d", v.Repo, src.calls)
	}
	if _, err := s.SetRepo(ctx, "../x"); err == nil {
		t.Error("SetRepo accepted a bad repository name")
	}
}

// TestUpdateRefuses：不运行程序的检查不通过就拒绝，不排队、不占操作位。
func TestUpdateRefuses(t *testing.T) {
	noDigest := rel("0.7.0", false)
	noDigest.SHA256 = ""
	tests := []struct {
		name    string
		version string
		deploy  Deploy
		list    []core.Release
		srcErr  error
		backup  bool
		target  string
		check   func(error) bool
	}{
		{"docker", "0.6.0", DeployDocker, []core.Release{rel("0.7.0", false)}, nil, false, "0.7.0", isUnsupported(ReasonDocker)},
		{"other", "0.6.0", DeployOther, []core.Release{rel("0.7.0", false)}, nil, false, "0.7.0", isUnsupported(ReasonNotSystemd)},
		{"dev build", "dev", DeploySystemd, []core.Release{rel("0.7.0", false)}, nil, false, "0.7.0", isUnsupported(ReasonDevBuild)},
		{"release list unavailable", "0.6.0", DeploySystemd, nil, errors.New("timeout"), false, "0.7.0", func(err error) bool { return errors.Is(err, ErrReleasesUnavailable) }},
		{"not the latest", "0.6.0", DeploySystemd, []core.Release{rel("0.7.0", false), rel("0.6.5", false)}, nil, false, "0.6.5", isInput},
		{"already up to date", "0.7.0", DeploySystemd, []core.Release{rel("0.7.0", false)}, nil, false, "0.7.0", isInput},
		{"no digest", "0.6.0", DeploySystemd, []core.Release{noDigest}, nil, false, "0.7.0", isInput},
		{"bad version", "0.6.0", DeploySystemd, []core.Release{rel("0.7.0", false)}, nil, false, "latest", isInput},
		{"backup waiting", "0.6.0", DeploySystemd, []core.Release{rel("0.7.0", false)}, nil, true, "0.7.0", func(err error) bool { return errors.Is(err, ErrBackupPending) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newTestService(t, Config{Version: tt.version, Deploy: tt.deploy, Source: &fakeSource{list: tt.list, err: tt.srcErr}, BackupPending: func() bool { return tt.backup }})
			err := s.Update(context.Background(), tt.target)
			if !tt.check(err) {
				t.Errorf("Update = %v", err)
			}
			if len(s.jobs) != 0 || s.busy.Load() {
				t.Errorf("refused update was queued (%d) or kept the slot (%v)", len(s.jobs), s.busy.Load())
			}
		})
	}

	// 有一次在进行时 409。
	s := newTestService(t, Config{Version: "0.6.0", Deploy: DeploySystemd, Source: &fakeSource{list: []core.Release{rel("0.7.0", false)}}})
	if err := s.Update(context.Background(), "v0.7.0"); err != nil || len(s.jobs) != 1 {
		t.Fatalf("Update = %v (queued %d)", err, len(s.jobs))
	}
	if err := s.Update(context.Background(), "0.7.0"); !errors.Is(err, ErrBusy) {
		t.Fatalf("second Update = %v, want ErrBusy", err)
	}
	if v, _ := s.Status(context.Background()); v.Op == nil || v.Op.Target != "0.7.0" || v.Op.Stage != StageDownloading {
		t.Errorf("op = %+v", v.Op)
	}
}

func isUnsupported(reason string) func(error) bool {
	return func(err error) bool {
		var ue *UnsupportedError
		return errors.As(err, &ue) && ue.Reason == reason
	}
}

func isInput(err error) bool {
	var ie *InputError
	return errors.As(err, &ie)
}

// TestUpdateBeforeTheSwap 对假 GitHub（TLS）与假新二进制走真实的下载、校验与自检：换上之前失败的什么也不动；
// 成功的换上新二进制、写下带本进程号的 pending 与库快照，然后要求重启。
func TestUpdateBeforeTheSwap(t *testing.T) {
	good := panelPackage(t, "1.1.0", "ok")
	tests := []struct {
		name    string
		release fakeRelease
		managed bool   // 已经有一个更新过的二进制
		wantErr string // 空表示成功
	}{
		{"success from the system binary", fakeRelease{pkg: good}, false, ""},
		{"success from an updated binary", fakeRelease{pkg: good}, true, ""},
		{"digest mismatch", fakeRelease{pkg: good, digest: "sha256:" + strings.Repeat("0", 64)}, false, "does not match the sha256"},
		{"no cantabox in the package", fakeRelease{pkg: makePackage(t, map[string][]byte{"sing-box": []byte("#!/bin/sh\n")})}, false, "no cantabox in the package"},
		{"truncated package", fakeRelease{pkg: good[:len(good)/2]}, false, "damaged"},
		{"binary reports another version", fakeRelease{pkg: panelPackage(t, "1.1.0", "wrongversion")}, false, "reports version 9.9.9"},
		{"binary does not run", fakeRelease{pkg: panelPackage(t, "1.1.0", "noversion")}, false, "does not run here"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.release.tag = "v1.1.0"
			srv, ca := fakeGitHub(t, tt.release)
			dataDir := t.TempDir()
			dir := filepath.Join(dataDir, dirName)
			writeExecutable(t, filepath.Join(dataDir, dbName), []byte("v1 data"))
			old := fakeBinary(t, "1.0.5", "ok")
			if tt.managed {
				writeExecutable(t, filepath.Join(dir, binName), old)
			}
			var restarts atomic.Int32
			s := newTestService(t, Config{DataDir: dataDir, Version: "1.0.0", Deploy: DeploySystemd, Source: fakeGitHubClient(srv.URL, ca), Restart: func() { restarts.Add(1) }})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go s.Run(ctx)
			if err := s.Update(ctx, "1.1.0"); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(20 * time.Second)
			for {
				v, _ := s.Status(ctx)
				if v.Op == nil || restarts.Load() > 0 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("the update did not finish: %+v", v.Op)
				}
				time.Sleep(10 * time.Millisecond)
			}
			v, _ := s.Status(ctx)

			if tt.wantErr != "" {
				if v.Last == nil || v.Last.OK || v.Last.Code != CodeFailed || !strings.Contains(v.Last.Message, tt.wantErr) || v.Last.To != "1.1.0" {
					t.Errorf("result = %+v, want a failure containing %q", v.Last, tt.wantErr)
				}
				if restarts.Load() != 0 || exists(filepath.Join(dir, pendingName)) || exists(filepath.Join(dir, bakName)) {
					t.Error("a failed update restarted or left a pending update behind")
				}
				if got := readFile(t, filepath.Join(dir, binName)); tt.managed && got != string(old) || !tt.managed && exists(filepath.Join(dir, binName)) {
					t.Error("a failed update touched the installed binary")
				}
				if _, err := s.Status(ctx); s.busy.Load() || err != nil {
					t.Error("a failed update kept the operation slot")
				}
				assertNoStaging(t, dir)
				return
			}

			if restarts.Load() != 1 || v.Op.Stage != StageRestarting {
				t.Fatalf("restarts = %d, op %+v", restarts.Load(), v.Op)
			}
			if got := readFile(t, filepath.Join(dir, binName)); got != string(fakeBinary(t, "1.1.0", "ok")) {
				t.Errorf("selfupdate/cantabox = %q", got)
			}
			var p pending
			if err := json.Unmarshal([]byte(readFile(t, filepath.Join(dir, pendingName))), &p); err != nil {
				t.Fatal(err)
			}
			wantPrev := prevSystem
			if tt.managed {
				wantPrev = prevManaged
				if readFile(t, filepath.Join(dir, bakName)) != string(old) {
					t.Error("cantabox.bak is not the binary that was replaced")
				}
			}
			if p.PID != os.Getpid() || p.From != "1.0.0" || p.To != "1.1.0" || p.Previous != wantPrev {
				t.Errorf("pending = %+v", p)
			}
			if readFile(t, filepath.Join(dir, dbBakName)) != "v1 data" {
				t.Error("no database snapshot")
			}
			assertNoStaging(t, dir)
		})
	}
}

func assertNoStaging(t *testing.T, dir string) {
	t.Helper()
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), stagingPrefix) {
			t.Errorf("staging %s left behind", e.Name())
		}
	}
}

func TestDetectDeploy(t *testing.T) {
	tests := []struct {
		env    map[string]string
		docker bool
		want   Deploy
	}{
		{map[string]string{envDeploy: "docker"}, false, DeployDocker},
		{map[string]string{envDeploy: "systemd", envInvocation: "abc"}, false, DeploySystemd},
		// 照着 env 文件手动运行：没有 systemd 兜底的重启，不算。
		{map[string]string{envDeploy: "systemd"}, false, DeployOther},
		{map[string]string{envInvocation: "abc"}, false, DeployOther},
		{nil, true, DeployDocker},
		{nil, false, DeployOther},
		{map[string]string{envDeploy: "bogus"}, false, DeployOther},
	}
	for _, tt := range tests {
		got := DetectDeploy(func(k string) string { return tt.env[k] }, func(string) bool { return tt.docker })
		if got != tt.want {
			t.Errorf("DetectDeploy(%v, dockerenv %v) = %s, want %s", tt.env, tt.docker, got, tt.want)
		}
	}
}

func TestParseVersionLine(t *testing.T) {
	tests := map[string]string{
		VersionLine("0.7.0", runtime.GOOS, runtime.GOARCH): "0.7.0",
		"cantabox dev (linux/amd64)\n":                     "dev",
		"sing-box version 1.14.4\n":                        "",
		"":                                                 "",
		"cantabox":                                         "",
	}
	for in, want := range tests {
		if got := parseVersionLine(in); got != want {
			t.Errorf("parseVersionLine(%q) = %q, want %q", in, got, want)
		}
	}
}
