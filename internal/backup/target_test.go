package backup

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/webdav"
)

func TestScheduledName(t *testing.T) {
	at := time.Date(2026, 11, 21, 3, 4, 5, 0, time.FixedZone("CST", 8*3600))
	if got := scheduledName(at, false); got != "cantabox-backup-20261120-190405Z.tar.gz" {
		t.Errorf("name = %s", got)
	}
	if got := scheduledName(at, true); got != "cantabox-backup-20261120-190405Z.tar.gz.enc" || !scheduledNameRe.MatchString(got) {
		t.Errorf("encrypted name = %s", got)
	}
}

func TestExpired(t *testing.T) {
	n := func(day int, enc bool) string {
		return scheduledName(time.Date(2026, 1, day, 0, 0, 0, 0, time.UTC), enc)
	}
	unrelated := []string{
		"cantabox-backup-20260101-000000.tar.gz", // 网页导出的名字（本地时间、没有 Z）
		"pre-restore-20260101-000000.tar.gz",
		"notes.txt",
		"cantabox-backup-20260101-000000Z.tar.gz.bak",
		".cantabox-upload-123",
	}
	tests := []struct {
		name    string
		names   []string
		keep    int
		current string
		del     []string
		kept    int
	}{
		{"under the limit", []string{n(1, false), n(2, false)}, 3, n(3, false), nil, 3},
		{"keeps the newest", []string{n(1, false), n(2, true), n(3, false), n(4, true)}, 2, n(4, true), []string{n(2, true), n(1, false)}, 2},
		{"keep one", []string{n(1, false), n(2, false), n(3, false)}, 1, n(3, false), []string{n(2, false), n(1, false)}, 1},
		{"never touches other files", append(slices.Clone(unrelated), n(1, false), n(2, false)), 1, n(2, false), []string{n(1, false)}, 1},
		// 时钟被调回：刚上传的反而最"旧"，它照样留下，删的是别的。
		{"current is the oldest", []string{n(5, false), n(6, false), n(1, false)}, 2, n(1, false), []string{n(5, false)}, 2},
		{"current not listed yet", []string{n(1, false), n(2, false)}, 2, n(3, false), []string{n(1, false)}, 2},
		{"duplicates", []string{n(1, false), n(1, false), n(2, false)}, 2, n(2, false), nil, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			del, kept := expired(tt.names, tt.keep, tt.current)
			if !slices.Equal(del, tt.del) || kept != tt.kept {
				t.Errorf("expired = %v %d, want %v %d", del, kept, tt.del, tt.kept)
			}
		})
	}
}

func TestMerge(t *testing.T) {
	spec := TargetSpec{ID: "x", Name: "X", Fields: []TargetField{
		{ID: "url", Label: "URL", Required: true},
		{ID: "note", Label: "Note"},
		{ID: "pass", Label: "Password", Secret: true, Required: true},
		{ID: "mode", Label: "Mode", Options: []string{"a", "b"}},
	}}
	old := map[string]string{"url": "u0", "note": "n0", "pass": "p0", "mode": "b"}
	tests := []struct {
		name    string
		old, in map[string]string
		want    map[string]string
		wantErr string
	}{
		{"secret kept, plain cleared", old, map[string]string{"url": "u1"}, map[string]string{"url": "u1", "pass": "p0", "mode": "a"}, ""},
		{"secret replaced", old, map[string]string{"url": "u1", "pass": " p1 ", "mode": "b"}, map[string]string{"url": "u1", "pass": "p1", "mode": "b"}, ""},
		{"required secret missing", nil, map[string]string{"url": "u1"}, nil, "pass is required"},
		{"required plain missing", old, map[string]string{"pass": "p1"}, nil, "url is required"},
		{"unknown field", old, map[string]string{"url": "u", "extra": "1"}, nil, "unknown field"},
		{"bad option", old, map[string]string{"url": "u", "mode": "c"}, nil, "mode must be one of a, b"},
		{"control character", old, map[string]string{"url": "u\nx"}, nil, "without line breaks"},
		{"too long", old, map[string]string{"url": strings.Repeat("u", maxFieldLen+1)}, nil, "at most"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := spec.merge(tt.old, tt.in)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				if strings.Contains(err.Error(), "p0") || strings.Contains(err.Error(), "p1") {
					t.Errorf("error leaks a secret: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tt.want) {
				t.Errorf("merge = %v, want %v", got, tt.want)
			}
			for k, v := range tt.want {
				if got[k] != v {
					t.Errorf("merge[%s] = %q, want %q", k, got[k], v)
				}
			}
		})
	}
	config, secrets := spec.split(map[string]string{"url": "u", "pass": "p", "mode": "a"})
	if len(config) != 2 || config["url"] != "u" || len(secrets) != 1 || secrets["pass"] != "p" {
		t.Errorf("split = %v %v", config, secrets)
	}
}

func TestRemoteURL(t *testing.T) {
	tests := []struct {
		raw string
		ok  bool
	}{
		{"https://dav.example.com/a/", true},
		{"http://127.0.0.1:8080/a", true},
		{"http://[::1]/a", true},
		{"http://localhost/a", true},
		{"http://dav.example.com/a", false},
		{"http://10.0.0.1/a", false},
		{"ftp://dav.example.com/", false},
		{"https://user:pass@dav.example.com/", false},
		{"https://dav.example.com/?q=1", false},
		{"dav.example.com/a", false},
		{"", false},
	}
	for _, tt := range tests {
		if _, err := remoteURL(tt.raw); (err == nil) != tt.ok {
			t.Errorf("remoteURL(%q) err = %v, want ok=%v", tt.raw, err, tt.ok)
		}
	}
}

// 每种目标的共同行为：上传（同名覆盖）、列出、删除（删不存在的不算错）。
func exerciseTarget(t *testing.T, tg Target) {
	t.Helper()
	ctx := context.Background()
	for _, n := range []string{"a.tar.gz", "b.tar.gz", "a.tar.gz"} {
		content := "content of " + n
		if err := tg.Put(ctx, n, strings.NewReader(content+"and more"), int64(len(content))); err != nil {
			t.Fatalf("Put %s: %v", n, err)
		}
	}
	names, err := tg.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"a.tar.gz", "b.tar.gz", "unrelated.txt"}) {
		t.Errorf("List = %v", names)
	}
	if err := tg.Delete(ctx, "a.tar.gz"); err != nil {
		t.Fatal(err)
	}
	if err := tg.Delete(ctx, "a.tar.gz"); err != nil {
		t.Errorf("deleting a missing file = %v", err)
	}
	names, _ = tg.List(ctx)
	if slices.Contains(names, "a.tar.gz") {
		t.Errorf("after Delete, List = %v", names)
	}
}

func TestLocalTarget(t *testing.T) {
	if _, err := Targets()[slices.IndexFunc(Targets(), func(s TargetSpec) bool { return s.ID == "local" })].New(map[string]string{"dir": "relative/dir"}); err == nil {
		t.Error("a relative directory was accepted")
	}
	dir := filepath.Join(t.TempDir(), "new", "backups")
	writeFile(t, filepath.Join(dir, "unrelated.txt"), "keep me")
	tg := localTarget{dir: dir}
	exerciseTarget(t, tg)
	b, err := os.ReadFile(filepath.Join(dir, "b.tar.gz"))
	if err != nil || string(b) != "content of b.tar.gz" {
		t.Errorf("b.tar.gz = %q %v (only size bytes are written)", b, err)
	}
	if fi, _ := os.Stat(filepath.Join(dir, "b.tar.gz")); fi.Mode().Perm() != 0o600 {
		t.Errorf("file mode = %v", fi.Mode())
	}
	if err := tg.Delete(context.Background(), "../escape"); err == nil {
		t.Error("deleted a path outside the directory")
	}
	// 目录不可写时报错，不留临时文件。
	ro := t.TempDir()
	if err := os.Chmod(ro, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o700) })
	if err := (localTarget{dir: ro}).Put(context.Background(), "x", strings.NewReader("x"), 1); err == nil {
		t.Error("Put into a read-only directory succeeded")
	}
}

// WebDAV 用 golang.org/x/net/webdav 起一个真实的服务端：请求形态（PUT、PROPFIND Depth: 1、DELETE、Basic 认证）都由它来检验。
func TestWebDAVTarget(t *testing.T) {
	fs := webdav.NewMemFS()
	ctx := context.Background()
	if err := fs.Mkdir(ctx, "/backups", 0o700); err != nil {
		t.Fatal(err)
	}
	f, _ := fs.OpenFile(ctx, "/backups/unrelated.txt", os.O_CREATE|os.O_WRONLY, 0o600)
	_, _ = f.Write([]byte("x"))
	_ = f.Close()
	_ = fs.Mkdir(ctx, "/backups/sub", 0o700)
	dav := &webdav.Handler{FileSystem: fs, LockSystem: webdav.NewMemLS()}
	var methods []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "me" || p != "s3cret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		methods = append(methods, r.Method)
		dav.ServeHTTP(w, r)
	}))
	defer srv.Close()

	spec := Targets()[slices.IndexFunc(Targets(), func(s TargetSpec) bool { return s.ID == "webdav" })]
	tg, err := spec.New(map[string]string{"url": srv.URL + "/backups", "username": "me", "password": "s3cret"})
	if err != nil {
		t.Fatal(err)
	}
	exerciseTarget(t, tg)
	if !slices.Contains(methods, "PROPFIND") || !slices.Contains(methods, "PUT") || !slices.Contains(methods, "DELETE") {
		t.Errorf("methods = %v", methods)
	}
	got, err := fs.OpenFile(ctx, "/backups/b.tar.gz", os.O_RDONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	fi, _ := got.Stat()
	if fi.Size() != int64(len("content of b.tar.gz")) {
		t.Errorf("uploaded size = %d", fi.Size())
	}

	wrong, _ := spec.New(map[string]string{"url": srv.URL + "/backups/", "username": "me", "password": "nope"})
	if err := wrong.Put(ctx, "x", strings.NewReader("x"), 1); err == nil || !strings.Contains(err.Error(), "401") || strings.Contains(err.Error(), "nope") {
		t.Errorf("wrong password: %v", err)
	}
	missing, _ := spec.New(map[string]string{"url": srv.URL + "/nope/", "username": "me", "password": "s3cret"})
	if err := missing.Put(ctx, "x", strings.NewReader("x"), 1); err == nil || !strings.Contains(err.Error(), "folder") {
		t.Errorf("missing folder: %v", err)
	}
}

// 重定向不跟随：凭据只发给管理员填的地址。
func TestRemoteClientDoesNotFollowRedirects(t *testing.T) {
	var hits int
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++ }))
	defer other.Close()
	srv := httptest.NewServer(http.RedirectHandler(other.URL+"/x/", http.StatusTemporaryRedirect))
	defer srv.Close()
	tg, _ := Targets()[slices.IndexFunc(Targets(), func(s TargetSpec) bool { return s.ID == "webdav" })].New(map[string]string{"url": srv.URL + "/a/", "password": "p"})
	if err := tg.Put(context.Background(), "x", strings.NewReader("x"), 1); err == nil || !strings.Contains(err.Error(), "redirect") {
		t.Errorf("Put = %v", err)
	}
	if hits != 0 {
		t.Errorf("the redirect was followed %d times", hits)
	}
}
