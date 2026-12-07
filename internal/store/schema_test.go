package store

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
)

//go:embed testdata/schema_v1.sql
var schemaV1SQL string

func userVersion(t *testing.T, db *DB) int {
	t.Helper()
	var v int
	if err := db.QueryRowContext(context.Background(), "PRAGMA user_version").Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func openTemp(t *testing.T) *DB {
	t.Helper()
	db, err := Open(context.Background(), filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestMigrate(t *testing.T) {
	ctx := context.Background()
	const schema = "CREATE TABLE t (a INTEGER);"
	scripts := []string{
		"ALTER TABLE t ADD COLUMN b INTEGER;",                     // 1 -> 2
		"ALTER TABLE t ADD COLUMN c INTEGER; UPDATE t SET c = b;", // 2 -> 3
	}
	tests := []struct {
		name    string
		setup   string // 在空库上执行，再按需设 user_version
		version int
		scripts []string
		wantErr error
		wantCol []string // t 的列
	}{
		{"fresh database uses the schema", "", 0, scripts, nil, []string{"a"}},
		{"pre-versioning database counts as version 1", schema, 0, scripts, nil, []string{"a", "b", "c"}},
		{"runs only the missing scripts", "CREATE TABLE t (a INTEGER, b INTEGER);", 2, scripts, nil, []string{"a", "b", "c"}},
		{"current database is left alone", schema, 3, scripts, nil, []string{"a"}},
		{"newer database is refused", schema, 4, scripts, errSchemaTooNew, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := openTemp(t)
			if tt.setup != "" {
				if _, err := db.ExecContext(ctx, tt.setup); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := db.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", tt.version)); err != nil {
				t.Fatal(err)
			}
			err := db.migrate(ctx, schema, tt.scripts)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("migrate = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr != nil {
				if v := userVersion(t, db); v != tt.version {
					t.Errorf("user_version = %d after a refused migrate, want it untouched (%d)", v, tt.version)
				}
				return
			}
			if v := userVersion(t, db); v != 1+len(tt.scripts) {
				t.Errorf("user_version = %d, want %d", v, 1+len(tt.scripts))
			}
			if got := columns(t, db, "t"); !reflect.DeepEqual(got, tt.wantCol) {
				t.Errorf("columns = %v, want %v", got, tt.wantCol)
			}
		})
	}
}

// 一个脚本失败时整个升级回滚：前面已经跑过的脚本与版本号都不留下。
func TestMigrateRollsBack(t *testing.T) {
	ctx := context.Background()
	db := openTemp(t)
	if _, err := db.ExecContext(ctx, "CREATE TABLE t (a INTEGER)"); err != nil {
		t.Fatal(err)
	}
	err := db.migrate(ctx, "", []string{"ALTER TABLE t ADD COLUMN b INTEGER;", "THIS IS NOT SQL;"})
	if err == nil {
		t.Fatal("migrate with a broken script succeeded")
	}
	if got := columns(t, db, "t"); !reflect.DeepEqual(got, []string{"a"}) {
		t.Errorf("columns = %v after a failed upgrade, want [a]", got)
	}
	if v := userVersion(t, db); v != 0 {
		t.Errorf("user_version = %d after a failed upgrade, want 0", v)
	}
}

// 从版本 1 跑完全部升级脚本得到的库，结构必须与按最新 schema.sql 新建的一样：改了 schema.sql 却忘了写升级脚本时这里失败。
func TestUpgradeMatchesSchema(t *testing.T) {
	ctx := context.Background()
	fresh := openTemp(t)
	if err := fresh.Init(ctx); err != nil {
		t.Fatal(err)
	}
	old := openTemp(t)
	if _, err := old.ExecContext(ctx, schemaV1SQL); err != nil {
		t.Fatal(err)
	}
	if err := old.Init(ctx); err != nil {
		t.Fatal(err)
	}
	if a, b := userVersion(t, fresh), userVersion(t, old); a != schemaVersion || b != schemaVersion {
		t.Fatalf("versions = %d (fresh), %d (upgraded), want %d", a, b, schemaVersion)
	}
	a, b := structure(t, fresh), structure(t, old)
	for i := 0; i < max(len(a), len(b)); i++ {
		var x, y string
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			t.Fatalf("upgraded database differs from a fresh one, add an upgrade script for the schema.sql change\nfresh:    %s\nupgraded: %s", x, y)
		}
	}
}

// 2.sql：旧的面板对外地址、面板 HTTPS 的证书选择变成面板基础域名，已不是设置项的几项被清掉；其余设置原样保留。
func TestUpgrade2MigratesPanelAddressSettings(t *testing.T) {
	tests := []struct {
		name  string
		old   map[string]string
		certs []string // 先建的证书域名（id 从 1 起）
		want  string   // 升级后的 panel.domain，空表示没有这一项
	}{
		{"public url loses scheme and port", map[string]string{"panel.public_url": "https://Panel.Example.com:8443"}, nil, "panel.example.com"},
		{"public url without a port", map[string]string{"panel.public_url": "http://panel.example.com"}, nil, "panel.example.com"},
		{"ipv6 public url", map[string]string{"panel.public_url": "https://[2001:db8::1]:8443"}, nil, "2001:db8::1"},
		{"public url wins over the https certificate", map[string]string{"panel.public_url": "https://a.example.com", "panel.https_cert": "1"}, []string{"b.example.com"}, "a.example.com"},
		{"https certificate's domain when there is no public url", map[string]string{"panel.https_cert": "1"}, []string{"b.example.com"}, "b.example.com"},
		{"a wildcard certificate is not a domain to visit", map[string]string{"panel.https_cert": "1"}, []string{"*.example.com"}, ""},
		{"nothing to migrate", nil, nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			db := openTemp(t)
			if _, err := db.ExecContext(ctx, schemaV1SQL); err != nil {
				t.Fatal(err)
			}
			for _, d := range tt.certs {
				if _, err := db.ExecContext(ctx, "INSERT INTO certs (domain, names, status, created_at) VALUES (?, ?, 'issued', 1)", d, d); err != nil {
					t.Fatal(err)
				}
			}
			kv := NewSettings(db)
			for k, v := range tt.old {
				if err := kv.Set(ctx, k, v); err != nil {
					t.Fatal(err)
				}
			}
			// 不再是设置项的几项，和一项原样保留的。
			for _, k := range []string{"panel.proxy_protocol", "core.binary_path", "panel.https_port", "node.address"} {
				if err := kv.Set(ctx, k, "x"); err != nil {
					t.Fatal(err)
				}
			}
			if err := db.Init(ctx); err != nil {
				t.Fatal(err)
			}
			got, err := kv.Get(ctx, "panel.domain")
			if tt.want == "" && !errors.Is(err, ErrNotFound) || tt.want != "" && (err != nil || got != tt.want) {
				t.Errorf("panel.domain = %q, %v; want %q", got, err, tt.want)
			}
			for _, k := range []string{"panel.public_url", "panel.https_cert", "panel.https_port", "panel.proxy_protocol", "core.binary_path"} {
				if _, err := kv.Get(ctx, k); !errors.Is(err, ErrNotFound) {
					t.Errorf("%s survived the upgrade: %v", k, err)
				}
			}
			if v, err := kv.Get(ctx, "node.address"); err != nil || v != "x" {
				t.Errorf("node.address = %q, %v; want it kept", v, err)
			}
		})
	}
}

func columns(t *testing.T, db *DB, table string) []string {
	t.Helper()
	rows, err := db.QueryContext(context.Background(), "SELECT name FROM pragma_table_info(?)", table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var cols []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			t.Fatal(err)
		}
		cols = append(cols, c)
	}
	return cols
}

// structure 把库结构摊平成可比较的字符串：每张表的列（名称、类型、非空、缺省值、主键）、外键、索引与它们的列，
// 外加 STRICT 等表选项。不比 CREATE 语句原文：ALTER TABLE 改过的表，原文的写法与注释必然不同。
func structure(t *testing.T, db *DB) []string {
	t.Helper()
	ctx := context.Background()
	query := func(q string, args ...any) []string {
		rows, err := db.QueryContext(ctx, q, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		cols, _ := rows.Columns()
		var out []string
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			out = append(out, fmt.Sprint(vals))
		}
		return out
	}
	var out []string
	for _, tbl := range query("SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name") {
		out = append(out, "table "+tbl)
		out = append(out, query("SELECT type, ncol, wr, strict FROM pragma_table_list WHERE name = ?", tbl)...)
		out = append(out, query("SELECT name, type, \"notnull\", dflt_value, pk FROM pragma_table_xinfo(?) ORDER BY name", tbl)...)
		out = append(out, query("SELECT \"table\", \"from\", \"to\", on_update, on_delete FROM pragma_foreign_key_list(?) ORDER BY \"from\"", tbl)...)
		for _, idx := range query("SELECT name || ' ' || \"unique\" || ' ' || partial FROM pragma_index_list(?) ORDER BY name", tbl) {
			out = append(out, "index "+idx)
		}
	}
	for _, idx := range query("SELECT name FROM sqlite_master WHERE type = 'index' ORDER BY name") {
		out = append(out, query("SELECT ? || ' ' || coalesce(name, '<expr>') FROM pragma_index_info(?) ORDER BY seqno", idx, idx)...)
	}
	out = append(out, query("SELECT type || ' ' || name || ' ' || tbl_name FROM sqlite_master WHERE type IN ('trigger', 'view') ORDER BY name")...)
	return out
}

// 备份的快照（VACUUM INTO）要带着库版本，导入时才认得出它出自哪个版本。
func TestSnapshotKeepsVersion(t *testing.T) {
	ctx := context.Background()
	db := openTemp(t)
	if err := db.Init(ctx); err != nil {
		t.Fatal(err)
	}
	snap := filepath.Join(t.TempDir(), "snap.db")
	if err := db.Snapshot(ctx, snap); err != nil {
		t.Fatal(err)
	}
	copyDB, err := Open(ctx, snap)
	if err != nil {
		t.Fatal(err)
	}
	defer copyDB.Close()
	if v := userVersion(t, copyDB); v != schemaVersion {
		t.Errorf("snapshot user_version = %d, want %d", v, schemaVersion)
	}
}
