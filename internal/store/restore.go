package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/KnifelfStudio/cantabox/internal/backup"
)

var _ backup.Database = (*DB)(nil)

// Snapshot 用 VACUUM INTO 把数据库的一致快照写到 path（必须不存在）。它在一个读事务里完成：不挡写入，
// 不会拷到写了一半的页，WAL 里已提交的内容一并包含；结果是一个独立的库文件，没有 -wal。
func (db *DB) Snapshot(ctx context.Context, path string) error {
	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", path); err != nil {
		return fmt.Errorf("snapshot database: %w", err)
	}
	return nil
}

// OpenRestore 打开待恢复的数据库 path（导入时暂存的那一份），确认它是面板的库（SQLite 文件完好、带面板自己的表），
// 并把它升到当前库版本：之后的 PrepareRestore 与读设置都只需认识当前的结构。改的是暂存的那一份，不影响正在用的库。
// 不能用时返回 *backup.InvalidError，库出自更新的面板时返回包着 backup.ErrTooNew 的错误。
func OpenRestore(ctx context.Context, path string) (*DB, error) {
	db, err := Open(ctx, path)
	if err != nil {
		// 不是 SQLite 文件时，DSN 里的 pragma 在建连接时就会失败。
		return nil, &backup.InvalidError{Msg: "panel.db is not a SQLite database"}
	}
	if err := db.checkRestore(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := db.Init(ctx); err != nil {
		_ = db.Close()
		if errors.Is(err, errSchemaTooNew) {
			return nil, fmt.Errorf("%w: %w", backup.ErrTooNew, err)
		}
		return nil, fmt.Errorf("upgrade restored database: %w", err)
	}
	return db, nil
}

func (db *DB) checkRestore(ctx context.Context) error {
	var res string
	if err := db.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&res); err != nil || res != "ok" {
		return &backup.InvalidError{Msg: "panel.db is damaged or not a SQLite database"}
	}
	var n int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'settings'").Scan(&n); err != nil || n == 0 {
		return &backup.InvalidError{Msg: "panel.db is not a cantabox database"}
	}
	return nil
}

// PrepareRestore 把 OpenRestore 打开的库改成适合在这里启动的样子（见 backup.Preparer）：清掉全部登录会话，
// 证书记录里位于 certsFrom 之下的文件路径改到 certsTo 之下。返回管理员用户名；没有管理员说明这不是一个用过的面板库。
func (db *DB) PrepareRestore(ctx context.Context, certsFrom, certsTo string) (string, error) {
	var username string
	err := db.WithTx(ctx, func(q Querier) error {
		err := q.QueryRowContext(ctx, "SELECT username FROM admin WHERE id = 1").Scan(&username)
		if errors.Is(err, sql.ErrNoRows) {
			return &backup.InvalidError{Msg: "panel.db has no administrator"}
		}
		if err != nil {
			return &backup.InvalidError{Msg: "panel.db is not a cantabox database"}
		}
		if _, err := q.ExecContext(ctx, "DELETE FROM sessions"); err != nil {
			return fmt.Errorf("clear sessions: %w", err)
		}
		if certsFrom == certsTo {
			return nil
		}
		// 带上分隔符比较前缀，/data/certs 不会误伤 /data/certs2。length 与 substr 都按字符计，两边一致。
		from, to := certsFrom+string(filepath.Separator), certsTo+string(filepath.Separator)
		_, err = q.ExecContext(ctx, `UPDATE certs SET
			cert_file = CASE WHEN substr(cert_file, 1, length(?1)) = ?1 THEN ?2 || substr(cert_file, length(?1) + 1) ELSE cert_file END,
			key_file  = CASE WHEN substr(key_file, 1, length(?1)) = ?1 THEN ?2 || substr(key_file, length(?1) + 1) ELSE key_file END`, from, to)
		if err != nil {
			return fmt.Errorf("relocate certificate paths: %w", err)
		}
		return nil
	})
	return username, err
}
