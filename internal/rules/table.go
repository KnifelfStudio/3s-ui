package rules

// Entry 是分流表里的一行，对应 Clash 配置里的一条规则；三种订阅都按这张表渲染，分流行为因此一致。
type Entry struct {
	// Type 是 Clash 的规则类型：分流表用 "RULE-SET"（Value 是 Loyalsoldier 规则集名）、"DOMAIN"、"GEOIP"、"MATCH"（没有 Value），
	// 自定义规则（ParseCustom）还有 customTypes 里的其他类型。
	Type      string
	Value     string
	Target    Target
	NoResolve bool // 只用于按 IP 匹配的类型：不为了匹配 IP 而解析域名
}

// Table 返回订阅的默认分流表（"恢复默认"与新库的种子都以它为准，store 的测试盯着一致），自上而下第一条命中的生效，每次一份新的。
// 顺序与 Loyalsoldier/clash-rules README 的白名单模式一致：没命中的流量走代理。
func Table() []Entry {
	ruleSet := func(name string, t Target) Entry { return Entry{Type: "RULE-SET", Value: name, Target: t} }
	return []Entry{
		ruleSet("applications", Direct), // PROCESS-NAME 一类的规则，只有桌面端有意义
		// 两个面板域名直连：免得面板网页被代理。
		{Type: "DOMAIN", Value: "clash.razord.top", Target: Direct},
		{Type: "DOMAIN", Value: "yacd.haishan.me", Target: Direct},
		ruleSet("private", Direct), ruleSet("reject", Reject),
		ruleSet("icloud", Direct), ruleSet("apple", Direct),
		ruleSet("google", Proxy), ruleSet("proxy", Proxy),
		ruleSet("direct", Direct), ruleSet("lancidr", Direct), ruleSet("cncidr", Direct),
		ruleSet("telegramcidr", Proxy),
		{Type: "GEOIP", Value: "LAN", Target: Direct},
		{Type: "GEOIP", Value: "CN", Target: Direct},
		{Type: "MATCH", Target: Proxy},
	}
}

// TableSets 返回默认分流表引用的 Loyalsoldier 规则集。
func TableSets() []Set { return SetsOf(Table()) }

// SetsOf 返回 entries 引用的 Loyalsoldier 规则集，按第一次出现的顺序，不重复。由表推出，不另外维护清单。
func SetsOf(entries []Entry) []Set {
	var out []Set
	seen := make(map[string]bool)
	for _, e := range entries {
		if e.Type == "RULE-SET" && !seen[e.Value] {
			seen[e.Value] = true
			out = append(out, Set{Loyalsoldier, e.Value})
		}
	}
	return out
}
