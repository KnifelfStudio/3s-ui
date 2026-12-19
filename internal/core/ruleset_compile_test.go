package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/store"
)

func TestCompile(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, testHealth, nil)

	argsFile := filepath.Join(t.TempDir(), "args")
	t.Setenv("CORE_FAKE_COMPILE_ARGS", argsFile)
	got, err := f.mgr.Compile(ctx, []byte(`{"version":1}`))
	if err != nil || string(got) != `SRS{"version":1}` {
		t.Fatalf("Compile = %q, %v", got, err)
	}
	args, _ := os.ReadFile(argsFile)
	if !strings.HasPrefix(string(args), "compile --output ") {
		t.Errorf("args = %q, want compile --output <out> <in>", args)
	}
	// 临时目录事后清掉：参数里的输出文件所在目录不再存在。
	if fields := strings.Fields(string(args)); len(fields) != 4 {
		t.Fatalf("args = %q", args)
	} else if _, err := os.Stat(filepath.Dir(fields[2])); !os.IsNotExist(err) {
		t.Errorf("temp dir %s was left behind (%v)", filepath.Dir(fields[2]), err)
	}
}

func TestCompileFailureDoesNotLeakPaths(t *testing.T) {
	f := newFixture(t, testHealth, nil)
	t.Setenv("CORE_FAKE_COMPILE_FAIL", "1")
	_, err := f.mgr.Compile(context.Background(), []byte(`{`))
	if err == nil || !strings.Contains(err.Error(), "unexpected end of JSON input") {
		t.Fatalf("err = %v, want the core's reason", err)
	}
	if strings.Contains(err.Error(), os.TempDir()) {
		t.Errorf("err %q leaks the temp path", err)
	}
}

func TestCompileNotInstalled(t *testing.T) {
	f := newFixture(t, testHealth, nil)
	ctx := context.Background()
	if err := store.NewSettings(f.db).Set(ctx, SettingBinaryPath, filepath.Join(t.TempDir(), "nope", "sing-box")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.mgr.Compile(ctx, []byte(`{}`)); !errors.Is(err, ErrNotInstalled) {
		t.Errorf("err = %v, want ErrNotInstalled", err)
	}
}
