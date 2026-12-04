package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// Settings 是 settings 表（面板设置键值）的 repository。
// 用 NewSettings(db) 读写已提交数据，用 NewSettings(tx) 在 WithTx 的事务内读写。
// 具体的键由各模块自己定义并负责类型转换，这里只管存取。
type Settings struct {
	q Querier
}

func NewSettings(q Querier) *Settings { return &Settings{q: q} }

// Get 返回 key 对应的值；不存在时返回包装了 ErrNotFound 的错误。
// 空字符串是合法的值，与"不存在"区分开。
func (s *Settings) Get(ctx context.Context, key string) (string, error) {
	var value string
	err := s.q.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = ?", key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("setting %q: %w", key, ErrNotFound)
	}
	if err != nil {
		return "", fmt.Errorf("get setting %q: %w", key, err)
	}
	return value, nil
}

// Set 写入 key，已存在则覆盖。
func (s *Settings) Set(ctx context.Context, key, value string) error {
	_, err := s.q.ExecContext(ctx,
		`INSERT INTO settings (key, value) VALUES (?, ?)
		 ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value)
	if err != nil {
		return fmt.Errorf("set setting %q: %w", key, err)
	}
	return nil
}

// getJSON 读一个存成 JSON 的设置值；不存在时 ok 为 false、v 不动。模块的结构化设置（定时备份、通知）整体存成一个键，写入即原子。
func getJSON(ctx context.Context, q Querier, key string, v any) (bool, error) {
	raw, err := NewSettings(q).Get(ctx, key)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal([]byte(raw), v); err != nil {
		return false, fmt.Errorf("setting %q: %w", key, err)
	}
	return true, nil
}

func setJSON(ctx context.Context, q Querier, key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("encode setting %q: %w", key, err)
	}
	return NewSettings(q).Set(ctx, key, string(raw))
}
