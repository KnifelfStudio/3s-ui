package core

import (
	"context"
	"slices"

	"github.com/KnifelfStudio/cantabox/internal/route"
	"github.com/KnifelfStudio/cantabox/internal/rules"
	"github.com/KnifelfStudio/cantabox/internal/store"
)

// dnsSection 是 sing-box 配置的 dns 一节，按 1.14 的新格式（服务器带 type，规则用 action）。
// 不写 independent_cache 等 1.14 已弃用的字段（实测会打弃用警告，1.16 删除）。
type dnsSection struct {
	Servers  []any  `json:"servers"`
	Rules    []any  `json:"rules,omitempty"`
	Final    string `json:"final"`
	Strategy string `json:"strategy,omitempty"`
}

// dnsPlan 是 dns 一节对 route 一节的要求，见 buildRoute。
type dnsPlan struct {
	on       bool        // 有 dns 一节：route 一节要写 default_domain_resolver
	hijack   bool        // 接管客户端的 DNS 查询：插入 sniff 与 hijack-dns
	resolve  bool        // 有 DNS 规则：在最前面解析目标，规则才对客户端的连接生效
	resolver string      // 兜底不是 local 时是兜底服务器：写进直连出站的 domain_resolver（见 buildOutbounds）
	sets     []rules.Set // DNS 规则引用的规则集：rule_set 定义在 route 一节里
}

// dnsKinds 是每种用户 DNS 服务器在 sing-box 里的写法，一类型一条（与 route.DNSTypes 对齐，有测试盯着）。
// 四种的字段相同，只差 TLS 与路径；tls、https 不写 tls 时 sing-box 也强制开启 TLS、SNI 取服务器地址（实测 1.14.4），
// 所以只有填了 SNI 才写 tls 一节。
var dnsKinds = map[route.DNSType]struct{ tls, path bool }{
	route.DNSHTTPS: {tls: true, path: true},
	route.DNSTLS:   {tls: true},
	route.DNSUDP:   {},
	route.DNSTCP:   {},
}

// buildDNS 生成 dns 一节。没有用户的服务器、没有输出任何 DNS 规则、设置也等于缺省时返回 nil：配置里没有 dns 一节，
// 与 5.3 之前逐字节相同。引用的规则集还没下载到的 DNS 规则整条略去并警告一次，理由同路由规则（见 buildRoute）。
func (b Builder) buildDNS(ctx context.Context, q store.Querier) (*dnsSection, dnsPlan, error) {
	st := store.NewDNS(q)
	servers, err := st.Servers(ctx)
	if err != nil {
		return nil, dnsPlan{}, err
	}
	all, err := st.Rules(ctx)
	if err != nil {
		return nil, dnsPlan{}, err
	}
	v, err := st.Settings(ctx)
	if err != nil {
		return nil, dnsPlan{}, err
	}
	results := map[int64]skipResult{}
	var emitted []route.DNSRule
	for i, r := range all {
		if !r.Enabled {
			continue
		}
		problem := b.missingRuleSet(r.Sets())
		results[r.ID] = skipResult{name: r.Label(i), err: problem}
		if problem == nil {
			emitted = append(emitted, r)
		}
	}
	b.dnsRuleSkips.report(results)
	if len(servers) == 0 && len(emitted) == 0 && v.Final == route.BuiltinLocal && v.Strategy == "" && !v.HijackDNS && !v.FakeIP.Enabled {
		return nil, dnsPlan{}, nil
	}
	sec := &dnsSection{Final: v.Final, Strategy: v.Strategy}
	sec.Servers = append(sec.Servers, map[string]any{"type": "local", "tag": route.BuiltinLocal})
	for _, s := range servers {
		sec.Servers = append(sec.Servers, renderDNSServer(s))
	}
	if v.FakeIP.Enabled {
		sec.Servers = append(sec.Servers, map[string]any{"type": "fakeip", "tag": route.FakeIPServer,
			"inet4_range": v.FakeIP.Inet4Range, "inet6_range": v.FakeIP.Inet6Range})
	}
	plan := dnsPlan{on: true, hijack: v.HijackDNS, resolve: len(emitted) > 0}
	if v.Final != route.BuiltinLocal {
		plan.resolver = v.Final
	}
	for _, r := range emitted {
		sec.Rules = append(sec.Rules, renderDNSRule(r))
		for _, s := range r.Sets() {
			if !slices.Contains(plan.sets, s) {
				plan.sets = append(plan.sets, s)
			}
		}
	}
	return sec, plan, nil
}

func renderDNSServer(s route.DNSServer) map[string]any {
	k, o := dnsKinds[s.Type], s.Options
	out := map[string]any{"type": string(s.Type), "tag": s.Tag, "server": o.Server, "server_port": o.Port}
	if k.path {
		out["path"] = o.Path
	}
	if k.tls && o.ServerName != "" {
		out["tls"] = map[string]any{"enabled": true, "server_name": o.ServerName}
	}
	if o.Detour != "" {
		out["detour"] = o.Detour
	}
	if o.DomainResolver != "" {
		out["domain_resolver"] = o.DomainResolver
	}
	return out
}

// renderDNSRule 与路由规则共用 ruleMatchers，按 DNS 条件的固定顺序写字段，再加上动作。DNS 规则没有用户条件，不需要用户名称。
func renderDNSRule(r route.DNSRule) map[string]any {
	out := map[string]any{}
	for _, id := range route.DNSConditionIDs() {
		ruleMatchers[id](r.Match, nil, out)
	}
	if r.Action == route.ActionReject {
		out["action"] = "reject"
	} else {
		out["action"], out["server"] = "route", r.Server
	}
	return out
}
