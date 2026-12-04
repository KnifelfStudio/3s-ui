package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// newTestDB 打开一个全新的、建好表的临时数据库。每个测试独占一个文件，互不影响。
func newTestDB(t *testing.T) *DB {
	t.Helper()
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Init(ctx); err != nil {
		t.Fatalf("Init: %v", err)
	}
	return db
}

// 连接池里的每条连接都必须带上这些 pragma，而不只是第一条：
// 同时占住多条连接逐一检查。
func TestOpenPragmasApplyToEveryConnection(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)

	tests := []struct {
		pragma string
		want   string
	}{
		{"foreign_keys", "1"},
		{"journal_mode", "wal"},
		{"busy_timeout", "5000"},
	}

	const conns = 4
	held := make([]*sql.Conn, 0, conns)
	defer func() {
		for _, c := range held {
			_ = c.Close()
		}
	}()
	for i := 0; i < conns; i++ {
		conn, err := db.Conn(ctx)
		if err != nil {
			t.Fatalf("Conn %d: %v", i, err)
		}
		held = append(held, conn)
		for _, tt := range tests {
			var got string
			if err := conn.QueryRowContext(ctx, "PRAGMA "+tt.pragma).Scan(&got); err != nil {
				t.Fatalf("conn %d PRAGMA %s: %v", i, tt.pragma, err)
			}
			if got != tt.want {
				t.Errorf("conn %d PRAGMA %s = %q, want %q", i, tt.pragma, got, tt.want)
			}
		}
	}
}

// 数据目录路径里可能有空格、# 等字符，DSN 必须正确转义。
func TestOpenPathWithSpecialChars(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "my data #1?", "panel.db")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()
	if err := db.Init(ctx); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if err := NewSettings(db).Set(ctx, "k", "v"); err != nil {
		t.Fatalf("Set: %v", err)
	}
}

func TestWithTx(t *testing.T) {
	errBoom := errors.New("boom")
	tests := []struct {
		name    string
		fnErr   error
		visible bool // 事务结束后，事务外是否能读到写入的值
	}{
		{name: "commit", fnErr: nil, visible: true},
		{name: "rollback on error", fnErr: errBoom, visible: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			db := newTestDB(t)

			err := db.WithTx(ctx, func(q Querier) error {
				s := NewSettings(q)
				if err := s.Set(ctx, "k", "v"); err != nil {
					return err
				}
				// 事务内能读到自己尚未提交的写入（core.Builder 依赖这一点）。
				if got, err := s.Get(ctx, "k"); err != nil || got != "v" {
					t.Errorf("in-tx Get = %q, %v; want v, nil", got, err)
				}
				// 事务外看不到未提交的数据。
				if _, err := NewSettings(db).Get(ctx, "k"); !errors.Is(err, ErrNotFound) {
					t.Errorf("outside-tx Get err = %v, want ErrNotFound", err)
				}
				return tt.fnErr
			})
			if !errors.Is(err, tt.fnErr) {
				t.Fatalf("WithTx err = %v, want %v", err, tt.fnErr)
			}

			got, err := NewSettings(db).Get(ctx, "k")
			if tt.visible {
				if err != nil || got != "v" {
					t.Errorf("after commit Get = %q, %v; want v, nil", got, err)
				}
			} else if !errors.Is(err, ErrNotFound) {
				t.Errorf("after rollback Get err = %v, want ErrNotFound", err)
			}
		})
	}
}

func TestWithTxRollsBackOnPanic(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)

	func() {
		defer func() { _ = recover() }()
		_ = db.WithTx(ctx, func(q Querier) error {
			if err := NewSettings(q).Set(ctx, "k", "v"); err != nil {
				t.Fatal(err)
			}
			panic("oops")
		})
	}()

	if _, err := NewSettings(db).Get(ctx, "k"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get after panic err = %v, want ErrNotFound", err)
	}
	// 写锁已释放：后续写入不会卡在 busy。
	if err := NewSettings(db).Set(ctx, "k2", "v"); err != nil {
		t.Errorf("Set after panic: %v", err)
	}
}

// 单写者场景下，并发的"先读后写"事务不应出现 SQLITE_BUSY。
func TestWithTxConcurrentWritersNoBusy(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)

	const workers, rounds = 8, 25
	var wg sync.WaitGroup
	errs := make(chan error, workers*rounds)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < rounds; i++ {
				errs <- db.WithTx(ctx, func(q Querier) error {
					s := NewSettings(q)
					if _, err := s.Get(ctx, "counter"); err != nil && !errors.Is(err, ErrNotFound) {
						return err
					}
					return s.Set(ctx, "counter", "x")
				})
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent WithTx: %v", err)
		}
	}
}
