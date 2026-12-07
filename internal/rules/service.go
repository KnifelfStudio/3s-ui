package rules

import (
	"context"
	"errors"
	"fmt"
	"slices"
)

// Service 管理订阅的分流表：校验、增删改、重排、恢复默认，并把启用的行给渲染器（Table）与规则集更新器（RuleSets）。
// 不变量：兜底（MATCH）是表的最后一行、不能关、不能删。写入经 Service 才保证它；手工改库弄丢了它，
// 读的一侧（Table）照样补上，订阅不会因此失效。
type Service struct {
	store   RowStore
	tx      TxRunner
	changed chan struct{}
}

// ServiceConfig 的两项都必填。
type ServiceConfig struct {
	Store RowStore
	Tx    TxRunner
}

func NewService(cfg ServiceConfig) (*Service, error) {
	if cfg.Store == nil || cfg.Tx == nil {
		return nil, errors.New("rules service: Store and Tx are required")
	}
	return &Service{store: cfg.Store, tx: cfg.Tx, changed: make(chan struct{}, 1)}, nil
}

// Changed 在表被改动后给出一个信号（连续的改动合并成一个，不会阻塞写入），规则集更新器据此立即检查要下载的集合。
func (s *Service) Changed() <-chan struct{} { return s.changed }

func (s *Service) notify() {
	select {
	case s.changed <- struct{}{}:
	default:
	}
}

// write 在事务里运行 fn，成功后通知。
func (s *Service) write(ctx context.Context, fn func(RowStore) error) error {
	if err := s.tx.InTx(ctx, fn); err != nil {
		return err
	}
	s.notify()
	return nil
}

func (s *Service) List(ctx context.Context) ([]Row, error) {
	rows, err := s.store.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("list subscription rules: %w", err)
	}
	return rows, nil
}

// Add 把目录里的规则集加到兜底之前，去向取目录的默认值。
func (s *Service) Add(ctx context.Context, set string) (Row, error) {
	item, ok := findCatalog(set)
	if !ok {
		return Row{}, &InputError{Msg: fmt.Sprintf("unknown rule set %q", set)}
	}
	var out Row
	err := s.write(ctx, func(st RowStore) error {
		rows, err := st.List(ctx)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(rows, func(r Row) bool { return r.Type == "RULE-SET" && r.Value == set }) {
			return &InputError{Msg: fmt.Sprintf("rule set %q is already in the list", set)}
		}
		out, err = st.Create(ctx, Row{Type: "RULE-SET", Value: set, Target: item.Target, Enabled: true})
		if err != nil {
			return err
		}
		// Create 写在最后，也就是兜底之后：整体重排，把兜底放回最后。
		return st.Reorder(ctx, matchLast(append(rows, out)))
	})
	return out, err
}

// Update 改一行的去向与启停。兜底只能改去向。
func (s *Service) Update(ctx context.Context, id int64, p Patch) (Row, error) {
	if p.Target != nil && !validTarget(*p.Target) {
		return Row{}, &InputError{Msg: fmt.Sprintf("unknown target %q", *p.Target)}
	}
	var out Row
	err := s.write(ctx, func(st RowStore) error {
		r, err := st.Get(ctx, id)
		if err != nil {
			return err
		}
		if p.Enabled != nil && !*p.Enabled && r.Type == "MATCH" {
			return ErrProtected
		}
		if p.Target != nil {
			r.Target = *p.Target
		}
		if p.Enabled != nil {
			r.Enabled = *p.Enabled
		}
		out = r
		return st.Update(ctx, r)
	})
	return out, err
}

func (s *Service) Delete(ctx context.Context, id int64) error {
	return s.write(ctx, func(st RowStore) error {
		r, err := st.Get(ctx, id)
		if err != nil {
			return err
		}
		if r.Type == "MATCH" {
			return ErrProtected
		}
		return st.Delete(ctx, id)
	})
}

// Reorder 按 ids 重排。ids 必须恰好是现在所有行的 id（顺序随意），否则 ErrStale；
// 兜底不管放在哪里，都被放回最后：客户端不用也不该决定它的位置。
func (s *Service) Reorder(ctx context.Context, ids []int64) ([]Row, error) {
	var out []Row
	err := s.write(ctx, func(st RowStore) error {
		rows, err := st.List(ctx)
		if err != nil {
			return err
		}
		if !sameIDs(rows, ids) {
			return ErrStale
		}
		byID := make(map[int64]Row, len(rows))
		for _, r := range rows {
			byID[r.ID] = r
		}
		ordered := make([]Row, len(ids))
		for i, id := range ids {
			ordered[i] = byID[id]
		}
		if err := st.Reorder(ctx, matchLast(ordered)); err != nil {
			return err
		}
		out, err = st.List(ctx)
		return err
	})
	return out, err
}

// Reset 把表恢复成默认表（Table()），自定义规则不受影响。
func (s *Service) Reset(ctx context.Context) ([]Row, error) {
	var out []Row
	err := s.write(ctx, func(st RowStore) error {
		def := Table()
		rows := make([]Row, len(def))
		for i, e := range def {
			rows[i] = Row{Type: e.Type, Value: e.Value, Target: e.Target, Enabled: true}
		}
		if err := st.Replace(ctx, rows); err != nil {
			return err
		}
		var err error
		out, err = st.List(ctx)
		return err
	})
	return out, err
}

// Table 是渲染订阅用的分流表：启用的行，兜底恒在最后。兜底行即使被手工改库关掉或挪走也照样生效，
// 缺失时补一条走代理的兜底（只读，不写库）。
func (s *Service) Table(ctx context.Context) ([]Entry, error) {
	rows, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(rows)+1)
	match := Entry{Type: "MATCH", Target: Proxy}
	seenMatch := false
	for _, r := range rows {
		switch {
		case r.Type == "MATCH":
			if !seenMatch {
				match, seenMatch = r.Entry(), true
			}
		case r.Enabled:
			out = append(out, r.Entry())
		}
	}
	return append(out, match), nil
}

// RuleSets 是启用的行引用的规则集，规则集更新器据此决定下载哪些。
func (s *Service) RuleSets(ctx context.Context) ([]Set, error) {
	table, err := s.Table(ctx)
	if err != nil {
		return nil, err
	}
	return SetsOf(table), nil
}

func validTarget(t Target) bool { return t == Proxy || t == Direct || t == Reject }

func findCatalog(name string) (CatalogItem, bool) {
	i := slices.IndexFunc(catalog, func(c CatalogItem) bool { return c.Name == name })
	if i < 0 {
		return CatalogItem{}, false
	}
	return catalog[i], true
}

// sameIDs 报告 ids 是否恰好是 rows 的 id 集合（无多无少无重复）。
func sameIDs(rows []Row, ids []int64) bool {
	if len(rows) != len(ids) {
		return false
	}
	have := make(map[int64]bool, len(rows))
	for _, r := range rows {
		have[r.ID] = true
	}
	for _, id := range ids {
		if !have[id] {
			return false
		}
		delete(have, id) // 重复的 id 第二次就找不到了
	}
	return true
}

// matchLast 取 rows 的 id，把兜底挪到最后，其余保持顺序。
func matchLast(rows []Row) []int64 {
	ids := make([]int64, 0, len(rows))
	var match []int64
	for _, r := range rows {
		if r.Type == "MATCH" {
			match = append(match, r.ID)
		} else {
			ids = append(ids, r.ID)
		}
	}
	return append(ids, match...)
}
