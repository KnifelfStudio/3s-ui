package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/backup"
)

func migratedDB(t *testing.T, path string) *DB {
	t.Helper()
	db, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestOpenRestoreRejects(t *testing.T) {
	ctx := context.Background()
	isInvalid := func(err error) bool {
		var ie *backup.InvalidError
		return errors.As(err, &ie)
	}
	tests := []struct {
		name  string
		setup func(t *testing.T, path string)
		want  func(error) bool
	}{
		{"not SQLite", func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte("this is definitely not a database, just some text"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, isInvalid},
		{"some other SQLite database", func(t *testing.T, path string) {
			db, err := Open(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if _, err := db.ExecContext(ctx, "CREATE TABLE notes (body TEXT)"); err != nil {
				t.Fatal(err)
			}
		}, isInvalid},
		{"made by a newer panel", func(t *testing.T, path string) {
			db := migratedDB(t, path)
			defer db.Close()
			if _, err := db.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", schemaVersion+1)); err != nil {
				t.Fatal(err)
			}
		}, func(err error) bool { return errors.Is(err, backup.ErrTooNew) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "panel.db")
			tt.setup(t, path)
			db, err := OpenRestore(ctx, path)
			if err == nil {
				db.Close()
			}
			if !tt.want(err) {
				t.Fatalf("OpenRestore = %v, want a different error", err)
			}
		})
	}
}

func TestPrepareRestore(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "panel.db")
	db := migratedDB(t, path)
	for _, q := range []string{
		"INSERT INTO admin (id, username, password_hash) VALUES (1, 'boss', 'hash')",
		"INSERT INTO sessions (id_hash, created_at, expires_at) VALUES ('s1', 1, 2), ('s2', 1, 2)",
		`INSERT INTO certs (domain, status, cert_file, key_file, created_at) VALUES
			('a.com', 'issued', '/old/certs/a.crt', '/old/certs/a.key', 1),
			('b.com', 'issued', '/old/certs2/b.crt', '/elsewhere/b.key', 1),
			('c.com', 'pending', '', '', 1)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	db, err := OpenRestore(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	username, err := db.PrepareRestore(ctx, "/old/certs", "/new/data/certs")
	if err != nil || username != "boss" {
		t.Fatalf("PrepareRestore = %q, %v", username, err)
	}
	var sessions int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM sessions").Scan(&sessions); err != nil || sessions != 0 {
		t.Errorf("sessions left = %d, %v; want 0", sessions, err)
	}
	want := map[string][2]string{
		"a.com": {"/new/data/certs/a.crt", "/new/data/certs/a.key"},
		"b.com": {"/old/certs2/b.crt", "/elsewhere/b.key"}, // 前缀只是看着像、或在证书目录之外的不动
		"c.com": {"", ""},
	}
	rows, err := db.QueryContext(ctx, "SELECT domain, cert_file, key_file FROM certs")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var d, c, k string
		if err := rows.Scan(&d, &c, &k); err != nil {
			t.Fatal(err)
		}
		if got := [2]string{c, k}; got != want[d] {
			t.Errorf("%s files = %v, want %v", d, got, want[d])
		}
	}

	// 没有管理员的库（从没启动完成过的面板）不能用来恢复。
	empty := migratedDB(t, filepath.Join(t.TempDir(), "panel.db"))
	defer empty.Close()
	var ie *backup.InvalidError
	if _, err := empty.PrepareRestore(ctx, "/a", "/b"); !errors.As(err, &ie) {
		t.Errorf("PrepareRestore without an admin = %v, want InvalidError", err)
	}
}

func TestSnapshot(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db := migratedDB(t, filepath.Join(dir, "panel.db"))
	defer db.Close()
	if err := NewSettings(db).Set(ctx, "k", "v"); err != nil {
		t.Fatal(err)
	}
	snap := filepath.Join(dir, "snap.db")
	if err := db.Snapshot(ctx, snap); err != nil {
		t.Fatal(err)
	}
	copyDB, err := OpenRestore(ctx, snap)
	if err != nil {
		t.Fatal(err)
	}
	defer copyDB.Close()
	if v, err := NewSettings(copyDB).Get(ctx, "k"); err != nil || v != "v" {
		t.Errorf("snapshot has k = %q, %v", v, err)
	}
	if err := db.Snapshot(ctx, snap); err == nil {
		t.Error("Snapshot over an existing file succeeded")
	}
}
