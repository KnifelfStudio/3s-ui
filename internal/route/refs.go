package route

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// refsOf 是 o 直接引用的出站：detour 在前，成员按顺序。
func refsOf(o Outbound) []string {
	var out []string
	if o.Options.Detour != "" {
		out = append(out, o.Options.Detour)
	}
	return append(out, o.Options.Members...)
}

// checkRefs 检查 o 引用的出站都存在，并且加上 o 之后出站之间没有环（含引用自己）。others 是事务里除 o 以外的全部出站。
// 这些 sing-box check 都不查（实测 1.14.4：环、引用不存在的出站、selector 的 default 不是成员都能通过 check，
// 要到启动时才失败），所以必须在这里拦住，否则只能等健康检查失败、得到一句含糊的"核心没能启动"。
func checkRefs(o Outbound, others []Outbound) error {
	known := map[string]bool{BuiltinDirect: true, o.Tag: true}
	for _, x := range others {
		known[x.Tag] = true
	}
	for _, t := range refsOf(o) {
		if !known[t] {
			return invalid(fmt.Sprintf("outbound %q does not exist", t))
		}
	}
	// 前置出站是空的直连（内置的 direct 或没填任何参数的直连出站）时 sing-box 启动才拒绝，check 通过，所以也在这里拦住；
	// 想直连就把前置出站留空。
	if d := o.Options.Detour; d != "" {
		if d == BuiltinDirect || slices.ContainsFunc(others, func(x Outbound) bool { return x.Tag == d && emptyDirect(x) }) {
			return invalid(fmt.Sprintf("detour %q is a direct outbound without options; leave the detour empty to connect directly", d))
		}
	}
	if cycle := findCycle(append(slices.Clone(others), o)); cycle != nil {
		return invalid("outbounds would form a loop: " + strings.Join(cycle, " -> "))
	}
	return nil
}

// findCycle 返回出站引用图（detour 与分组成员都是边）里的一个环，首尾是同一个 tag；没有环返回 nil。
// 按 all 的顺序遍历，同样的输入总给出同一个环。
func findCycle(all []Outbound) []string {
	order := make([]string, 0, len(all))
	edges := make(map[string][]string, len(all))
	for _, o := range all {
		order = append(order, o.Tag)
		edges[o.Tag] = refsOf(o)
	}
	return graphCycle(order, edges)
}

// graphCycle 是有向图里的一个环（首尾相同），按 order 的顺序深度优先，没有环返回 nil。出站之间（detour、成员）
// 与 DNS 服务器之间（domain_resolver）的环检测共用它。
func graphCycle(order []string, edges map[string][]string) []string {
	const (
		unseen = iota
		onStack
		done
	)
	state := map[string]int{}
	var stack []string
	var visit func(string) []string
	visit = func(t string) []string {
		switch state[t] {
		case onStack:
			return append(slices.Clone(stack[slices.Index(stack, t):]), t)
		case done:
			return nil
		}
		state[t] = onStack
		stack = append(stack, t)
		for _, next := range edges[t] {
			if c := visit(next); c != nil {
				return c
			}
		}
		stack = stack[:len(stack)-1]
		state[t] = done
		return nil
	}
	for _, t := range order {
		if c := visit(t); c != nil {
			return c
		}
	}
	return nil
}

// referrer 列出引用 tag 的对象，每项是给人看的一句描述。删除出站与改 tag 之前要问过所有 referrer、有引用就 409：
// 否则引用者在配置里指向一个不存在的出站，sing-box 起不来（兜底）或连接全部失败（规则）。它在写事务里调用，st 绑定该事务。
// 引用出站的有：其他出站（detour、分组成员）、路由规则的动作与兜底出站（5.2）、DNS 服务器的 detour（5.3）。
type referrer func(ctx context.Context, st Store, tag string) ([]string, error)

var referrers = []referrer{outboundReferrers, ruleReferrers, dnsDetourReferrers}

func outboundReferrers(ctx context.Context, st Store, tag string) ([]string, error) {
	all, err := st.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("list outbounds: %w", err)
	}
	var out []string
	for _, o := range all {
		if o.Options.Detour == tag {
			out = append(out, fmt.Sprintf("outbound %q (detour)", o.Tag))
		}
		if slices.Contains(o.Options.Members, tag) {
			out = append(out, fmt.Sprintf("group %q (member)", o.Tag))
		}
	}
	return out, nil
}

// ruleReferrers 是路由规则（含停用的：启用时不能指向一个不存在的出站）与兜底出站。
func ruleReferrers(ctx context.Context, st Store, tag string) ([]string, error) {
	all, err := st.Rules().List(ctx)
	if err != nil {
		return nil, fmt.Errorf("list route rules: %w", err)
	}
	var out []string
	for i, r := range all {
		if r.Action == ActionRoute && r.Outbound == tag {
			out = append(out, r.Label(i))
		}
	}
	final, err := st.Rules().Final(ctx)
	if err != nil {
		return nil, err
	}
	if final == tag {
		out = append(out, "the final outbound")
	}
	return out, nil
}

// dnsDetourReferrers 是经这个出站连接上游的 DNS 服务器（detour）：删了它，sing-box 起不来（实测 1.14.4 启动时报 detour not found）。
func dnsDetourReferrers(ctx context.Context, st Store, tag string) ([]string, error) {
	all, err := st.DNS().Servers(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, s := range all {
		if s.Options.Detour == tag {
			out = append(out, fmt.Sprintf("DNS server %q (detour)", s.Tag))
		}
	}
	return out, nil
}

// detourReferrers 是经这个出站连接的其他出站（detour），不含分组成员：成员是空直连没有问题。
func detourReferrers(ctx context.Context, st Store, tag string) ([]string, error) {
	all, err := st.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("list outbounds: %w", err)
	}
	var out []string
	for _, o := range all {
		if o.Options.Detour == tag {
			out = append(out, fmt.Sprintf("outbound %q (detour)", o.Tag))
		}
	}
	return out, nil
}

// emptyDirect 说明 o 是不是"空的直连出站"：sing-box 拒绝把它当作 detour（"detour to an empty direct outbound makes no sense"，
// 启动时才报，check 不查），DNS 服务器留空 detour 本来就是直连。
func emptyDirect(o Outbound) bool {
	return o.Type == Direct && o.Options.BindInterface == "" && o.Options.Inet4Bind == "" && o.Options.Inet6Bind == ""
}

// ensureUnused 在 tag 还被引用时返回 ConflictError，信息里列出全部引用者。
func ensureUnused(ctx context.Context, st Store, tag string) error {
	var refs []string
	for _, r := range referrers {
		got, err := r(ctx, st, tag)
		if err != nil {
			return err
		}
		refs = append(refs, got...)
	}
	if len(refs) == 0 {
		return nil
	}
	return &ConflictError{Msg: fmt.Sprintf("outbound %q is used by %s; remove those references first", tag, strings.Join(refs, ", "))}
}
