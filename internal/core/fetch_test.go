package core

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/store"
)

func TestFetch(t *testing.T) {
	f := newFixture(t, testHealth, nil)
	argsFile := filepath.Join(t.TempDir(), "args")
	t.Setenv("CORE_FAKE_FETCH_ARGS", argsFile)
	if err := f.mgr.Fetch(context.Background(), []byte(`{}`), "node", "https://x.test/204"); err != nil {
		t.Fatal(err)
	}
	args, _ := os.ReadFile(argsFile)
	fields := strings.Fields(string(args))
	if len(fields) != 7 || strings.Join(fields[:3], " ") != "fetch --disable-color -c" || strings.Join(fields[4:], " ") != "-o node https://x.test/204" {
		t.Fatalf("args = %q", args)
	}
	// 配置里有用户的凭据，用完连目录一起删掉。
	if _, err := os.Stat(filepath.Dir(fields[3])); !os.IsNotExist(err) {
		t.Errorf("temp dir %s was left behind (%v)", filepath.Dir(fields[3]), err)
	}
}

func TestFetchFailureDoesNotLeakPaths(t *testing.T) {
	f := newFixture(t, testHealth, nil)
	t.Setenv("CORE_FAKE_FETCH_FAIL", "1")
	err := f.mgr.Fetch(context.Background(), []byte(`{}`), "node", "https://x.test/204")
	if err == nil || !strings.Contains(err.Error(), "connection reset by peer") {
		t.Fatalf("err = %v, want the core's reason", err)
	}
	if strings.Contains(err.Error(), os.TempDir()) {
		t.Errorf("err %q leaks the temp path", err)
	}
}

func TestFetchNotInstalled(t *testing.T) {
	f := newFixture(t, testHealth, nil)
	ctx := context.Background()
	if err := store.NewSettings(f.db).Set(ctx, SettingBinaryPath, filepath.Join(t.TempDir(), "nope", "sing-box")); err != nil {
		t.Fatal(err)
	}
	if err := f.mgr.Fetch(ctx, []byte(`{}`), "node", "https://x.test"); !errors.Is(err, ErrNotInstalled) {
		t.Errorf("err = %v, want ErrNotInstalled", err)
	}
}

func TestFetchWithRealSingBox(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, testHealth, nil)
	if err := store.NewSettings(f.db).Set(ctx, SettingBinaryPath, realSingBox(t)); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	cfg := []byte(`{"outbounds":[{"type":"direct","tag":"node"}]}`)
	if err := f.mgr.Fetch(ctx, cfg, "node", srv.URL); err != nil {
		t.Errorf("Fetch = %v", err)
	}
	srv.Close()
	if err := f.mgr.Fetch(ctx, cfg, "node", srv.URL); err == nil {
		t.Error("fetching a closed port succeeded")
	} else {
		t.Log(err)
	}
}
