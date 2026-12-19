package store

import (
	"context"
	"fmt"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/traffic"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

var _ traffic.Store = (*Traffic)(nil)

// Traffic 是 traffic_totals 与 traffic_daily 的 repository，实现 traffic.Store。
// 要把两张表的累加放进同一个事务，所以持有 *DB 而不是 Querier。
type Traffic struct {
	db *DB
}

func NewTraffic(db *DB) *Traffic { return &Traffic{db: db} }

// Record 累加增量。新建的行把这次的时间记为累计的起点（reset_at），已有的行不动它：只有重置才会改变起点。"用户存在才写"放在 SQL 里：用户在采集间隙被删掉时，外键会让整个事务失败、
// 连带丢掉其他用户的增量；这样只是悄悄跳过他。
func (s *Traffic) Record(ctx context.Context, day string, at time.Time, deltas []traffic.Delta) error {
	if len(deltas) == 0 {
		return nil
	}
	return s.db.WithTx(ctx, func(q Querier) error {
		for _, d := range deltas {
			if _, err := q.ExecContext(ctx, `
				INSERT INTO traffic_totals (user_id, up_bytes, down_bytes, updated_at, reset_at)
				SELECT ?1, ?2, ?3, ?4, ?4 WHERE EXISTS (SELECT 1 FROM users WHERE id = ?1)
				ON CONFLICT (user_id) DO UPDATE SET
					up_bytes = up_bytes + excluded.up_bytes,
					down_bytes = down_bytes + excluded.down_bytes,
					updated_at = excluded.updated_at`,
				d.UserID, d.Up, d.Down, at.Unix()); err != nil {
				return fmt.Errorf("record totals for user %d: %w", d.UserID, err)
			}
			if _, err := q.ExecContext(ctx, `
				INSERT INTO traffic_daily (user_id, day, up_bytes, down_bytes)
				SELECT ?1, ?2, ?3, ?4 WHERE EXISTS (SELECT 1 FROM users WHERE id = ?1)
				ON CONFLICT (user_id, day) DO UPDATE SET
					up_bytes = up_bytes + excluded.up_bytes,
					down_bytes = down_bytes + excluded.down_bytes`,
				d.UserID, day, d.Up, d.Down); err != nil {
				return fmt.Errorf("record daily traffic for user %d: %w", d.UserID, err)
			}
		}
		return nil
	})
}

// Totals 返回所有有记录的用户的当前周期总量，按用户 id 升序。
func (s *Traffic) Totals(ctx context.Context) ([]traffic.Total, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT user_id, up_bytes, down_bytes, updated_at FROM traffic_totals ORDER BY user_id")
	if err != nil {
		return nil, fmt.Errorf("list traffic totals: %w", err)
	}
	defer rows.Close()
	var out []traffic.Total
	for rows.Next() {
		var (
			t       traffic.Total
			updated int64
		)
		if err := rows.Scan(&t.UserID, &t.Up, &t.Down, &updated); err != nil {
			return nil, fmt.Errorf("scan traffic total: %w", err)
		}
		t.UpdatedAt = time.Unix(updated, 0).UTC()
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list traffic totals: %w", err)
	}
	return out, nil
}

// DailyBetween 返回日期在 [from, to] 内所有用户的按天流量（图表用）。
// ponytail: 主键是 (user_id, day)，按日期范围查要扫全表；行数 = 用户数 × 天数，单管理员面板远不到需要 day 索引的规模。
func (s *Traffic) DailyBetween(ctx context.Context, from, to string) ([]traffic.Daily, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT user_id, day, up_bytes, down_bytes FROM traffic_daily WHERE day BETWEEN ? AND ?", from, to)
	if err != nil {
		return nil, fmt.Errorf("list daily traffic between %s and %s: %w", from, to, err)
	}
	defer rows.Close()
	var out []traffic.Daily
	for rows.Next() {
		var d traffic.Daily
		if err := rows.Scan(&d.UserID, &d.Day, &d.Up, &d.Down); err != nil {
			return nil, fmt.Errorf("scan daily traffic: %w", err)
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// Daily 返回一个用户按天的流量，日期升序。目前只有测试用。
func (s *Traffic) Daily(ctx context.Context, userID int64) ([]traffic.Daily, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT user_id, day, up_bytes, down_bytes FROM traffic_daily WHERE user_id = ? ORDER BY day", userID)
	if err != nil {
		return nil, fmt.Errorf("list daily traffic: %w", err)
	}
	defer rows.Close()
	var out []traffic.Daily
	for rows.Next() {
		var d traffic.Daily
		if err := rows.Scan(&d.UserID, &d.Day, &d.Up, &d.Down); err != nil {
			return nil, fmt.Errorf("scan daily traffic: %w", err)
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

var _ user.UsageStore = (*Usage)(nil)

// Usage 是 traffic_totals 里"当前周期"这一面的 repository，实现 user.UsageStore：配额判定读它、重置日清零它。
// 与 Traffic 分开是因为它要能绑定到调用方的事务里（判定与清零和用户状态的改动同在一个事务）。
type Usage struct {
	q Querier
}

func NewUsage(q Querier) *Usage { return &Usage{q: q} }

// Periods 返回有记录的用户的当前周期累计。
func (s *Usage) Periods(ctx context.Context) (map[int64]user.Period, error) {
	rows, err := s.q.QueryContext(ctx, "SELECT user_id, up_bytes, down_bytes, reset_at FROM traffic_totals")
	if err != nil {
		return nil, fmt.Errorf("list usage periods: %w", err)
	}
	defer rows.Close()
	out := map[int64]user.Period{}
	for rows.Next() {
		var (
			id    int64
			p     user.Period
			since int64
		)
		if err := rows.Scan(&id, &p.Up, &p.Down, &since); err != nil {
			return nil, fmt.Errorf("scan usage period: %w", err)
		}
		p.Used = p.Up + p.Down
		if since != 0 { // 0 是"没有起点"，保持零值
			p.Since = time.Unix(since, 0).UTC()
		}
		out[id] = p
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list usage periods: %w", err)
	}
	return out, nil
}

// Reset 把这些用户的当前周期累计清零，起点记为 at。按天的汇总不动：它是历史。
func (s *Usage) Reset(ctx context.Context, ids []int64, at time.Time) error {
	for _, id := range ids {
		if _, err := s.q.ExecContext(ctx,
			"UPDATE traffic_totals SET up_bytes = 0, down_bytes = 0, reset_at = ? WHERE user_id = ?", at.Unix(), id); err != nil {
			return fmt.Errorf("reset usage of user %d: %w", id, err)
		}
	}
	return nil
}
