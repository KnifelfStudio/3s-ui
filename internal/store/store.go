// Package store 负责 SQLite 访问与建表（表结构见 schema.sql）。每个模块的 repository 放在各自的文件里，
// 通过 Querier 同时支持"直接用连接池"和"在事务内"两种用法。
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"

	_ "modernc.org/sqlite" // 纯 Go 驱动，免 cgo
)

// ErrNotFound 表示按键或 ID 查不到记录。各 repository 共用，调用方用 errors.Is 判断。
var ErrNotFound = errors.New("not found")

// Querier 是 *DB 与事务共同满足的最小查询接口。repository 依赖它而不是具体类型，
// 这样 service 可以在自己开的事务里构造 repository，并读到尚未提交的改动
// （core.Builder 要在"同一事务"里生成候选配置，依赖这一点）。
type Querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// DB 是面板的数据库句柄，内嵌 *sql.DB 因此本身就是 Querier。
type DB struct {
	*sql.DB
}

// Open 打开（不存在则创建）path 处的 SQLite 数据库，但不建表（见 Init）。
func Open(ctx context.Context, path string) (*DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve db path: %w", err)
	}

	// pragma 写在 DSN 里，连接池新建的每条连接都会执行；用 db.Exec("PRAGMA ...")
	// 只会作用于池里的某一条连接。
	q := url.Values{}
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "journal_mode(WAL)")
	// 写锁被占用时等待而不是立刻返回 SQLITE_BUSY。
	q.Add("_pragma", "busy_timeout(5000)")
	// 事务一开始就拿写锁。默认的 deferred 事务"先读后写"时，若期间有别的写入，
	// 升级写锁会直接 SQLITE_BUSY 且不受 busy_timeout 约束；面板是单管理员、写入量很小，
	// 让所有事务串行化的代价可以忽略。
	q.Set("_txlock", "immediate")
	dsn := (&url.URL{Scheme: "file", Path: abs, RawQuery: q.Encode()}).String()

	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open db: %w", err)
	}
	if err := sqlDB.PingContext(ctx); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("open db %s: %w", abs, err)
	}
	return &DB{DB: sqlDB}, nil
}

// WithTx 在一个事务里执行 fn：fn 返回 nil 则提交，返回错误或 panic 则回滚。
// fn 内部必须只通过传入的 Querier 访问数据库，不要再用 db 本身，否则读不到未提交的改动，
// 写入还会因为写锁被事务占着而等到超时。不支持嵌套。
func (db *DB) WithTx(ctx context.Context, fn func(Querier) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }() // 提交之后是空操作；同时覆盖 panic

	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}
	return nil
}
