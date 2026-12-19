package app

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/cert"
	"github.com/KnifelfStudio/cantabox/internal/config"
	"github.com/KnifelfStudio/cantabox/internal/secret"
	"github.com/KnifelfStudio/cantabox/internal/store"
)

// 证书目录在数据目录下、只有面板用户可访问；入站保留的验证端口取自设置，没保存过用缺省。
func TestCertWiring(t *testing.T) {
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := config.Config{DataDir: filepath.Join(t.TempDir(), "data")}
	db, err := openStore(ctx, cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	if port, err := certHTTPPort(ctx, db); err != nil || port != cert.DefaultHTTPPort {
		t.Errorf("default port = %d, %v", port, err)
	}
	if err := store.NewCerts(db).SaveSettings(ctx, cert.Settings{HTTPPort: 18123}); err != nil {
		t.Fatal(err)
	}
	if port, err := certHTTPPort(ctx, db); err != nil || port != 18123 {
		t.Errorf("saved port = %d, %v", port, err)
	}

	box, err := newSecretBox(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	svc, magic, err := newCertService(db, cfg.DataDir, box, nil, nil, nil, log)
	if err != nil || svc == nil {
		t.Fatalf("newCertService: %v", err)
	}
	t.Cleanup(magic.Close)
	info, err := os.Stat(filepath.Join(cfg.DataDir, "certs"))
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("certs dir: %v, %v; want it created with perm 700", info, err)
	}

	// 主密钥首次启动生成（0600），之后沿用：换了密钥库里的 DNS 凭据就全打不开了。
	keyPath := filepath.Join(cfg.DataDir, secretKeyFile)
	key, err := os.ReadFile(keyPath)
	info, serr := os.Stat(keyPath)
	if err != nil || serr != nil || len(key) != secret.KeySize || info.Mode().Perm() != 0o600 {
		t.Fatalf("key file: %d bytes, %v, %v, %v; want %d bytes, perm 600", len(key), err, serr, info, secret.KeySize)
	}
	if _, err := newSecretBox(cfg.DataDir); err != nil {
		t.Fatal(err)
	}
	if again, _ := os.ReadFile(keyPath); !bytes.Equal(again, key) {
		t.Error("the key changed on restart")
	}
}
