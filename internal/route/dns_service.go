package route

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// DNSStore 是 DNS 服务器、DNS 规则与 DNS 设置的持久化，由 store.DNS 实现；经 Store.DNS 取得，与出站、路由规则在同一个事务里。
type DNSStore interface {
	Servers(ctx context.Context) ([]DNSServer, error) // 按创建顺序
	Server(ctx context.Context, id int64) (DNSServer, error)
	CreateServer(ctx context.Context, s DNSServer) (DNSServer, error)
	UpdateServer(ctx context.Context, s DNSServer) error
	DeleteServer(ctx context.Context, id int64) error

	Rules(ctx context.Context) ([]DNSRule, error) // 按规则顺序
	Rule(ctx context.Context, id int64) (DNSRule, error)
	CreateRule(ctx context.Context, r DNSRule) (DNSRule, error) // 排在最后
	UpdateRule(ctx context.Context, r DNSRule) error            // 名称、启停、条件、动作；顺序不变
	DeleteRule(ctx context.Context, id int64) error
	ReorderRules(ctx context.Context, ids []int64) error // ids 已由 DNSService 核对过

	Settings(ctx context.Context) (DNSSettings, error) // 没保存过是 DefaultDNSSettings
	SetSettings(ctx context.Context, v DNSSettings) error
}

const maxDNSServers = 64

// DNSService 管理 sing-box 服务端的 DNS：上游服务器、DNS 规则与全局设置。与出站、路由规则一样，每次写操作都在同一个事务里
// "改库并应用到 sing-box"，sing-box 拒绝就整体回滚。引用（detour 的出站、domain_resolver、规则与兜底指向的服务器）
// 在同一个事务里检查：实测 1.14.4 的 check 对它们都放行，兜底、detour、domain_resolver 不存在或成环要到启动才失败，
// 规则指向不存在的服务器甚至能启动、只在查询时出错，所以必须由面板拦住。
type DNSService struct {
	cfg   Config
	rules *RuleService // 改了 DNS 规则要通知规则集更新任务：它经 RuleService 的同一个信号看路由规则与 DNS 规则
}

// NewDNSService 与出站、路由规则共用 Config。
func NewDNSService(cfg Config, rules *RuleService) (*DNSService, error) {
	if cfg.Store == nil || cfg.Tx == nil || rules == nil {
		return nil, errors.New("route: Store, Tx and the rule service are required")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &DNSService{cfg: cfg, rules: rules}, nil
}

func (s *DNSService) now() time.Time { return s.cfg.Now().UTC().Truncate(time.Second) }

// write 在事务里运行 fn 并应用配置，成功后通知规则集更新任务（规则可能多了要下载的 geosite）。
func (s *DNSService) write(ctx context.Context, fn func(st DNSStore, all Store) error) error {
	err := s.cfg.Tx.InTx(ctx, func(st Store, apply func(context.Context) error) error {
		if err := fn(st.DNS(), st); err != nil {
			return err
		}
		return apply(ctx)
	})
	if err == nil {
		s.rules.notify()
	}
	return err
}

// Servers 返回用户的 DNS 服务器（不含内置的 local 与 fakeip）。
func (s *DNSService) Servers(ctx context.Context) ([]DNSServer, error) {
	return s.cfg.Store.DNS().Servers(ctx)
}

// Server 返回一个 DNS 服务器，不存在时返回 ErrDNSServerNotFound。
func (s *DNSService) Server(ctx context.Context, id int64) (DNSServer, error) {
	return s.cfg.Store.DNS().Server(ctx, id)
}

// CreateServer 新建 DNS 服务器并让配置生效；ID 与创建时间由这里决定。
func (s *DNSService) CreateServer(ctx context.Context, v DNSServer) (DNSServer, error) {
	err := s.write(ctx, func(st DNSStore, all Store) error {
		v.ID, v.CreatedAt = 0, s.now()
		if err := NormalizeDNSServer(&v); err != nil {
			return err
		}
		others, err := st.Servers(ctx)
		if err != nil {
			return err
		}
		if len(others) >= maxDNSServers {
			return invalid(fmt.Sprintf("there can be at most %d DNS servers", maxDNSServers))
		}
		if err := checkDNSServer(ctx, all, v, others); err != nil {
			return err
		}
		v, err = st.CreateServer(ctx, v)
		return err
	})
	if err != nil {
		return DNSServer{}, err
	}
	return v, nil
}

// UpdateServer 整体替换服务器的定义（tag、类型、参数），创建时间不变。被引用的服务器不能改 tag（引用按 tag 记录）。
func (s *DNSService) UpdateServer(ctx context.Context, id int64, v DNSServer) (DNSServer, error) {
	err := s.write(ctx, func(st DNSStore, all Store) error {
		old, err := st.Server(ctx, id)
		if err != nil {
			return err
		}
		v.ID, v.CreatedAt = old.ID, old.CreatedAt
		if err := NormalizeDNSServer(&v); err != nil {
			return err
		}
		servers, err := st.Servers(ctx)
		if err != nil {
			return err
		}
		others := slices.DeleteFunc(servers, func(x DNSServer) bool { return x.ID == id })
		if err := checkDNSServer(ctx, all, v, others); err != nil {
			return err
		}
		if v.Tag != old.Tag {
			if err := ensureDNSUnused(ctx, st, old.Tag); err != nil {
				return err
			}
		}
		return st.UpdateServer(ctx, v)
	})
	if err != nil {
		return DNSServer{}, err
	}
	return v, nil
}

// DeleteServer 删除 DNS 服务器并让配置生效；还被引用时返回 ConflictError（列出引用者）。
func (s *DNSService) DeleteServer(ctx context.Context, id int64) error {
	return s.write(ctx, func(st DNSStore, _ Store) error {
		old, err := st.Server(ctx, id)
		if err != nil {
			return err
		}
		if err := ensureDNSUnused(ctx, st, old.Tag); err != nil {
			return err
		}
		return st.DeleteServer(ctx, id)
	})
}

// checkDNSServer 是要查库的校验：tag 不重复，detour 的出站存在且不是空的直连出站，domain_resolver 的服务器存在、不成环。
// others 是事务里除 v 以外的全部服务器。
func checkDNSServer(ctx context.Context, st Store, v DNSServer, others []DNSServer) error {
	known := map[string]bool{BuiltinLocal: true}
	for _, x := range others {
		if x.Tag == v.Tag {
			return &ConflictError{Msg: fmt.Sprintf("a DNS server tagged %q already exists", v.Tag)}
		}
		known[x.Tag] = true
	}
	if d := v.Options.Detour; d != "" {
		outs, err := st.List(ctx)
		if err != nil {
			return fmt.Errorf("list outbounds: %w", err)
		}
		i := slices.IndexFunc(outs, func(o Outbound) bool { return o.Tag == d })
		switch {
		case i < 0:
			return invalid(fmt.Sprintf("outbound %q does not exist", d))
		case emptyDirect(outs[i]):
			return invalid(fmt.Sprintf("outbound %q is a direct outbound without options; leave the detour empty to connect directly", d))
		}
	}
	if r := v.Options.DomainResolver; r != "" && r != v.Tag && !known[r] {
		return invalid(fmt.Sprintf("DNS server %q does not exist", r))
	}
	all := append([]DNSServer{v}, others...) // 从 v 开始找，报出的环从它说起
	order := make([]string, 0, len(all))
	edges := map[string][]string{}
	for _, x := range all {
		order = append(order, x.Tag)
		if x.Options.DomainResolver != "" {
			edges[x.Tag] = []string{x.Options.DomainResolver}
		}
	}
	if cycle := graphCycle(order, edges); cycle != nil {
		return invalid("DNS servers would resolve each other's addresses in a loop: " + strings.Join(cycle, " -> "))
	}
	return nil
}

// dnsServerReferrers 列出引用 DNS 服务器 tag 的对象：DNS 规则（含停用的）、其他服务器的 domain_resolver、兜底服务器。
func dnsServerReferrers(ctx context.Context, st DNSStore, tag string) ([]string, error) {
	var out []string
	rs, err := st.Rules(ctx)
	if err != nil {
		return nil, err
	}
	for i, r := range rs {
		if r.Action == ActionRoute && r.Server == tag {
			out = append(out, r.Label(i))
		}
	}
	servers, err := st.Servers(ctx)
	if err != nil {
		return nil, err
	}
	for _, x := range servers {
		if x.Options.DomainResolver == tag {
			out = append(out, fmt.Sprintf("DNS server %q (domain resolver)", x.Tag))
		}
	}
	v, err := st.Settings(ctx)
	if err != nil {
		return nil, err
	}
	if v.Final == tag {
		out = append(out, "the final DNS server")
	}
	return out, nil
}

func ensureDNSUnused(ctx context.Context, st DNSStore, tag string) error {
	refs, err := dnsServerReferrers(ctx, st, tag)
	if err != nil || len(refs) == 0 {
		return err
	}
	return &ConflictError{Msg: fmt.Sprintf("DNS server %q is used by %s; remove those references first", tag, strings.Join(refs, ", "))}
}

// dnsServerExists 检查 tag 能不能被规则或兜底引用：内置的 local、用户的服务器，或 FakeIP 开着时的 fakeip。
func dnsServerExists(ctx context.Context, st DNSStore, tag string, v DNSSettings) error {
	switch tag {
	case BuiltinLocal:
		return nil
	case FakeIPServer:
		if !v.FakeIP.Enabled {
			return invalid("FakeIP is off; turn it on in the DNS settings first")
		}
		return nil
	}
	servers, err := st.Servers(ctx)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(servers, func(x DNSServer) bool { return x.Tag == tag }) {
		return invalid(fmt.Sprintf("DNS server %q does not exist", tag))
	}
	return nil
}

// Rules 按顺序返回全部 DNS 规则。
func (s *DNSService) Rules(ctx context.Context) ([]DNSRule, error) {
	return s.cfg.Store.DNS().Rules(ctx)
}

// Rule 返回一条 DNS 规则，不存在时返回 ErrDNSRuleNotFound。
func (s *DNSService) Rule(ctx context.Context, id int64) (DNSRule, error) {
	return s.cfg.Store.DNS().Rule(ctx, id)
}

// CreateRule 新建 DNS 规则（启用、排在最后）并让配置生效。
func (s *DNSService) CreateRule(ctx context.Context, r DNSRule) (DNSRule, error) {
	err := s.write(ctx, func(st DNSStore, _ Store) error {
		r.ID, r.Enabled, r.CreatedAt = 0, true, s.now()
		if err := NormalizeDNSRule(&r); err != nil {
			return err
		}
		all, err := st.Rules(ctx)
		if err != nil {
			return err
		}
		if len(all) >= maxRules {
			return invalid(fmt.Sprintf("there can be at most %d DNS rules", maxRules))
		}
		if err := checkDNSRule(ctx, st, r, all); err != nil {
			return err
		}
		r, err = st.CreateRule(ctx, r)
		return err
	})
	if err != nil {
		return DNSRule{}, err
	}
	return r, nil
}

// UpdateRule 整体替换规则的名称、条件与动作；启停、顺序与创建时间不变。
func (s *DNSService) UpdateRule(ctx context.Context, id int64, r DNSRule) (DNSRule, error) {
	err := s.write(ctx, func(st DNSStore, _ Store) error {
		old, err := st.Rule(ctx, id)
		if err != nil {
			return err
		}
		r.ID, r.Enabled, r.CreatedAt = old.ID, old.Enabled, old.CreatedAt
		if err := NormalizeDNSRule(&r); err != nil {
			return err
		}
		all, err := st.Rules(ctx)
		if err != nil {
			return err
		}
		if err := checkDNSRule(ctx, st, r, all); err != nil {
			return err
		}
		return st.UpdateRule(ctx, r)
	})
	if err != nil {
		return DNSRule{}, err
	}
	return r, nil
}

// SetRuleEnabled 启用或停用规则。停用的规则不进配置，但它对服务器的引用照样被保护。
func (s *DNSService) SetRuleEnabled(ctx context.Context, id int64, enabled bool) (DNSRule, error) {
	var r DNSRule
	err := s.write(ctx, func(st DNSStore, _ Store) error {
		var err error
		if r, err = st.Rule(ctx, id); err != nil {
			return err
		}
		r.Enabled = enabled
		return st.UpdateRule(ctx, r)
	})
	if err != nil {
		return DNSRule{}, err
	}
	return r, nil
}

// DeleteRule 删除规则并让配置生效。
func (s *DNSService) DeleteRule(ctx context.Context, id int64) error {
	return s.write(ctx, func(st DNSStore, _ Store) error { return st.DeleteRule(ctx, id) })
}

// ReorderRules 按 ids 的顺序重排全部 DNS 规则，规则同路由规则的重排（samePermutation）。
func (s *DNSService) ReorderRules(ctx context.Context, ids []int64) ([]DNSRule, error) {
	var out []DNSRule
	err := s.write(ctx, func(st DNSStore, _ Store) error {
		all, err := st.Rules(ctx)
		if err != nil {
			return err
		}
		have := make([]int64, 0, len(all))
		for _, r := range all {
			have = append(have, r.ID)
		}
		if err := samePermutation(ids, have); err != nil {
			return err
		}
		if err := st.ReorderRules(ctx, ids); err != nil {
			return err
		}
		out, err = st.Rules(ctx)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// checkDNSRule 是要查库的校验：指向的服务器存在，全部 DNS 规则引用的规则集不超过上限。all 是事务里的全部规则。
func checkDNSRule(ctx context.Context, st DNSStore, r DNSRule, all []DNSRule) error {
	if r.Action == ActionRoute {
		v, err := st.Settings(ctx)
		if err != nil {
			return err
		}
		if err := dnsServerExists(ctx, st, r.Server, v); err != nil {
			return err
		}
	}
	others := slices.DeleteFunc(slices.Clone(all), func(x DNSRule) bool { return x.ID == r.ID })
	if n := len(dnsRuleSets(append(others, r))); n > maxAllRuleSets {
		return invalid(fmt.Sprintf("DNS rules use at most %d different rule sets in all, this would make %d", maxAllRuleSets, n))
	}
	return nil
}

// DNSSettingsView 是 GET /dns/settings 的内容：设置本身，加上可以选的服务器与策略（只读）。
type DNSSettingsView struct {
	DNSSettings
	// Servers 是兜底与规则可以选的服务器：内置的 local、用户的服务器，FakeIP 开着时还有 fakeip（只能给规则用）。
	Servers    []string `json:"servers"`
	Strategies []string `json:"strategies"`
}

// Settings 返回当前设置。
func (s *DNSService) Settings(ctx context.Context) (DNSSettingsView, error) {
	return dnsSettingsView(ctx, s.cfg.Store.DNS())
}

func dnsSettingsView(ctx context.Context, st DNSStore) (DNSSettingsView, error) {
	v, err := st.Settings(ctx)
	if err != nil {
		return DNSSettingsView{}, err
	}
	servers, err := st.Servers(ctx)
	if err != nil {
		return DNSSettingsView{}, err
	}
	tags := []string{BuiltinLocal}
	for _, x := range servers {
		tags = append(tags, x.Tag)
	}
	if v.FakeIP.Enabled {
		tags = append(tags, FakeIPServer)
	}
	return DNSSettingsView{DNSSettings: v, Servers: tags, Strategies: slices.Clone(Strategies)}, nil
}

// UpdateSettings 整体替换 DNS 设置。兜底服务器必须存在；关掉 FakeIP 时不能还有规则指向它（409，列出规则）。
func (s *DNSService) UpdateSettings(ctx context.Context, v DNSSettings) (DNSSettingsView, error) {
	var out DNSSettingsView
	err := s.write(ctx, func(st DNSStore, _ Store) error {
		if err := NormalizeDNSSettings(&v); err != nil {
			return err
		}
		if err := dnsServerExists(ctx, st, v.Final, v); err != nil {
			return err
		}
		if !v.FakeIP.Enabled {
			refs, err := dnsServerReferrers(ctx, st, FakeIPServer)
			if err != nil {
				return err
			}
			if len(refs) > 0 {
				return &ConflictError{Msg: fmt.Sprintf("FakeIP is used by %s; point those rules elsewhere first", strings.Join(refs, ", "))}
			}
		}
		if err := st.SetSettings(ctx, v); err != nil {
			return err
		}
		var err error
		out, err = dnsSettingsView(ctx, st)
		return err
	})
	return out, err
}

// ApplyPreset 把全部 DNS 设置换成推荐默认值（presetServers、presetSettings）：删掉现有的 DNS 规则与服务器，建两个公共加密解析器，
// 兜底与策略取推荐值，FakeIP 与接管客户端 DNS 关掉。整体在一个事务里，核心拒绝就什么都不变。
// 是"替换"而不是"合并"：合并的结果取决于原来有什么（同名的留谁、旧规则还指不指向它们），确认框说不清楚。
func (s *DNSService) ApplyPreset(ctx context.Context) error {
	return s.write(ctx, func(st DNSStore, all Store) error {
		rs, err := st.Rules(ctx)
		if err != nil {
			return err
		}
		for _, r := range rs {
			if err := st.DeleteRule(ctx, r.ID); err != nil {
				return err
			}
		}
		servers, err := st.Servers(ctx)
		if err != nil {
			return err
		}
		for _, x := range servers {
			if err := st.DeleteServer(ctx, x.ID); err != nil {
				return err
			}
		}
		var created []DNSServer
		for _, x := range presetServers {
			x.CreatedAt = s.now()
			if err := NormalizeDNSServer(&x); err != nil {
				return fmt.Errorf("preset DNS server %s: %w", x.Tag, err)
			}
			if err := checkDNSServer(ctx, all, x, created); err != nil {
				return fmt.Errorf("preset DNS server %s: %w", x.Tag, err)
			}
			if x, err = st.CreateServer(ctx, x); err != nil {
				return err
			}
			created = append(created, x)
		}
		v := presetSettings()
		if err := NormalizeDNSSettings(&v); err != nil {
			return fmt.Errorf("preset DNS settings: %w", err)
		}
		return st.SetSettings(ctx, v)
	})
}
