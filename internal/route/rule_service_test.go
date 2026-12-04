package route_test

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/knifelf/3s-ui/internal/inbound"
	"github.com/knifelf/3s-ui/internal/route"
	"github.com/knifelf/3s-ui/internal/rules"
	"github.com/knifelf/3s-ui/internal/store"
	"github.com/knifelf/3s-ui/internal/user"
)

// newRouteServices 返回共用一个数据库与事务的出站和规则 service（同 app 里的组装）。
func newRouteServices(t *testing.T) (*route.Service, *route.RuleService, *txRunner, *store.DB) {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Init(ctx); err != nil {
		t.Fatal(err)
	}
	tx := &txRunner{db: db}
	cfg := route.Config{Store: store.NewOutbounds(db), Tx: tx, Secrets: testBox(t), Now: func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) }}
	outs, err := route.NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	rs, err := route.NewRuleService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return outs, rs, tx, db
}

func toUp(m route.Match) route.Rule {
	return route.Rule{Action: route.ActionRoute, Outbound: "up", Match: m}
}

func mustRule(t *testing.T, rs *route.RuleService, r route.Rule) route.Rule {
	t.Helper()
	created, err := rs.Create(context.Background(), r)
	if err != nil {
		t.Fatalf("create rule: %v", err)
	}
	return created
}

func ruleIDs(t *testing.T, rs *route.RuleService) []int64 {
	t.Helper()
	all, err := rs.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, r := range all {
		ids = append(ids, r.ID)
	}
	return ids
}

func TestRuleServiceCRUD(t *testing.T) {
	ctx := context.Background()
	outs, rs, tx, _ := newRouteServices(t)
	mustCreate(t, outs, proxy("up", ""))

	// 新建的规则总是启用、排在最后，请求里的 enabled 与 id 不算数。
	a := mustRule(t, rs, route.Rule{ID: 99, Name: "openai", Action: route.ActionRoute, Outbound: "up", Match: route.Match{DomainSuffix: []string{"OpenAI.com"}}})
	if a.ID == 0 || a.ID == 99 || !a.Enabled || a.Match.DomainSuffix[0] != "openai.com" || !a.CreatedAt.Equal(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)) {
		t.Errorf("created = %+v", a)
	}
	b := mustRule(t, rs, route.Rule{Action: route.ActionReject, Match: route.Match{GeoIP: []string{"private"}}})
	c := mustRule(t, rs, route.Rule{Action: route.ActionRoute, Outbound: "direct", Match: route.Match{Port: []string{"22"}}})
	if got := ruleIDs(t, rs); !slices.Equal(got, []int64{a.ID, b.ID, c.ID}) {
		t.Errorf("order = %v", got)
	}

	// 编辑不改启停、顺序与创建时间。
	if _, err := rs.SetEnabled(ctx, a.ID, false); err != nil {
		t.Fatal(err)
	}
	edit := toUp(route.Match{Domain: []string{"chat.openai.com"}})
	edit.Enabled = true
	updated, err := rs.Update(ctx, a.ID, edit)
	if err != nil || updated.Enabled || updated.Name != "" || !updated.CreatedAt.Equal(a.CreatedAt) {
		t.Fatalf("update = %+v, %v", updated, err)
	}
	if got, _ := rs.Get(ctx, a.ID); got.Enabled || got.Match.Domain[0] != "chat.openai.com" || got.Match.DomainSuffix != nil {
		t.Errorf("stored = %+v", got)
	}
	if got := ruleIDs(t, rs); !slices.Equal(got, []int64{a.ID, b.ID, c.ID}) {
		t.Errorf("order after update = %v", got)
	}

	if err := rs.Delete(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	if got := ruleIDs(t, rs); !slices.Equal(got, []int64{a.ID, c.ID}) {
		t.Errorf("after delete = %v", got)
	}
	// 每次写入都 Apply：1 个出站 + 3 次新建 + 停用 + 编辑 + 删除。
	if tx.applied != 7 {
		t.Errorf("applied %d times", tx.applied)
	}
	for name, err := range map[string]error{
		"get":    func() error { _, err := rs.Get(ctx, 99); return err }(),
		"update": func() error { _, err := rs.Update(ctx, 99, toUp(route.Match{Port: []string{"1"}})); return err }(),
		"enable": func() error { _, err := rs.SetEnabled(ctx, 99, true); return err }(),
		"delete": rs.Delete(ctx, 99),
	} {
		if !errors.Is(err, route.ErrRuleNotFound) {
			t.Errorf("%s missing = %v, want ErrRuleNotFound", name, err)
		}
	}
}

func TestRuleServiceReorder(t *testing.T) {
	ctx := context.Background()
	_, rs, _, _ := newRouteServices(t)
	var ids []int64
	for _, p := range []string{"1", "2", "3"} {
		ids = append(ids, mustRule(t, rs, route.Rule{Action: route.ActionReject, Match: route.Match{Port: []string{p}}}).ID)
	}
	a, b, c := ids[0], ids[1], ids[2]
	tests := []struct {
		name     string
		ids      []int64
		conflict bool // 列表过时（409）；否则是 400
		ok       bool
	}{
		{"permutation", []int64{c, a, b}, false, true},
		{"same order", []int64{c, a, b}, false, true},
		{"missing one", []int64{c, a}, true, false},
		{"extra id", []int64{c, a, b, 99}, true, false},
		{"unknown id instead of one", []int64{c, a, 99}, true, false},
		{"duplicate", []int64{c, a, a}, false, false},
		{"empty", nil, true, false},
	}
	want := []int64{c, a, b}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := rs.Reorder(ctx, tt.ids)
			var conflict *route.ConflictError
			var input *route.InputError
			switch {
			case tt.ok && err != nil:
				t.Fatal(err)
			case tt.ok:
				var gotIDs []int64
				for _, r := range got {
					gotIDs = append(gotIDs, r.ID)
				}
				if !slices.Equal(gotIDs, tt.ids) {
					t.Errorf("returned order = %v", gotIDs)
				}
			case tt.conflict && !errors.As(err, &conflict):
				t.Errorf("err = %v, want ConflictError", err)
			case !tt.conflict && !errors.As(err, &input):
				t.Errorf("err = %v, want InputError", err)
			}
			// 被拒绝的重排不改变顺序。
			if got := ruleIDs(t, rs); !slices.Equal(got, want) {
				t.Errorf("order = %v, want %v", got, want)
			}
		})
	}
	// 新规则排在重排之后的最后面。
	d := mustRule(t, rs, route.Rule{Action: route.ActionReject, Match: route.Match{Port: []string{"4"}}})
	if got := ruleIDs(t, rs); !slices.Equal(got, []int64{c, a, b, d.ID}) {
		t.Errorf("order after create = %v", got)
	}
}

// 规则引用的出站与入站必须存在；被规则或兜底引用的出站不能删、不能改 tag，被规则引用的入站不能删。
func TestRuleServiceReferences(t *testing.T) {
	ctx := context.Background()
	outs, rs, _, db := newRouteServices(t)
	up := mustCreate(t, outs, proxy("up", ""))
	spare := mustCreate(t, outs, proxy("spare", ""))
	in, err := store.NewInbounds(db).Create(ctx, inbound.Inbound{Name: "vless", Protocol: inbound.VLESS, Port: 443, Enabled: true, CreatedAt: time.Unix(1, 0)})
	if err != nil {
		t.Fatal(err)
	}

	u, err := store.NewUsers(db).Create(ctx, user.User{Name: "alice", Enabled: true, SubToken: "t", CreatedAt: time.Unix(1, 0)})
	if err != nil {
		t.Fatal(err)
	}

	var input *route.InputError
	for name, r := range map[string]route.Rule{
		"missing outbound": {Action: route.ActionRoute, Outbound: "nope", Match: route.Match{Port: []string{"1"}}},
		"missing inbound":  toUp(route.Match{Inbound: []int64{in.ID, 99}}),
		"missing user":     toUp(route.Match{Users: []int64{u.ID, 99}}),
	} {
		if _, err := rs.Create(ctx, r); !errors.As(err, &input) {
			t.Errorf("%s: err = %v, want InputError", name, err)
		}
	}
	mustRule(t, rs, route.Rule{Name: "via up", Action: route.ActionRoute, Outbound: "up", Match: route.Match{Inbound: []int64{in.ID}, Users: []int64{u.ID}}})
	off := mustRule(t, rs, route.Rule{Action: route.ActionRoute, Outbound: "spare", Match: route.Match{Port: []string{"1"}}})
	if _, err := rs.SetEnabled(ctx, off.ID, false); err != nil {
		t.Fatal(err)
	}

	var conflict *route.ConflictError
	if err := outs.Delete(ctx, up.ID); !errors.As(err, &conflict) || !strings.Contains(err.Error(), `route rule 1 ("via up")`) {
		t.Errorf("delete outbound used by a rule = %v", err)
	}
	renamed := up
	renamed.Tag = "up2"
	if _, err := outs.Update(ctx, up.ID, renamed); !errors.As(err, &conflict) {
		t.Errorf("rename outbound used by a rule = %v", err)
	}
	// 停用的规则照样保护它引用的出站：启用时不能指向不存在的出站。
	if err := outs.Delete(ctx, spare.ID); !errors.As(err, &conflict) || !strings.Contains(err.Error(), "route rule 2") {
		t.Errorf("delete outbound used by a disabled rule = %v", err)
	}
	// 入站一侧：被规则引用时删不掉，信息里列出规则；停用照样可以。
	inbounds, err := inbound.NewService(inbound.Config{Store: store.NewInbounds(db), Tx: inboundTx{db}})
	if err != nil {
		t.Fatal(err)
	}
	var inConflict *inbound.ConflictError
	if err := inbounds.Delete(ctx, in.ID); !errors.As(err, &inConflict) || !strings.Contains(err.Error(), `route rule 1 ("via up")`) {
		t.Errorf("delete inbound used by a rule = %v", err)
	}
	if _, err := inbounds.SetEnabled(ctx, in.ID, false); err != nil {
		t.Errorf("disable inbound used by a rule = %v", err)
	}

	// 兜底出站：必须存在；被它引用的出站同样不能删。
	if v, err := rs.Settings(ctx); err != nil || v.Final != "direct" || !slices.Equal(v.Outbounds, []string{"direct", "up", "spare"}) {
		t.Errorf("default settings = %+v, %v", v, err)
	}
	if _, err := rs.UpdateSettings(ctx, route.Settings{Final: "nope"}); !errors.As(err, &input) {
		t.Errorf("final pointing nowhere = %v", err)
	}
	if v, err := rs.UpdateSettings(ctx, route.Settings{Final: "spare", Outbounds: []string{"ignored"}}); err != nil || v.Final != "spare" || len(v.Outbounds) != 3 {
		t.Errorf("set final = %+v, %v", v, err)
	}
	if err := rs.Delete(ctx, off.ID); err != nil {
		t.Fatal(err)
	}
	if err := outs.Delete(ctx, spare.ID); !errors.As(err, &conflict) || !strings.Contains(err.Error(), "the final outbound") {
		t.Errorf("delete the final outbound = %v", err)
	}
	if v, err := rs.UpdateSettings(ctx, route.Settings{}); err != nil || v.Final != "direct" {
		t.Errorf("empty final = %+v, %v", v, err)
	}
	if err := outs.Delete(ctx, spare.ID); err != nil {
		t.Errorf("delete after the final moved away = %v", err)
	}
}

// inboundTx 让 inbound.Service 用同一个数据库，应用配置什么也不做。
type inboundTx struct{ db *store.DB }

func (t inboundTx) InTx(ctx context.Context, fn func(inbound.Store, func(context.Context) error) error) error {
	return t.db.WithTx(ctx, func(q store.Querier) error {
		return fn(store.NewInbounds(q), func(context.Context) error { return nil })
	})
}

func TestRuleServiceRollsBackWhenApplyFails(t *testing.T) {
	ctx := context.Background()
	_, rs, tx, _ := newRouteServices(t)
	a := mustRule(t, rs, route.Rule{Action: route.ActionReject, Match: route.Match{Port: []string{"1"}}})
	b := mustRule(t, rs, route.Rule{Action: route.ActionReject, Match: route.Match{Port: []string{"2"}}})
	tx.applyErr = errors.New("rejected")
	for name, err := range map[string]error{
		"create": func() error {
			_, err := rs.Create(ctx, route.Rule{Action: route.ActionReject, Match: route.Match{Port: []string{"3"}}})
			return err
		}(),
		"update": func() error {
			_, err := rs.Update(ctx, a.ID, route.Rule{Action: route.ActionReject, Match: route.Match{Port: []string{"9"}}})
			return err
		}(),
		"disable": func() error { _, err := rs.SetEnabled(ctx, a.ID, false); return err }(),
		"delete":  rs.Delete(ctx, a.ID),
		"reorder": func() error { _, err := rs.Reorder(ctx, []int64{b.ID, a.ID}); return err }(),
		"final":   func() error { _, err := rs.UpdateSettings(ctx, route.Settings{Final: "direct"}); return err }(),
	} {
		if err == nil {
			t.Errorf("%s succeeded", name)
		}
	}
	got, _ := rs.Get(ctx, a.ID)
	if ids := ruleIDs(t, rs); !slices.Equal(ids, []int64{a.ID, b.ID}) || !got.Enabled || got.Match.Port[0] != "1" {
		t.Errorf("after failed writes: %v %+v", ids, got)
	}
}

// 规则集的上限按全部规则合计；Changed 在写入成功后有信号，RuleSets 含停用规则引用的。
func TestRuleServiceRuleSets(t *testing.T) {
	ctx := context.Background()
	_, rs, _, _ := newRouteServices(t)
	if _, err := rs.Create(ctx, route.Rule{Action: route.ActionReject, Match: route.Match{Port: []string{"x"}}}); err == nil {
		t.Fatal("invalid rule was created")
	}
	select {
	case <-rs.Changed():
		t.Error("Changed fired for a rejected write")
	default:
	}
	a := mustRule(t, rs, route.Rule{Action: route.ActionReject, Match: route.Match{GeoSite: []string{"apple", "reject"}}})
	select {
	case <-rs.Changed():
	default:
		t.Error("Changed did not fire after a create")
	}
	if _, err := rs.SetEnabled(ctx, a.ID, false); err != nil {
		t.Fatal(err)
	}
	mustRule(t, rs, route.Rule{Action: route.ActionReject, Match: route.Match{GeoIP: []string{"cn"}, GeoSite: []string{"apple"}}})
	sets, err := rs.RuleSets(ctx)
	want := []rules.Set{{Kind: rules.Loyalsoldier, Name: "apple"}, {Kind: rules.Loyalsoldier, Name: "reject"}, {Kind: rules.GeoIP, Name: "cn"}}
	if err != nil || !slices.Equal(sets, want) {
		t.Errorf("RuleSets = %v, %v; want %v", sets, err, want)
	}
	// 合计超过 50 个不同的规则集被拒绝（每条至多 20 个）。
	var names []string
	for i := range 20 {
		names = append(names, "s"+string(rune('a'+i)))
	}
	for _, prefix := range []string{"x", "y"} {
		var m []string
		for _, n := range names {
			m = append(m, prefix+n)
		}
		mustRule(t, rs, route.Rule{Action: route.ActionReject, Match: route.Match{GeoIP: m}})
	}
	var input *route.InputError
	if _, err := rs.Create(ctx, route.Rule{Action: route.ActionReject, Match: route.Match{GeoIP: names}}); !errors.As(err, &input) || !strings.Contains(err.Error(), "in all") {
		t.Errorf("too many rule sets in all = %v", err)
	}
}

// 自定义规则：引用的出站必须存在；保存后保护它引用的出站，规则集进 RuleSets。
func TestRuleServiceCustomRules(t *testing.T) {
	ctx := context.Background()
	outs, rs, _, _ := newRouteServices(t)
	up := mustCreate(t, outs, proxy("up", ""))
	var input *route.InputError
	if _, err := rs.SetCustomRules(ctx, "DOMAIN,a.com,nope"); !errors.As(err, &input) || !strings.Contains(err.Error(), "line 1") {
		t.Errorf("missing outbound = %v, want InputError naming line 1", err)
	}
	text, err := rs.SetCustomRules(ctx, "\n# x\nGEOSITE,apple,up\n")
	if err != nil || text != "# x\nGEOSITE,apple,up" {
		t.Fatalf("SetCustomRules = %q, %v", text, err)
	}
	if got, _ := rs.CustomRules(ctx); got != text {
		t.Errorf("CustomRules = %q, want %q", got, text)
	}
	var conflict *route.ConflictError
	if err := outs.Delete(ctx, up.ID); !errors.As(err, &conflict) || !strings.Contains(err.Error(), "custom rule (line 2)") {
		t.Errorf("delete outbound used by a custom rule = %v", err)
	}
	sets, err := rs.RuleSets(ctx)
	if want := []rules.Set{{Kind: rules.Loyalsoldier, Name: "apple"}}; err != nil || !slices.Equal(sets, want) {
		t.Errorf("RuleSets = %v, %v; want %v", sets, err, want)
	}
}
