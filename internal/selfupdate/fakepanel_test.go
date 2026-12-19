package selfupdate

// 测试里的"面板二进制"是一个 sh 脚本：它带着自己的版本号与行为 exec 测试二进制本身（TestMain 认出 SELFUPDATE_FAKE），
// 由 fakePanel 扮演 cmd/cantabox 的 main：version 子命令、Launch、确认、以及作为旧版本执行一次真实的 Service.Update
// （下载自 httptest 的 TLS 假 GitHub）后像 main.reexec 那样 exec 自己。脚本才是磁盘上被换来换去的文件，所以 Launch 的
// exec、改名、回滚走的都是真实的进程与文件路径；测试函数扮演 systemd：进程以非零码退出就重新拉起"系统二进制"。

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/core"
	"github.com/KnifelfStudio/cantabox/internal/store"
)

const (
	envFake        = "SELFUPDATE_FAKE"
	envFakeVersion = "FAKE_VERSION"
	envFakeMode    = "FAKE_MODE" // ok / crash / hang / noversion / wrongversion
	envFakeExe     = "FAKE_EXE"
	envFakeAPI     = "FAKE_API"
	envFakeCA      = "FAKE_CA"
	envFakeTarget  = "FAKE_TARGET"
	triggerName    = "do-update" // 数据目录里有它，旧版本就执行一次更新（用完即删，免得回滚后又更新）
	runsName       = "runs"      // 每个开始服务的版本记一行
)

func TestMain(m *testing.M) {
	if os.Getenv(envFake) == "1" {
		fakePanel()
		return
	}
	os.Exit(m.Run())
}

func fakePanel() {
	ver, mode, exe := os.Getenv(envFakeVersion), os.Getenv(envFakeMode), os.Getenv(envFakeExe)
	args := os.Args[1:]
	if len(args) == 1 && args[0] == "version" {
		switch mode {
		case "noversion":
			os.Exit(1)
		case "wrongversion":
			ver = "9.9.9"
		}
		fmt.Println(VersionLine(ver, runtime.GOOS, runtime.GOARCH))
		os.Exit(0)
	}
	dataDir := args[0]
	log := slog.New(slog.NewTextHandler(os.Stderr, nil)).With("fake", ver)
	attempt, err := Launch(LaunchOptions{DataDir: dataDir, Serve: true, Deploy: DeploySystemd, Log: log, ConfirmDelay: 100 * time.Millisecond, ConfirmTimeout: 2 * time.Second})
	if err != nil {
		log.Error("launch", "err", err)
		os.Exit(3)
	}
	appendLine(filepath.Join(dataDir, runsName), ver)

	if attempt != nil {
		// 新版本像真的面板一样先改数据库，再决定死活：回滚必须把库换回来。
		_ = os.WriteFile(filepath.Join(dataDir, dbName), []byte("migrated by "+ver), 0o600)
		_ = os.WriteFile(filepath.Join(dataDir, dbName+"-wal"), []byte("wal of "+ver), 0o600)
		switch mode {
		case "crash":
			os.Exit(1)
		case "hang":
			time.Sleep(time.Hour) // 看门狗让它退出
		}
		attempt.Run(context.Background())
		os.Exit(0)
	}

	trigger := filepath.Join(dataDir, triggerName)
	if _, err := os.Stat(trigger); err != nil {
		os.Exit(0)
	}
	_ = os.Remove(trigger)
	restarted := make(chan struct{})
	svc, err := NewService(Config{
		DataDir: dataDir, Version: ver, Deploy: DeploySystemd, DB: fileSnapshotter{dataDir}, Settings: &memSettings{m: map[string]string{SettingRepo: "o/r"}},
		Source: fakeGitHubClient(os.Getenv(envFakeAPI), os.Getenv(envFakeCA)), Restart: func() { close(restarted) }, BackupPending: func() bool { return false }, Log: log,
	})
	if err != nil {
		log.Error("service", "err", err)
		os.Exit(4)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go svc.Run(ctx)
	if err := svc.Update(ctx, os.Getenv(envFakeTarget)); err != nil {
		log.Error("update", "err", err)
		os.Exit(5)
	}
	deadline := time.After(30 * time.Second)
	for {
		select {
		case <-restarted:
			cancel()
			// 与 main.reexec 一样：同一个进程号、同样的参数与环境重新执行"自己"。
			err := syscall.Exec(exe, os.Args, os.Environ())
			log.Error("reexec", "err", err)
			os.Exit(1)
		case <-deadline:
			os.Exit(6)
		case <-time.After(20 * time.Millisecond):
			if v, _ := svc.Status(ctx); v.Op == nil {
				os.Exit(0) // 更新在换上之前就失败了，照常运行（这里直接退出）
			}
		}
	}
}

func appendLine(path, line string) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err == nil {
		fmt.Fprintln(f, line)
		f.Close()
	}
}

// fileSnapshotter 把"数据库"（测试里是个普通文件）复制成快照，代替 VACUUM INTO。
type fileSnapshotter struct{ dataDir string }

func (s fileSnapshotter) Snapshot(_ context.Context, path string) error {
	raw, err := os.ReadFile(filepath.Join(s.dataDir, dbName))
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o600)
}

type memSettings struct {
	mu sync.Mutex
	m  map[string]string
}

func (s *memSettings) Get(_ context.Context, key string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.m[key]
	if !ok {
		return "", store.ErrNotFound
	}
	return v, nil
}

func (s *memSettings) Set(_ context.Context, key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[key] = value
	return nil
}

// fakeGitHubClient 是指向假 GitHub 的真实客户端，只信任那个 httptest 服务器的证书。
func fakeGitHubClient(api, caFile string) *core.GitHub {
	pool := x509.NewCertPool()
	if raw, err := os.ReadFile(caFile); err == nil {
		pool.AppendCertsFromPEM(raw)
	}
	g := core.NewGitHub()
	g.API = api
	g.Client.Transport = &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}
	return g
}

// fakeRelease 是假 GitHub 上的一个发行版。
type fakeRelease struct {
	tag        string
	prerelease bool
	pkg        []byte // 资产内容；nil 表示没有本机的资产
	digest     string // 空：按 pkg 计算；"-"：不给 digest
}

// fakeGitHub 起一个 TLS 的假 GitHub：/repos/o/r/releases 与资产下载。返回服务器、写好证书的文件。
func fakeGitHub(t *testing.T, releases ...fakeRelease) (*httptest.Server, string) {
	t.Helper()
	var srv *httptest.Server
	asset := fmt.Sprintf("cantabox-%s-%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/o/r/releases", func(w http.ResponseWriter, r *http.Request) {
		var out []map[string]any
		for i, rel := range releases {
			item := map[string]any{"tag_name": rel.tag, "prerelease": rel.prerelease, "published_at": "2026-11-01T00:00:00Z", "assets": []any{}}
			if rel.pkg != nil {
				sum := sha256.Sum256(rel.pkg)
				digest := "sha256:" + hex.EncodeToString(sum[:])
				switch rel.digest {
				case "":
				case "-":
					digest = ""
				default:
					digest = rel.digest
				}
				item["assets"] = []any{map[string]any{"name": asset, "size": len(rel.pkg), "browser_download_url": fmt.Sprintf("%s/asset/%d", srv.URL, i), "digest": digest}}
			}
			out = append(out, item)
		}
		_ = json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("GET /asset/{i}", func(w http.ResponseWriter, r *http.Request) {
		var i int
		fmt.Sscan(r.PathValue("i"), &i)
		_, _ = w.Write(releases[i].pkg)
	})
	srv = httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	return srv, ca
}

// fakeBinary 返回一个"面板二进制"（sh 脚本）的内容：exec 测试二进制、带上版本号与行为。
func fakeBinary(t *testing.T, version, mode string) []byte {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Appendf(nil, "#!/bin/sh\nexec env %s=1 %s=%s %s=%s %s=\"$0\" '%s' \"$@\"\n", envFake, envFakeVersion, version, envFakeMode, mode, envFakeExe, self)
}

// makePackage 照 `make release` 的样子打包：cantabox、sing-box、unit 都在包的根目录。
func makePackage(t *testing.T, entries map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for _, name := range []string{"cantabox", "sing-box", "cantabox.service"} {
		body, ok := entries[name]
		if !ok {
			continue
		}
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write(body)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func panelPackage(t *testing.T, version, mode string) []byte {
	return makePackage(t, map[string][]byte{"cantabox": fakeBinary(t, version, mode), "sing-box": []byte("#!/bin/sh\n"), "cantabox.service": []byte("[Service]\n")})
}

func writeExecutable(t *testing.T, path string, body []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0o755); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return string(raw)
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// unit 扮演 systemd（Restart=on-failure）：运行系统二进制，非零退出就重新拉起，直到某次正常退出。返回各次的输出。
func unit(t *testing.T, sysBin, dataDir string, env ...string) string {
	t.Helper()
	var logs strings.Builder
	for start := 1; start <= 5; start++ {
		cmd := exec.Command(sysBin, dataDir)
		cmd.Env = append(os.Environ(), env...)
		out, err := cmd.CombinedOutput()
		fmt.Fprintf(&logs, "--- start %d (err %v)\n%s", start, err, out)
		var ee *exec.ExitError
		if err == nil {
			return logs.String()
		}
		if !errors.As(err, &ee) {
			t.Fatalf("run %s: %v\n%s", sysBin, err, logs.String())
		}
	}
	t.Fatalf("the unit did not settle\n%s", logs.String())
	return ""
}

func runs(t *testing.T, dataDir string) []string {
	return strings.Fields(readFile(t, filepath.Join(dataDir, runsName)))
}
