package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/KnifelfStudio/cantabox/internal/rules"
)

var _ rules.RowStore = (*SubRules)(nil)

// SubRules 是 sub_rules 表（订阅分流表）的 repository，实现 rules.RowStore。
type SubRules struct {
	q Querier
}

func NewSubRules(q Querier) *SubRules { return &SubRules{q: q} }

const subRuleColumns = "id, type, value, target, enabled"

func scanSubRule(row interface{ Scan(...any) error }) (rules.Row, error) {
	var (
		r       rules.Row
		enabled int64
	)
	if err := row.Scan(&r.ID, &r.Type, &r.Value, &r.Target, &enabled); err != nil {
		return rules.Row{}, err
	}
	r.Enabled = enabled == 1
	return r, nil
}

// List 按顺序返回全部行（position 相同的按 id，只有直接改库才会出现）。
func (s *SubRules) List(ctx context.Context) ([]rules.Row, error) {
	rows, err := s.q.QueryContext(ctx, "SELECT "+subRuleColumns+" FROM sub_rules ORDER BY position, id")
	if err != nil {
		return nil, fmt.Errorf("list subscription rules: %w", err)
	}
	defer rows.Close()
	var out []rules.Row
	for rows.Next() {
		r, err := scanSubRule(rows)
		if err != nil {
			return nil, fmt.Errorf("scan subscription rule: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list subscription rules: %w", err)
	}
	return out, nil
}

// Get 返回一行；不存在时返回 rules.ErrRowNotFound。
func (s *SubRules) Get(ctx context.Context, id int64) (rules.Row, error) {
	r, err := scanSubRule(s.q.QueryRowContext(ctx, "SELECT "+subRuleColumns+" FROM sub_rules WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return rules.Row{}, rules.ErrRowNotFound
	}
	if err != nil {
		return rules.Row{}, fmt.Errorf("get subscription rule: %w", err)
	}
	return r, nil
}

// Create 把 r 写在最后（忽略其 ID），返回带上自增 ID 的行；(type, value) 重复时报错。
func (s *SubRules) Create(ctx context.Context, r rules.Row) (rules.Row, error) {
	res, err := s.q.ExecContext(ctx,
		"INSERT INTO sub_rules (position, type, value, target, enabled) VALUES ((SELECT COALESCE(MAX(position), 0) + 1 FROM sub_rules), ?, ?, ?, ?)",
		r.Type, r.Value, r.Target, r.Enabled)
	if err != nil {
		return rules.Row{}, fmt.Errorf("create subscription rule: %w", err)
	}
	if r.ID, err = res.LastInsertId(); err != nil {
		return rules.Row{}, fmt.Errorf("create subscription rule: %w", err)
	}
	return r, nil
}

// Update 改 r.ID 对应行的去向与启停（类型、值与顺序不变）；不存在时返回 rules.ErrRowNotFound。
func (s *SubRules) Update(ctx context.Context, r rules.Row) error {
	res, err := s.q.ExecContext(ctx, "UPDATE sub_rules SET target = ?, enabled = ? WHERE id = ?", r.Target, r.Enabled, r.ID)
	if err != nil {
		return fmt.Errorf("update subscription rule: %w", err)
	}
	return expectOneRow(res, "update subscription rule", rules.ErrRowNotFound)
}

func (s *SubRules) Delete(ctx context.Context, id int64) error {
	res, err := s.q.ExecContext(ctx, "DELETE FROM sub_rules WHERE id = ?", id)
	if err != nil {
		return fmt.Errorf("delete subscription rule: %w", err)
	}
	return expectOneRow(res, "delete subscription rule", rules.ErrRowNotFound)
}

// Reorder 把 ids 依次排在 1、2、3……；要在事务里调用，否则中途失败会留下一半的顺序。
func (s *SubRules) Reorder(ctx context.Context, ids []int64) error {
	for i, id := range ids {
		res, err := s.q.ExecContext(ctx, "UPDATE sub_rules SET position = ? WHERE id = ?", i+1, id)
		if err != nil {
			return fmt.Errorf("reorder subscription rules: %w", err)
		}
		if err := expectOneRow(res, "reorder subscription rules", rules.ErrRowNotFound); err != nil {
			return err
		}
	}
	return nil
}

// Replace 清空表后按 rows 的顺序写入（忽略 ID）；要在事务里调用。
func (s *SubRules) Replace(ctx context.Context, rows []rules.Row) error {
	if _, err := s.q.ExecContext(ctx, "DELETE FROM sub_rules"); err != nil {
		return fmt.Errorf("clear subscription rules: %w", err)
	}
	for _, r := range rows {
		if _, err := s.Create(ctx, r); err != nil {
			return err
		}
	}
	return nil
}
