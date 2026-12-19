package app

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/backup"
	"github.com/KnifelfStudio/cantabox/internal/config"
	"github.com/KnifelfStudio/cantabox/internal/secret"
	"github.com/KnifelfStudio/cantabox/internal/store"
)

// startedPanel 是一个启动过的面板数据目录（有面板路径与管理员、一个会话、主密钥、一张上传的证书），返回打开的库与面板路径。
func startedPanel(t *testing.T, dir string, log *slog.Logger) (*store.DB, string) {
	t.Helper()
	ctx := context.Background()
	db, settings, svc := reopen(t, config.Config{DataDir: dir}, log)
	path, err := bootstrap(ctx, settings, svc, log)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := secret.LoadOrCreateKey(filepath.Join(dir, secretKeyFile)); err != nil {
		t.Fatal(err)
	}
	certs, err := filepath.Abs(filepath.Join(dir, "certs"))
	if err != nil {
		t.Fatal(err)
	}
	chain := filepath.Join(certs, "custom", "1", "fullchain.pem")
	if err := os.MkdirAll(filepath.Dir(chain), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(chain, []byte("chain of "+dir), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"INSERT INTO sessions (id_hash, created_at, expires_at) VALUES ('s', 1, 9999999999)",
		"INSERT INTO certs (domain, source, status, cert_file, key_file, created_at) VALUES ('a.example.com', 'custom', 'issued', '" + chain + "', '" + filepath.Join(certs, "custom", "1", "privkey.pem") + "', 1)",
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	return db, path
}

func exportTo(t *testing.T, db *store.DB, dir, passphrase string, log *slog.Logger) string {
	t.Helper()
	svc, err := newBackupService(db, dir, nil, nil, log)
	if err != nil {
		t.Fatal(err)
	}
	a, err := svc.Export(context.Background(), passphrase)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	out := filepath.Join(t.TempDir(), a.Name)
	f, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := io.Copy(f, a); err != nil {
		t.Fatal(err)
	}
	return out
}

// 导出、用命令行恢复到另一台机器的空数据目录、启动：面板路径、管理员、证书（路径改到新目录下）、主密钥都在，旧会话不在。
func TestBackupRestoreToEmptyDataDir(t *testing.T) {
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	src := filepath.Join(t.TempDir(), "src")
	srcDB, panelPath := startedPanel(t, src, log)
	archive := exportTo(t, srcDB, src, "a long passphrase", log)
	srcDB.Close()

	dst := filepath.Join(t.TempDir(), "dst")
	passFile := filepath.Join(t.TempDir(), "pass")
	if err := os.WriteFile(passFile, []byte("a long passphrase\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{DataDir: dst, Args: []string{archive}, PassphraseFile: passFile}
	var out bytes.Buffer
	if err := Restore(ctx, cfg, log, &out); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if !strings.Contains(out.String(), "panel path: /"+panelPath+"/\nusername:   admin\n") || strings.Contains(out.String(), "saved to") {
		t.Errorf("Restore printed %q", out.String())
	}
	// 待恢复的备份会在启动时换掉整个库，现在 reset-admin 的改动会被丢掉，所以拒绝。
	if err := ResetAdmin(ctx, cfg, log, io.Discard); err == nil {
		t.Error("ResetAdmin ran while a restore is pending")
	}

	// 下一次启动：先换数据，再打开库（Run 的顺序）。
	if restored, err := backup.ApplyPending(dst); err != nil || !restored {
		t.Fatalf("ApplyPending = %v, %v", restored, err)
	}
	db, settings, _ := reopen(t, cfg, log)
	defer db.Close()
	if got, err := ensurePanelPath(ctx, settings); err != nil || got != panelPath {
		t.Errorf("panel path = %q, %v; want %q", got, err, panelPath)
	}
	var user string
	var sessions int
	if err := db.QueryRowContext(ctx, "SELECT username FROM admin").Scan(&user); err != nil || user != "admin" {
		t.Errorf("admin = %q, %v", user, err)
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM sessions").Scan(&sessions); err != nil || sessions != 0 {
		t.Errorf("sessions = %d, %v; want 0", sessions, err)
	}
	var chain string
	if err := db.QueryRowContext(ctx, "SELECT cert_file FROM certs").Scan(&chain); err != nil {
		t.Fatal(err)
	}
	dstCerts, _ := filepath.Abs(filepath.Join(dst, "certs"))
	if want := filepath.Join(dstCerts, "custom", "1", "fullchain.pem"); chain != want {
		t.Errorf("cert_file = %q, want %q", chain, want)
	}
	if b, err := os.ReadFile(chain); err != nil || string(b) != "chain of "+src {
		t.Errorf("certificate file = %q, %v", b, err)
	}
	srcKey, _ := os.ReadFile(filepath.Join(src, secretKeyFile))
	if dstKey, err := os.ReadFile(filepath.Join(dst, secretKeyFile)); err != nil || !bytes.Equal(dstKey, srcKey) {
		t.Errorf("secret.key not carried over: %v", err)
	}
}

// 没有给备份文件时什么都不做。
func TestRestoreRequiresArchive(t *testing.T) {
	if err := Restore(context.Background(), config.Config{DataDir: filepath.Join(t.TempDir(), "dst")},
		slog.New(slog.NewTextHandler(io.Discard, nil)), io.Discard); err == nil {
		t.Fatal("Restore without an archive argument succeeded")
	}
}
