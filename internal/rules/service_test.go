package rules

import (
	"context"
	"errors"
	"slices"
	"testing"
)

// memStore 是 RowStore 的内存实现，只给本包的测试用；事务由 memTx 假装（直接调用）。
type memStore struct {
	rows   []Row
	nextID int64
}

func newMemStore(entries []Entry) *memStore {
	s := &memStore{}
	for _, e := range entries {
		s.nextID++
		s.rows = append(s.rows, Row{ID: s.nextID, Type: e.Type, Value: e.Value, Target: e.Target, Enabled: true})
	}
	return s
}

func (s *memStore) List(context.Context) ([]Row, error) { return slices.Clone(s.rows), nil }

func (s *memStore) index(id int64) int {
	return slices.IndexFunc(s.rows, func(r Row) bool { return r.ID == id })
}

func (s *memStore) Get(_ context.Context, id int64) (Row, error) {
	if i := s.index(id); i >= 0 {
		return s.rows[i], nil
	}
	return Row{}, ErrRowNotFound
}

func (s *memStore) Create(_ context.Context, r Row) (Row, error) {
	s.nextID++
	r.ID = s.nextID
	s.rows = append(s.rows, r)
	return r, nil
}

func (s *memStore) Update(_ context.Context, r Row) error {
	i := s.index(r.ID)
	if i < 0 {
		return ErrRowNotFound
	}
	s.rows[i].Target, s.rows[i].Enabled = r.Target, r.Enabled
	return nil
}

func (s *memStore) Delete(_ context.Context, id int64) error {
	i := s.index(id)
	if i < 0 {
		return ErrRowNotFound
	}
	s.rows = slices.Delete(s.rows, i, i+1)
	return nil
}

func (s *memStore) Reorder(_ context.Context, ids []int64) error {
	var out []Row
	for _, id := range ids {
		i := s.index(id)
		if i < 0 {
			return ErrRowNotFound
		}
		out = append(out, s.rows[i])
	}
	s.rows = out
	return nil
}

func (s *memStore) Replace(_ context.Context, rows []Row) error {
	s.rows = nil
	for _, r := range rows {
		s.nextID++
		r.ID = s.nextID
		s.rows = append(s.rows, r)
	}
	return nil
}

type memTx struct{ s *memStore }

func (t memTx) InTx(_ context.Context, fn func(RowStore) error) error { return fn(t.s) }

func newTestService(t *testing.T, entries []Entry) (*Service, *memStore) {
	t.Helper()
	st := newMemStore(entries)
	svc, err := NewService(ServiceConfig{Store: st, Tx: memTx{st}})
	if err != nil {
		t.Fatal(err)
	}
	return svc, st
}

func idOf(t *testing.T, st *memStore, typ, value string) int64 {
	t.Helper()
	for _, r := range st.rows {
		if r.Type == typ && r.Value == value {
			return r.ID
		}
	}
	t.Fatalf("no %s %s row", typ, value)
	return 0
}

func ids(rows []Row) []int64 {
	out := make([]int64, len(rows))
	for i, r := range rows {
		out[i] = r.ID
	}
	return out
}

func isInput(err error) bool {
	var in *InputError
	return errors.As(err, &in)
}

func TestNewServiceRequiresDeps(t *testing.T) {
	if _, err := NewService(ServiceConfig{}); err == nil {
		t.Error("NewService accepted an empty config")
	}
}

func TestAdd(t *testing.T) {
	ctx := context.Background()
	svc, st := newTestService(t, Table())

	row, err := svc.Add(ctx, "gfw")
	if err != nil {
		t.Fatal(err)
	}
	if row.Type != "RULE-SET" || row.Value != "gfw" || row.Target != Proxy || !row.Enabled {
		t.Errorf("added row = %+v", row)
	}
	rows, _ := svc.List(ctx)
	n := len(rows)
	if rows[n-1].Type != "MATCH" || rows[n-2].ID != row.ID {
		t.Errorf("gfw must sit right before MATCH, got %+v", rows[n-2:])
	}

	for _, set := range []string{"gfw", "nope", "private"} {
		before := len(st.rows)
		if _, err := svc.Add(ctx, set); !isInput(err) {
			t.Errorf("Add(%q) = %v, want an InputError", set, err)
		}
		if len(st.rows) != before {
			t.Errorf("Add(%q) changed the table", set)
		}
	}
}

func TestUpdate(t *testing.T) {
	ctx := context.Background()
	direct, off, reject, bogus := Direct, false, Reject, Target("bogus")
	svc, st := newTestService(t, Table())
	google, match := idOf(t, st, "RULE-SET", "google"), idOf(t, st, "MATCH", "")

	tests := []struct {
		name  string
		id    int64
		patch Patch
		check func(error) bool
	}{
		{"retarget and disable", google, Patch{Target: &direct, Enabled: &off}, func(err error) bool { return err == nil }},
		{"fallback may change target", match, Patch{Target: &reject}, func(err error) bool { return err == nil }},
		{"fallback cannot be disabled", match, Patch{Enabled: &off}, func(err error) bool { return errors.Is(err, ErrProtected) }},
		{"bad target", google, Patch{Target: &bogus}, isInput},
		{"missing row", 9999, Patch{Target: &direct}, func(err error) bool { return errors.Is(err, ErrRowNotFound) }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := svc.Update(ctx, tc.id, tc.patch); !tc.check(err) {
				t.Errorf("err = %v", err)
			}
		})
	}
	if r, _ := st.Get(ctx, google); r.Target != Direct || r.Enabled {
		t.Errorf("google = %+v, want direct and disabled", r)
	}
	if r, _ := st.Get(ctx, match); r.Target != Reject || !r.Enabled {
		t.Errorf("MATCH = %+v, want reject and enabled", r)
	}
}

func TestDelete(t *testing.T) {
	ctx := context.Background()
	svc, st := newTestService(t, Table())
	if err := svc.Delete(ctx, idOf(t, st, "RULE-SET", "reject")); err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete(ctx, idOf(t, st, "MATCH", "")); !errors.Is(err, ErrProtected) {
		t.Errorf("delete MATCH = %v, want ErrProtected", err)
	}
	if err := svc.Delete(ctx, 9999); !errors.Is(err, ErrRowNotFound) {
		t.Errorf("delete missing = %v, want ErrRowNotFound", err)
	}
	if len(st.rows) != len(Table())-1 {
		t.Errorf("%d rows left, want %d", len(st.rows), len(Table())-1)
	}
}

func TestReorder(t *testing.T) {
	ctx := context.Background()
	svc, st := newTestService(t, Table())
	all := ids(st.rows)
	n := len(all)
	moved := slices.Concat([]int64{all[n-2]}, all[:n-2], all[n-1:]) // 最后一个非 MATCH 行挪到最前

	t.Run("moves a row", func(t *testing.T) {
		rows, err := svc.Reorder(ctx, moved)
		if err != nil || !slices.Equal(ids(rows), moved) {
			t.Fatalf("rows = %v, err = %v", ids(rows), err)
		}
	})
	t.Run("MATCH is put back last", func(t *testing.T) {
		bad := slices.Concat(all[n-1:], all[:n-1]) // MATCH 在最前
		rows, err := svc.Reorder(ctx, bad)
		if err != nil {
			t.Fatal(err)
		}
		if rows[n-1].Type != "MATCH" {
			t.Errorf("last row = %+v", rows[n-1])
		}
	})
	cases := map[string][]int64{
		"one missing":   all[:n-1],
		"one extra":     append(slices.Clone(all), 9999),
		"one duplicate": slices.Concat(all[:n-1], all[:1]),
	}
	for name, bad := range cases {
		t.Run(name, func(t *testing.T) {
			before := ids(st.rows)
			if _, err := svc.Reorder(ctx, bad); !errors.Is(err, ErrStale) {
				t.Errorf("err = %v, want ErrStale", err)
			}
			if !slices.Equal(ids(st.rows), before) {
				t.Error("a stale reorder changed the table")
			}
		})
	}
}

func TestReset(t *testing.T) {
	ctx := context.Background()
	svc, st := newTestService(t, Table())
	off := false
	svc.Update(ctx, idOf(t, st, "RULE-SET", "google"), Patch{Enabled: &off})
	svc.Delete(ctx, idOf(t, st, "RULE-SET", "reject"))
	svc.Add(ctx, "gfw")

	rows, err := svc.Reset(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := Table()
	if len(rows) != len(want) {
		t.Fatalf("%d rows, want %d", len(rows), len(want))
	}
	for i, r := range rows {
		if r.Entry() != want[i] || !r.Enabled {
			t.Errorf("row %d = %+v, want %+v enabled", i, r, want[i])
		}
	}
}

func TestTable(t *testing.T) {
	ctx := context.Background()
	rs := func(v string, t Target) Entry { return Entry{Type: "RULE-SET", Value: v, Target: t} }
	match := func(t Target) Entry { return Entry{Type: "MATCH", Target: t} }
	tests := []struct {
		name    string
		entries []Entry
		off     []string // 要关掉的规则集名；"MATCH" 表示兜底（手工改库）
		want    []Entry
	}{
		{"default table", Table(), nil, Table()},
		{"disabled row is skipped", []Entry{rs("a", Direct), rs("b", Proxy), match(Proxy)}, []string{"a"}, []Entry{rs("b", Proxy), match(Proxy)}},
		{"disabled MATCH still applies", []Entry{rs("a", Direct), match(Direct)}, []string{"MATCH"}, []Entry{rs("a", Direct), match(Direct)}},
		{"missing MATCH falls back to proxy", []Entry{rs("a", Direct)}, nil, []Entry{rs("a", Direct), match(Proxy)}},
		{"MATCH in the middle moves last", []Entry{rs("a", Direct), match(Reject), rs("b", Proxy)}, nil, []Entry{rs("a", Direct), rs("b", Proxy), match(Reject)}},
		{"only MATCH", []Entry{match(Direct)}, nil, []Entry{match(Direct)}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc, st := newTestService(t, tc.entries)
			for i := range st.rows {
				if slices.Contains(tc.off, st.rows[i].Value) || (slices.Contains(tc.off, "MATCH") && st.rows[i].Type == "MATCH") {
					st.rows[i].Enabled = false
				}
			}
			got, err := svc.Table(ctx)
			if err != nil || !slices.Equal(got, tc.want) {
				t.Errorf("Table = %v, %v\nwant %v", got, err, tc.want)
			}
		})
	}
}

func TestRuleSets(t *testing.T) {
	ctx := context.Background()
	svc, st := newTestService(t, Table())
	has := func(name string) bool {
		sets, err := svc.RuleSets(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return slices.Contains(sets, Set{Loyalsoldier, name})
	}
	if has("gfw") || !has("google") {
		t.Fatal("default table: want google and not gfw")
	}
	row, _ := svc.Add(ctx, "gfw")
	if !has("gfw") {
		t.Error("gfw missing after Add")
	}
	off := false
	svc.Update(ctx, row.ID, Patch{Enabled: &off})
	svc.Update(ctx, idOf(t, st, "RULE-SET", "google"), Patch{Enabled: &off})
	if has("gfw") || has("google") {
		t.Error("disabled rule sets are still listed")
	}
}

func TestChanged(t *testing.T) {
	ctx := context.Background()
	svc, st := newTestService(t, Table())
	signalled := func() bool {
		select {
		case <-svc.Changed():
			return true
		default:
			return false
		}
	}
	off := false
	reject := idOf(t, st, "RULE-SET", "reject")
	writes := map[string]func() error{
		"Add":     func() error { _, err := svc.Add(ctx, "gfw"); return err },
		"Update":  func() error { _, err := svc.Update(ctx, reject, Patch{Enabled: &off}); return err },
		"Reorder": func() error { _, err := svc.Reorder(ctx, ids(st.rows)); return err },
		"Delete":  func() error { return svc.Delete(ctx, reject) },
		"Reset":   func() error { _, err := svc.Reset(ctx); return err },
	}
	for _, name := range []string{"Add", "Update", "Reorder", "Delete", "Reset"} {
		if err := writes[name](); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !signalled() {
			t.Errorf("%s sent no signal", name)
		}
	}
	if _, err := svc.Add(ctx, "nope"); err == nil || signalled() {
		t.Error("a failed write must not signal")
	}
	svc.Add(ctx, "gfw")
	svc.Delete(ctx, idOf(t, st, "RULE-SET", "gfw"))
	if !signalled() || signalled() {
		t.Error("two writes should leave exactly one pending signal")
	}
}
