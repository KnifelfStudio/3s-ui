package store

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strconv"
	"strings"
)

// schema.sql 是最新的完整库结构，只用来建新库。
//
//go:embed schema.sql
var schemaSQL string

// upgrade/<N>.sql 把库从版本 N-1 升到 N（N 从 2 起，连续不断号）。改 schema.sql 时必须同时加一份，
// 让老库升上来之后与新建的库结构一致（TestUpgradeMatchesSchema 盯着）。目录里的 README.md 让空目录也能嵌入。
//
//go:embed upgrade
var upgradeFS embed.FS

// upgrades[i] 把库从版本 i+1 升到 i+2。
var upgrades = mustLoadUpgrades(upgradeFS)

// schemaVersion 是这个版本的面板使用的库版本，存在 SQLite 文件头的 user_version 里。
var schemaVersion = 1 + len(upgrades)

// errSchemaTooNew 表示库出自更新版本的面板（比如面板被手动换回了旧版本）：这个版本不认识它的结构，拒绝打开，免得写坏它。
var errSchemaTooNew = errors.New("database was created by a newer version of the panel")

// mustLoadUpgrades 读出 upgrade/2.sql … upgrade/N.sql；断号或读不出来时 panic（这是编译进来的文件，不会在运行时变）。
func mustLoadUpgrades(fsys fs.FS) []string {
	entries, err := fs.ReadDir(fsys, "upgrade")
	if err != nil {
		panic(err)
	}
	var scripts []string
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		name := path.Join("upgrade", strconv.Itoa(len(scripts)+2)+".sql")
		b, err := fs.ReadFile(fsys, name)
		if err != nil {
			panic(fmt.Sprintf("store: upgrade scripts must be numbered 2.sql..N.sql without gaps: %v", err))
		}
		scripts = append(scripts, string(b))
	}
	return scripts
}

// Init 让库达到 schemaVersion：新库按 schema.sql 建表；老库按顺序执行 upgrade 脚本，全部在一个事务里，
// 失败整体回滚、库保持原样。库比代码新时返回 errSchemaTooNew。
func (db *DB) Init(ctx context.Context) error {
	return db.migrate(ctx, schemaSQL, upgrades)
}

// migrate 是 Init 的实现，脚本由参数给出以便测试。
func (db *DB) migrate(ctx context.Context, schema string, scripts []string) error {
	want := 1 + len(scripts)
	return db.WithTx(ctx, func(q Querier) error {
		var cur, tables int
		if err := q.QueryRowContext(ctx, "PRAGMA user_version").Scan(&cur); err != nil {
			return fmt.Errorf("read schema version: %w", err)
		}
		if err := q.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type = 'table'").Scan(&tables); err != nil {
			return fmt.Errorf("inspect database: %w", err)
		}
		switch {
		case tables == 0:
			if _, err := q.ExecContext(ctx, schema); err != nil {
				return fmt.Errorf("create schema: %w", err)
			}
			cur = want
		case cur == 0:
			// 有版本号之前建的库，结构就是版本 1。
			cur = 1
		case cur > want:
			return fmt.Errorf("%w (database version %d, panel supports %d)", errSchemaTooNew, cur, want)
		}
		for ; cur < want; cur++ {
			if _, err := q.ExecContext(ctx, scripts[cur-1]); err != nil {
				return fmt.Errorf("upgrade database to version %d: %w", cur+1, err)
			}
		}
		// PRAGMA 不能用占位符；want 是整数，直接拼接是安全的。
		if _, err := q.ExecContext(ctx, "PRAGMA user_version = "+strconv.Itoa(want)); err != nil {
			return fmt.Errorf("write schema version: %w", err)
		}
		return nil
	})
}
