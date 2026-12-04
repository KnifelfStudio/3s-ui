package store

import (
	"context"
	"errors"
	"slices"

	"github.com/knifelf/3s-ui/internal/route"
)

var _ route.RuleStore = (*RouteRules)(nil)

// RouteRules 是 route_rules 表与兜底出站设置的 repository，实现 route.RuleStore。
type RouteRules struct {
	q Querier
}

func NewRouteRules(q Querier) *RouteRules { return &RouteRules{q: q} }

// Rules 是同一个连接（事务）上的路由规则：出站的引用检查要看规则，见 route.Store。
func (s *Outbounds) Rules() route.RuleStore { return NewRouteRules(s.q) }

func (s *RouteRules) table() ruleTable {
	return ruleTable{q: s.q, table: "route_rules", target: "outbound", what: "route rule", notFound: route.ErrRuleNotFound}
}

func toRule(r ruleRow) route.Rule {
	return route.Rule{ID: r.ID, Name: r.Name, Enabled: r.Enabled, Match: r.Match, Action: r.Action, Outbound: r.Target, CreatedAt: r.CreatedAt}
}

func fromRule(r route.Rule) ruleRow {
	return ruleRow{ID: r.ID, Name: r.Name, Enabled: r.Enabled, Match: r.Match, Action: r.Action, Target: r.Outbound, CreatedAt: r.CreatedAt}
}

// List 按顺序返回全部规则。
func (s *RouteRules) List(ctx context.Context) ([]route.Rule, error) {
	rows, err := s.table().list(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]route.Rule, 0, len(rows))
	for _, r := range rows {
		out = append(out, toRule(r))
	}
	return out, nil
}

// Get 返回一条规则；不存在时返回 route.ErrRuleNotFound。
func (s *RouteRules) Get(ctx context.Context, id int64) (route.Rule, error) {
	r, err := s.table().get(ctx, id)
	return toRule(r), err
}

// Create 把 r 写在最后（忽略其 ID），返回带上自增 ID 的规则。
func (s *RouteRules) Create(ctx context.Context, r route.Rule) (route.Rule, error) {
	id, err := s.table().create(ctx, fromRule(r))
	if err != nil {
		return route.Rule{}, err
	}
	r.ID = id
	return r, nil
}

// Update 覆盖 r.ID 对应规则的名称、启停、条件与动作（顺序与创建时间不变）；不存在时返回 route.ErrRuleNotFound。
func (s *RouteRules) Update(ctx context.Context, r route.Rule) error {
	return s.table().update(ctx, fromRule(r))
}

// Delete 删除规则；不存在时返回 route.ErrRuleNotFound。
func (s *RouteRules) Delete(ctx context.Context, id int64) error { return s.table().delete(ctx, id) }

// Reorder 把 ids 依次排在 1、2、3……；要在事务里调用。
func (s *RouteRules) Reorder(ctx context.Context, ids []int64) error {
	return s.table().reorder(ctx, ids)
}

// Final 读兜底出站；没设置过是内置的 direct。
func (s *RouteRules) Final(ctx context.Context) (string, error) {
	v, err := NewSettings(s.q).Get(ctx, route.SettingFinal)
	if errors.Is(err, ErrNotFound) {
		return route.BuiltinDirect, nil
	}
	return v, err
}

func (s *RouteRules) SetFinal(ctx context.Context, tag string) error {
	return NewSettings(s.q).Set(ctx, route.SettingFinal, tag)
}

// CustomRules 读自定义规则的文本（Clash 语法，见 route.ParseCustomRules）；没设置过是空串。
func (s *RouteRules) CustomRules(ctx context.Context) (string, error) {
	v, err := NewSettings(s.q).Get(ctx, route.SettingCustomRules)
	if errors.Is(err, ErrNotFound) {
		return "", nil
	}
	return v, err
}

func (s *RouteRules) SetCustomRules(ctx context.Context, text string) error {
	return NewSettings(s.q).Set(ctx, route.SettingCustomRules, text)
}

// InboundIDs 返回全部入站的 id（含停用的）。
func (s *RouteRules) InboundIDs(ctx context.Context) ([]int64, error) {
	all, err := NewInbounds(s.q).List(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(all))
	for _, in := range all {
		ids = append(ids, in.ID)
	}
	return ids, nil
}

// UserIDs 返回全部用户的 id（含停用、被暂停的）。
func (s *RouteRules) UserIDs(ctx context.Context) ([]int64, error) {
	all, err := NewUsers(s.q).List(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(all))
	for _, u := range all {
		ids = append(ids, u.ID)
	}
	return ids, nil
}

// RulesUsing 返回条件里引用入站 id 的规则（含停用的），描述同 route.Rule.Label。
func (s *Inbounds) RulesUsing(ctx context.Context, id int64) ([]string, error) {
	return rulesUsing(ctx, s.q, func(m route.Match) []int64 { return m.Inbound }, id)
}

// RulesUsing 返回条件里引用用户 id 的规则（含停用的，5.5），描述同 route.Rule.Label。
func (s *Users) RulesUsing(ctx context.Context, id int64) ([]string, error) {
	return rulesUsing(ctx, s.q, func(m route.Match) []int64 { return m.Users }, id)
}

func rulesUsing(ctx context.Context, q Querier, ids func(route.Match) []int64, id int64) ([]string, error) {
	all, err := NewRouteRules(q).List(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for i, r := range all {
		if slices.Contains(ids(r.Match), id) {
			out = append(out, r.Label(i))
		}
	}
	return out, nil
}
