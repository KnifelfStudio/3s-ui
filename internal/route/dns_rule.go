package route

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/rules"
)

// DNSRule 是一条 DNS 规则：自上而下匹配，第一条命中的决定这次查询交给哪个服务器（或拒绝）；都没命中的交给兜底服务器。
// 与路由规则共用 Match、Action 与规范化（normalizeMatch），只认 dnsConditions 里的条件。
type DNSRule struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"` // 备注，可空
	Enabled bool   `json:"enabled"`
	Match   Match  `json:"match"`
	Action  Action `json:"action"`
	// Server 是 ActionRoute 时的 DNS 服务器 tag（用户的服务器、内置的 local，或开启 FakeIP 时的 fakeip）；拒绝时为空。
	Server    string    `json:"server,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// QueryTypes 是可以按它匹配的查询类型（sing-box 认 miekg/dns 的类型名），只收常见的几种。
var QueryTypes = []string{"A", "AAAA", "HTTPS", "SVCB", "CNAME", "MX", "TXT", "NS", "PTR", "SRV", "SOA", "CAA"}

// dnsConditions 是 DNS 规则的条件：域名类与 geosite（与路由规则同一组定义），加上查询类型。
// 没有 IP 段与 geoip：sing-box 1.14 把 DNS 规则里按地址过滤的字段列为弃用（要改用 evaluate 与 match_response），不碰它们。
// 语义同 sing-box：域名类与 geosite 之间是"或"，与查询类型之间是"且"。
var dnsConditions = []condition{
	condDomainSuffix, condDomain, condDomainKeyword, condGeoSite,
	{Condition{ID: "query_type", Label: "查询类型", Kind: CondOptions, Group: GroupQueryType, Advanced: true, Options: QueryTypes, Hint: "只匹配这些类型的查询，如 AAAA（IPv6 地址）"},
		func(m *Match) *[]string { return &m.QueryType }, normalizeQueryType, nil},
}

// DescribeDNSRules 返回 DNS 规则的字段定义。可以选的服务器在 DNS 设置的 servers 里（随 FakeIP 开关变化），这里只列内置的 local。
func DescribeDNSRules() RuleCatalog {
	return RuleCatalog{Conditions: describe(dnsConditions), Actions: []Action{ActionRoute, ActionReject}, Builtin: []string{BuiltinLocal}}
}

// DNSConditionIDs 按界面顺序返回 DNS 规则条件的 id。
func DNSConditionIDs() []string { return conditionIDs(dnsConditions) }

// NormalizeDNSRule 补全默认值并校验 r，幂等；信任边界同 NormalizeRule。指向的服务器是否存在要查库，见 DNSService。
func NormalizeDNSRule(r *DNSRule) error {
	if err := checkRuleName(&r.Name); err != nil {
		return err
	}
	switch r.Action {
	case ActionRoute:
		r.Server = strings.TrimSpace(r.Server)
		if !validTag(r.Server) {
			return invalid("a DNS rule that routes to a server needs a valid DNS server tag")
		}
	case ActionReject:
		r.Server = ""
	default:
		return invalid(`action must be "route" or "reject"`)
	}
	total, err := normalizeMatch(&r.Match, dnsConditions)
	if err != nil {
		return err
	}
	if total == 0 {
		return invalid("a DNS rule needs at least one condition; to change which server answers everything else, set the final DNS server instead")
	}
	return checkMatchSize(r.Match, total)
}

// Sets 是规则引用的规则集（只有 geosite）。
func (r DNSRule) Sets() []rules.Set { return setsOf(r.Match) }

// Label 是给人看的规则描述，pos 是它在列表里的位置（从 0 起），引用保护的 409 信息里用它。
func (r DNSRule) Label(pos int) string {
	if r.Name == "" {
		return fmt.Sprintf("DNS rule %d", pos+1)
	}
	return fmt.Sprintf("DNS rule %d (%q)", pos+1, r.Name)
}

func dnsRuleSets(all []DNSRule) []rules.Set {
	var out []rules.Set
	for _, r := range all {
		out = appendSets(out, r.Sets())
	}
	return out
}

func normalizeQueryType(v string) (string, error) {
	v = strings.ToUpper(strings.TrimSpace(v))
	if !slices.Contains(QueryTypes, v) {
		return "", errors.New("not a supported query type (" + strings.Join(QueryTypes, ", ") + ")")
	}
	return v, nil
}
