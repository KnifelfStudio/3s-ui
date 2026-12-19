package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/route"
)

// ruleTable 是有序规则表（route_rules、dns_rules）共用的读写：两张表的列一样，只差"目标"列的名字
// （路由规则是出站 outbound，DNS 规则是服务器 server）。表名与列名都是代码里的常量，不来自输入。
type ruleTable struct {
	q        Querier
	table    string
	target   string
	what     string // 错误信息里的名字
	notFound error
}

// ruleRow 是一行规则；Target 是目标列的值。
type ruleRow struct {
	ID        int64
	Name      string
	Enabled   bool
	Match     route.Match
	Action    route.Action
	Target    string
	CreatedAt time.Time
}

func (t ruleTable) columns() string {
	return "id, name, enabled, match, action, " + t.target + ", created_at"
}

func (t ruleTable) scan(row interface{ Scan(...any) error }) (ruleRow, error) {
	var (
		r                ruleRow
		enabled, created int64
		match            string
	)
	if err := row.Scan(&r.ID, &r.Name, &enabled, &match, &r.Action, &r.Target, &created); err != nil {
		return ruleRow{}, err
	}
	r.Enabled = enabled == 1
	r.CreatedAt = time.Unix(created, 0).UTC()
	if err := json.Unmarshal([]byte(match), &r.Match); err != nil {
		return ruleRow{}, fmt.Errorf("%s %d: decode match: %w", t.what, r.ID, err)
	}
	return r, nil
}

// list 按顺序返回全部规则（position 相同的按 id，只有直接改库才会出现）。
func (t ruleTable) list(ctx context.Context) ([]ruleRow, error) {
	rows, err := t.q.QueryContext(ctx, "SELECT "+t.columns()+" FROM "+t.table+" ORDER BY position, id")
	if err != nil {
		return nil, fmt.Errorf("list %ss: %w", t.what, err)
	}
	defer rows.Close()
	var out []ruleRow
	for rows.Next() {
		r, err := t.scan(rows)
		if err != nil {
			return nil, fmt.Errorf("scan %s: %w", t.what, err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list %ss: %w", t.what, err)
	}
	return out, nil
}

func (t ruleTable) get(ctx context.Context, id int64) (ruleRow, error) {
	r, err := t.scan(t.q.QueryRowContext(ctx, "SELECT "+t.columns()+" FROM "+t.table+" WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return ruleRow{}, t.notFound
	}
	if err != nil {
		return ruleRow{}, fmt.Errorf("get %s: %w", t.what, err)
	}
	return r, nil
}

// create 把 r 写在最后（忽略其 ID），返回自增 ID。
func (t ruleTable) create(ctx context.Context, r ruleRow) (int64, error) {
	match, err := json.Marshal(r.Match)
	if err != nil {
		return 0, fmt.Errorf("encode %s: %w", t.what, err)
	}
	res, err := t.q.ExecContext(ctx,
		"INSERT INTO "+t.table+" (position, name, enabled, match, action, "+t.target+", created_at) "+
			"VALUES ((SELECT COALESCE(MAX(position), 0) + 1 FROM "+t.table+"), ?, ?, ?, ?, ?, ?)",
		r.Name, r.Enabled, string(match), r.Action, r.Target, r.CreatedAt.Unix())
	if err != nil {
		return 0, fmt.Errorf("create %s: %w", t.what, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("create %s: %w", t.what, err)
	}
	return id, nil
}

// update 覆盖 r.ID 对应规则的名称、启停、条件与动作（顺序与创建时间不变）。
func (t ruleTable) update(ctx context.Context, r ruleRow) error {
	match, err := json.Marshal(r.Match)
	if err != nil {
		return fmt.Errorf("encode %s: %w", t.what, err)
	}
	res, err := t.q.ExecContext(ctx, "UPDATE "+t.table+" SET name = ?, enabled = ?, match = ?, action = ?, "+t.target+" = ? WHERE id = ?",
		r.Name, r.Enabled, string(match), r.Action, r.Target, r.ID)
	if err != nil {
		return fmt.Errorf("update %s: %w", t.what, err)
	}
	return expectOneRow(res, "update "+t.what, t.notFound)
}

func (t ruleTable) delete(ctx context.Context, id int64) error {
	res, err := t.q.ExecContext(ctx, "DELETE FROM "+t.table+" WHERE id = ?", id)
	if err != nil {
		return fmt.Errorf("delete %s: %w", t.what, err)
	}
	return expectOneRow(res, "delete "+t.what, t.notFound)
}

// reorder 把 ids 依次排在 1、2、3……；要在事务里调用，否则中途失败会留下一半的顺序。
func (t ruleTable) reorder(ctx context.Context, ids []int64) error {
	for i, id := range ids {
		res, err := t.q.ExecContext(ctx, "UPDATE "+t.table+" SET position = ? WHERE id = ?", i+1, id)
		if err != nil {
			return fmt.Errorf("reorder %ss: %w", t.what, err)
		}
		if err := expectOneRow(res, "reorder "+t.what+"s", t.notFound); err != nil {
			return err
		}
	}
	return nil
}
