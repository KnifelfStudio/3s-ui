package store

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/rules"
)

// 默认行用 SQL 灌进库（schema.sql 与 upgrade/2.sql 各一份），内容必须等于 rules.Table()：
// "恢复默认"用 Table()，新库与升级后的库用 SQL，两边不一致用户就会看到两张不同的"默认表"。
// 升级的两种起点都要覆盖：v1.0.1 的库（没有 sub_rules）与之后直接建的版本 1 库（已有，不能被重复灌入或覆盖）。
func TestSubRulesSeedMatchesTable(t *testing.T) {
	ctx := context.Background()
	fresh := openTemp(t)
	if err := fresh.Init(ctx); err != nil {
		t.Fatal(err)
	}
	v101 := openTemp(t)
	if _, err := v101.ExecContext(ctx, schemaV1SQL); err != nil {
		t.Fatal(err)
	}
	if err := v101.Init(ctx); err != nil {
		t.Fatal(err)
	}
	// 版本 1 的新结构：把新库的版本号退回 1，再升一次。
	v1new := openTemp(t)
	if err := v1new.Init(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := v1new.ExecContext(ctx, "DELETE FROM sub_rules WHERE type = 'GEOIP'; PRAGMA user_version = 1"); err != nil {
		t.Fatal(err)
	}
	if err := v1new.Init(ctx); err != nil {
		t.Fatal(err)
	}
	for name, db := range map[string]*DB{"fresh": fresh, "v1.0.1": v101} {
		t.Run(name, func(t *testing.T) {
			rows, err := NewSubRules(db).List(ctx)
			if err != nil {
				t.Fatal(err)
			}
			want := rules.Table()
			if len(rows) != len(want) {
				t.Fatalf("%d rows, want %d", len(rows), len(want))
			}
			for i, r := range rows {
				if r.Entry() != want[i] || !r.Enabled {
					t.Errorf("row %d = %+v, want %+v enabled", i, r, want[i])
				}
			}
		})
	}
	// 已有 sub_rules 的库升级时保持管理员改过的内容，不补默认行。
	rows, err := NewSubRules(v1new).List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != len(rules.Table())-2 {
		t.Errorf("upgrade of a v1 database with sub_rules changed it: %d rows", len(rows))
	}
}

// v1.0.1 的库里「面板对外地址」等旧键升级后迁成面板基础域名，旧键清掉；已经没有旧键的库不受影响。
func TestUpgradeMigratesPanelSettings(t *testing.T) {
	ctx := context.Background()
	db := openTemp(t)
	if _, err := db.ExecContext(ctx, schemaV1SQL); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES
		('panel.public_url', 'https://Panel.Example.com:9527'), ('core.binary_path', '/opt/sing-box'), ('panel.https_cert', '1')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Init(ctx); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	rows, err := db.QueryContext(ctx, "SELECT key, value FROM settings")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			t.Fatal(err)
		}
		got[k] = v
	}
	if got["panel.domain"] != "panel.example.com" {
		t.Errorf("panel.domain = %q, want panel.example.com", got["panel.domain"])
	}
	for _, k := range []string{"panel.public_url", "core.binary_path", "panel.https_cert"} {
		if _, ok := got[k]; ok {
			t.Errorf("old key %s survived the upgrade", k)
		}
	}
}

func TestSubRulesCRUD(t *testing.T) {
	ctx := context.Background()
	db := openTemp(t)
	if err := db.Init(ctx); err != nil {
		t.Fatal(err)
	}
	s := NewSubRules(db)

	created, err := s.Create(ctx, rules.Row{Type: "RULE-SET", Value: "gfw", Target: rules.Proxy, Enabled: true})
	if err != nil || created.ID == 0 {
		t.Fatalf("Create = %+v, %v", created, err)
	}
	rows, _ := s.List(ctx)
	if last := rows[len(rows)-1]; last.ID != created.ID {
		t.Errorf("Create must write last, last row = %+v", last)
	}
	if _, err := s.Create(ctx, rules.Row{Type: "RULE-SET", Value: "gfw", Target: rules.Direct, Enabled: true}); err == nil {
		t.Error("a duplicate (type, value) was accepted")
	}

	if err := s.Update(ctx, rules.Row{ID: created.ID, Target: rules.Reject, Enabled: false}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Get(ctx, created.ID); err != nil || got.Target != rules.Reject || got.Enabled || got.Value != "gfw" {
		t.Errorf("Get after Update = %+v, %v", got, err)
	}

	ids := make([]int64, 0, len(rows)+1)
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	slices.Reverse(ids)
	if err := s.Reorder(ctx, ids); err != nil {
		t.Fatal(err)
	}
	if after, _ := s.List(ctx); after[0].ID != ids[0] || after[len(after)-1].ID != ids[len(ids)-1] {
		t.Errorf("Reorder did not apply: %+v", after)
	}
	if err := s.Reorder(ctx, []int64{ids[0], 99999}); !errors.Is(err, rules.ErrRowNotFound) {
		t.Errorf("Reorder with a missing id = %v, want ErrRowNotFound", err)
	}

	if err := s.Delete(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"Get":    func() error { _, err := s.Get(ctx, created.ID); return err }(),
		"Update": s.Update(ctx, rules.Row{ID: created.ID}),
		"Delete": s.Delete(ctx, created.ID),
	} {
		if !errors.Is(err, rules.ErrRowNotFound) {
			t.Errorf("%s of a missing row = %v, want ErrRowNotFound", name, err)
		}
	}

	replacement := []rules.Row{{Type: "RULE-SET", Value: "google", Target: rules.Proxy, Enabled: true}, {Type: "MATCH", Target: rules.Direct, Enabled: true}}
	if err := s.Replace(ctx, replacement); err != nil {
		t.Fatal(err)
	}
	got, _ := s.List(ctx)
	if len(got) != 2 || got[0].Value != "google" || got[1].Type != "MATCH" || got[1].Target != rules.Direct {
		t.Errorf("Replace = %+v", got)
	}
}
