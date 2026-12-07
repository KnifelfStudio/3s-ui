package store

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/knifelf/3s-ui/internal/rules"
)

// 默认行用 SQL 灌进库（schema.sql 与 upgrade/3.sql 各一份），内容必须等于 rules.Table()：
// "恢复默认"用 Table()，新库与升级后的库用 SQL，两边不一致用户就会看到两张不同的"默认表"。
func TestSubRulesSeedMatchesTable(t *testing.T) {
	ctx := context.Background()
	fresh := openTemp(t)
	if err := fresh.Init(ctx); err != nil {
		t.Fatal(err)
	}
	upgraded := openTemp(t)
	if _, err := upgraded.ExecContext(ctx, schemaV1SQL); err != nil {
		t.Fatal(err)
	}
	if err := upgraded.Init(ctx); err != nil {
		t.Fatal(err)
	}
	for name, db := range map[string]*DB{"fresh": fresh, "upgraded": upgraded} {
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
