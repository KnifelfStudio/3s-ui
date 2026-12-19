package app

import (
	"context"
	"fmt"

	"github.com/KnifelfStudio/cantabox/internal/rules"
	"github.com/KnifelfStudio/cantabox/internal/store"
)

// subRuleTx 在一个数据库事务里给 rules.Service 一个 RowStore。分流表只影响之后拉取的订阅，不碰 sing-box 核心，所以没有 Apply。
type subRuleTx struct{ db *store.DB }

func (t subRuleTx) InTx(ctx context.Context, fn func(rules.RowStore) error) error {
	return t.db.WithTx(ctx, func(q store.Querier) error { return fn(store.NewSubRules(q)) })
}

// newSubRuleService 是订阅分流表的 service：同一个实例给订阅渲染（Table）、规则集更新器（RuleSets、Changed）与 HTTP API。
func newSubRuleService(db *store.DB) (*rules.Service, error) {
	svc, err := rules.NewService(rules.ServiceConfig{Store: store.NewSubRules(db), Tx: subRuleTx{db}})
	if err != nil {
		return nil, fmt.Errorf("subscription rules service: %w", err)
	}
	return svc, nil
}
