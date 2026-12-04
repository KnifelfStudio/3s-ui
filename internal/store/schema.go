package store

import (
	"context"
	_ "embed"
	"fmt"
)

// schema.sql 是初始库结构，也是唯一的一份。
//
//go:embed schema.sql
var schemaSQL string

// Init 建表：每次启动都执行，已存在的表跳过，所以是幂等的。没有升级迁移。
func (db *DB) Init(ctx context.Context) error {
	if _, err := db.ExecContext(ctx, schemaSQL); err != nil {
		return fmt.Errorf("create schema: %w", err)
	}
	return nil
}
