package route_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/route"
	"github.com/KnifelfStudio/cantabox/internal/store"
)

func newDNS(t *testing.T) (*route.Service, *route.RuleService, *route.DNSService, *txRunner) {
	t.Helper()
	outs, rs, tx, db := newRouteServices(t)
	svc, err := route.NewDNSService(route.Config{Store: store.NewOutbounds(db), Tx: tx}, rs)
	if err != nil {
		t.Fatal(err)
	}
	return outs, rs, svc, tx
}

func dnsServer(tag, server, resolver, detour string) route.DNSServer {
	return route.DNSServer{Tag: tag, Type: route.DNSTLS, Options: route.DNSOptions{Server: server, DomainResolver: resolver, Detour: detour}}
}

func mustServer(t *testing.T, svc *route.DNSService, s route.DNSServer) route.DNSServer {
	t.Helper()
	created, err := svc.CreateServer(context.Background(), s)
	if err != nil {
		t.Fatalf("create %s: %v", s.Tag, err)
	}
	return created
}

func mustDNSRule(t *testing.T, svc *route.DNSService, r route.DNSRule) route.DNSRule {
	t.Helper()
	created, err := svc.CreateRule(context.Background(), r)
	if err != nil {
		t.Fatalf("create DNS rule: %v", err)
	}
	return created
}

func dnsRuleIDs(t *testing.T, svc *route.DNSService) []int64 {
	t.Helper()
	all, err := svc.Rules(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, r := range all {
		ids = append(ids, r.ID)
	}
	return ids
}

func TestDNSServiceServers(t *testing.T) {
	ctx := context.Background()
	outs, _, svc, _ := newDNS(t)
	up := mustCreate(t, outs, proxy("up", ""))
	plain := mustCreate(t, outs, route.Outbound{Tag: "plain", Type: route.Direct})

	cf := mustServer(t, svc, dnsServer("cf", "1.1.1.1", "", "up"))
	if cf.ID == 0 || cf.Options.Port != 853 || cf.CreatedAt.IsZero() {
		t.Errorf("created = %+v", cf)
	}
	var input *route.InputError
	var conflict *route.ConflictError
	for name, tc := range map[string]struct {
		s        route.DNSServer
		conflict bool
	}{
		"duplicate tag":                {dnsServer("cf", "8.8.8.8", "", ""), true},
		"missing detour":               {dnsServer("x", "8.8.8.8", "", "nope"), false},
		"detour to an empty direct":    {dnsServer("x", "8.8.8.8", "", "plain"), false},
		"missing resolver":             {dnsServer("x", "dns.google", "nope", ""), false},
		"resolving itself":             {dnsServer("x", "dns.google", "x", ""), false},
		"invalid before any db lookup": {dnsServer("x", "", "", ""), false},
	} {
		_, err := svc.CreateServer(ctx, tc.s)
		if tc.conflict && !errors.As(err, &conflict) || !tc.conflict && !errors.As(err, &input) {
			t.Errorf("%s: err = %v", name, err)
		}
	}

	// 解析器链：b 靠 a、a 改成靠 b 就成环。
	a := mustServer(t, svc, dnsServer("a", "dns.a.com", "cf", ""))
	mustServer(t, svc, dnsServer("b", "dns.b.com", "a", ""))
	loop := dnsServer("a", "dns.a.com", "b", "")
	if _, err := svc.UpdateServer(ctx, a.ID, loop); !errors.As(err, &input) || !strings.Contains(err.Error(), "a -> b -> a") {
		t.Errorf("resolver loop = %v", err)
	}

	// 出站一侧：被 DNS 服务器的 detour 引用时删不掉、改不了名；直连出站不能改成空的。
	if err := outs.Delete(ctx, up.ID); !errors.As(err, &conflict) || !strings.Contains(err.Error(), `DNS server "cf" (detour)`) {
		t.Errorf("delete outbound used as a DNS detour = %v", err)
	}
	renamed := up
	renamed.Tag = "up2"
	if _, err := outs.Update(ctx, up.ID, renamed); !errors.As(err, &conflict) {
		t.Errorf("rename outbound used as a DNS detour = %v", err)
	}
	bound := mustCreate(t, outs, route.Outbound{Tag: "bound", Type: route.Direct, Options: route.Options{Inet4Bind: "127.0.0.1"}})
	mustServer(t, svc, dnsServer("viabound", "9.9.9.9", "", "bound"))
	bound.Options.Inet4Bind = ""
	if _, err := outs.Update(ctx, bound.ID, bound); !errors.As(err, &input) || !strings.Contains(err.Error(), "empty direct") {
		t.Errorf("emptying a direct outbound used as a DNS detour = %v", err)
	}
	_ = plain

	// 服务器一侧：被 domain_resolver、规则（含停用的）、兜底引用时删不掉、改不了名。
	if err := svc.DeleteServer(ctx, a.ID); !errors.As(err, &conflict) || !strings.Contains(err.Error(), `DNS server "b" (domain resolver)`) {
		t.Errorf("delete a resolver = %v", err)
	}
	r := mustDNSRule(t, svc, route.DNSRule{Name: "g", Action: route.ActionRoute, Server: "cf", Match: route.Match{Domain: []string{"a.com"}}})
	if _, err := svc.SetRuleEnabled(ctx, r.ID, false); err != nil {
		t.Fatal(err)
	}
	cfRenamed := cf
	cfRenamed.Tag = "cf2"
	if _, err := svc.UpdateServer(ctx, cf.ID, cfRenamed); !errors.As(err, &conflict) || !strings.Contains(err.Error(), `DNS rule 1 ("g")`) {
		t.Errorf("rename a server used by a disabled rule = %v", err)
	}
	if err := svc.DeleteRule(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	viewOf := func() route.DNSSettingsView {
		v, err := svc.Settings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if v := viewOf(); v.Final != "local" || !slices.Equal(v.Servers, []string{"local", "cf", "a", "b", "viabound"}) {
		t.Errorf("default settings = %+v", v)
	}
	if _, err := svc.UpdateSettings(ctx, route.DNSSettings{Final: "cf"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteServer(ctx, cf.ID); !errors.As(err, &conflict) || !strings.Contains(err.Error(), "the final DNS server") || !strings.Contains(err.Error(), `DNS server "a"`) {
		t.Errorf("delete the final server = %v", err)
	}
	if _, err := svc.UpdateSettings(ctx, route.DNSSettings{Final: "nope"}); !errors.As(err, &input) {
		t.Errorf("final pointing nowhere = %v", err)
	}
	// 能改的照常改：换类型与参数、tag 不变。
	cfDoH := cf
	cfDoH.Type, cfDoH.Options = route.DNSHTTPS, route.DNSOptions{Server: "1.0.0.1"}
	if got, err := svc.UpdateServer(ctx, cf.ID, cfDoH); err != nil || got.Options.Path != "/dns-query" || got.CreatedAt != cf.CreatedAt {
		t.Errorf("update = %+v, %v", got, err)
	}
}

func TestDNSServiceRules(t *testing.T) {
	ctx := context.Background()
	_, rs, svc, _ := newDNS(t)
	mustServer(t, svc, dnsServer("cf", "1.1.1.1", "", ""))
	var input *route.InputError
	var conflict *route.ConflictError
	if _, err := svc.CreateRule(ctx, route.DNSRule{Action: route.ActionRoute, Server: "nope", Match: route.Match{Domain: []string{"a.com"}}}); !errors.As(err, &input) {
		t.Errorf("rule to a missing server = %v", err)
	}
	// fakeip 只在开了 FakeIP 时可选；还有规则指向它时不能关。
	toFake := route.DNSRule{Action: route.ActionRoute, Server: "fakeip", Match: route.Match{DomainSuffix: []string{"example.org"}}}
	if _, err := svc.CreateRule(ctx, toFake); !errors.As(err, &input) || !strings.Contains(err.Error(), "FakeIP is off") {
		t.Errorf("rule to fakeip while it is off = %v", err)
	}
	if _, err := svc.UpdateSettings(ctx, route.DNSSettings{HijackDNS: true, FakeIP: route.FakeIP{Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	a := mustDNSRule(t, svc, toFake)
	b := mustDNSRule(t, svc, route.DNSRule{Action: route.ActionReject, Match: route.Match{QueryType: []string{"AAAA"}}})
	c := mustDNSRule(t, svc, route.DNSRule{Action: route.ActionRoute, Server: "local", Match: route.Match{GeoSite: []string{"apple"}}})
	if _, err := svc.UpdateSettings(ctx, route.DNSSettings{HijackDNS: true}); !errors.As(err, &conflict) || !strings.Contains(err.Error(), "DNS rule 1") {
		t.Errorf("turning FakeIP off while a rule uses it = %v", err)
	}
	if v, _ := svc.Settings(ctx); !slices.Contains(v.Servers, "fakeip") {
		t.Errorf("servers = %v, want fakeip listed while FakeIP is on", v.Servers)
	}

	// 重排：与路由规则同一套核对。
	if got, err := svc.ReorderRules(ctx, []int64{c.ID, a.ID, b.ID}); err != nil || got[0].ID != c.ID {
		t.Errorf("reorder = %v, %v", got, err)
	}
	if _, err := svc.ReorderRules(ctx, []int64{c.ID, a.ID}); !errors.As(err, &conflict) {
		t.Errorf("reorder with a missing id = %v", err)
	}
	if _, err := svc.ReorderRules(ctx, []int64{c.ID, c.ID, a.ID}); !errors.As(err, &input) {
		t.Errorf("reorder with a duplicate = %v", err)
	}
	// 编辑不改启停与顺序。
	if _, err := svc.SetRuleEnabled(ctx, b.ID, false); err != nil {
		t.Fatal(err)
	}
	edited, err := svc.UpdateRule(ctx, b.ID, route.DNSRule{Name: "no v6", Enabled: true, Action: route.ActionReject, Match: route.Match{QueryType: []string{"aaaa"}}})
	if err != nil || edited.Enabled || edited.Name != "no v6" || edited.Match.QueryType[0] != "AAAA" {
		t.Errorf("update = %+v, %v", edited, err)
	}
	if ids := dnsRuleIDs(t, svc); !slices.Equal(ids, []int64{c.ID, a.ID, b.ID}) {
		t.Errorf("order after update = %v", ids)
	}
	// DNS 规则的 geosite 也交给规则集更新任务：RuleSets 合并两类规则，写入后 Changed 有信号。
	select {
	case <-rs.Changed():
	default:
		t.Error("no change signal after DNS rule writes")
	}
	sets, err := rs.RuleSets(ctx)
	if err != nil || len(sets) != 1 || sets[0].Tag() != "loyalsoldier-apple" {
		t.Errorf("rule sets = %v, %v", sets, err)
	}
	if err := svc.DeleteRule(ctx, 999); !errors.Is(err, route.ErrDNSRuleNotFound) {
		t.Errorf("delete missing rule = %v", err)
	}
}

func TestDNSServiceRollsBackWhenApplyFails(t *testing.T) {
	ctx := context.Background()
	_, _, svc, tx := newDNS(t)
	cf := mustServer(t, svc, dnsServer("cf", "1.1.1.1", "", ""))
	r := mustDNSRule(t, svc, route.DNSRule{Action: route.ActionRoute, Server: "cf", Match: route.Match{Domain: []string{"a.com"}}})
	tx.applyErr = errors.New("rejected")
	for name, err := range map[string]error{
		"create server": func() error { _, err := svc.CreateServer(ctx, dnsServer("g", "8.8.8.8", "", "")); return err }(),
		"update server": func() error { _, err := svc.UpdateServer(ctx, cf.ID, dnsServer("cf", "1.0.0.1", "", "")); return err }(),
		"create rule": func() error {
			_, err := svc.CreateRule(ctx, route.DNSRule{Action: route.ActionReject, Match: route.Match{Domain: []string{"b.com"}}})
			return err
		}(),
		"disable rule": func() error { _, err := svc.SetRuleEnabled(ctx, r.ID, false); return err }(),
		"settings":     func() error { _, err := svc.UpdateSettings(ctx, route.DNSSettings{Final: "cf"}); return err }(),
		"preset":       svc.ApplyPreset(ctx),
		"delete rule":  svc.DeleteRule(ctx, r.ID),
	} {
		if err == nil {
			t.Errorf("%s succeeded", name)
		}
	}
	servers, _ := svc.Servers(ctx)
	rules, _ := svc.Rules(ctx)
	v, _ := svc.Settings(ctx)
	if len(servers) != 1 || servers[0].Options.Server != "1.1.1.1" || len(rules) != 1 || !rules[0].Enabled || v.Final != "local" {
		t.Errorf("after failed writes: %+v %+v %+v", servers, rules, v)
	}
}

// 推荐默认值替换掉原有的服务器与规则，兜底与策略取推荐值；之后照常能改。
func TestDNSServiceApplyPreset(t *testing.T) {
	ctx := context.Background()
	_, _, svc, tx := newDNS(t)
	mustServer(t, svc, dnsServer("old", "9.9.9.9", "", ""))
	mustDNSRule(t, svc, route.DNSRule{Action: route.ActionRoute, Server: "old", Match: route.Match{Domain: []string{"a.com"}}})
	if _, err := svc.UpdateSettings(ctx, route.DNSSettings{Final: "old", HijackDNS: true, FakeIP: route.FakeIP{Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	before := tx.applied
	if err := svc.ApplyPreset(ctx); err != nil {
		t.Fatal(err)
	}
	if tx.applied != before+1 {
		t.Errorf("applied %d times, want once", tx.applied-before)
	}
	servers, _ := svc.Servers(ctx)
	var tags []string
	for _, s := range servers {
		tags = append(tags, s.Tag)
	}
	rules, _ := svc.Rules(ctx)
	v, _ := svc.Settings(ctx)
	if !slices.Equal(tags, []string{"cloudflare", "google"}) || len(rules) != 0 || v.Final != "cloudflare" || v.Strategy != "prefer_ipv4" || v.HijackDNS || v.FakeIP.Enabled {
		t.Errorf("after preset: %v %v %+v", tags, rules, v)
	}
	if err := svc.ApplyPreset(ctx); err != nil {
		t.Errorf("applying the preset twice = %v", err)
	}
}
