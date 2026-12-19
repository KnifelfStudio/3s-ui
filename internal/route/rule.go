package route

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/KnifelfStudio/cantabox/internal/rules"
)

// Action 是规则命中之后怎么处理连接。只有两种：交给一个出站，或拒绝。sing-box 的其他动作（hijack-dns、sniff、resolve）
// 不让用户直接写：sniff 与 resolve 由 core.Builder 在需要时自动插入，hijack-dns 由 DNS 设置的"接管客户端 DNS"插入（见 core/routes.go）。
// DNS 规则（5.3）用同样两种动作：route 是交给一个 DNS 服务器解析，reject 是拒绝这次查询。
type Action string

const (
	ActionRoute  Action = "route"  // 交给 Outbound 指定的出站
	ActionReject Action = "reject" // 拒绝连接
)

// SettingFinal 是 settings 里兜底出站的键：没有规则命中的流量走它。缺失时是内置的 direct，与 5.2 之前一致。
const SettingFinal = "route.final"

// Rule 是一条服务端路由规则。规则自上而下匹配，第一条命中的生效，顺序就是列表的顺序（按 position 存，见 store）。
// 落库时 Match 是一列 JSON，同一套 json 标签也是 HTTP API 的形状。
type Rule struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"` // 备注，可空
	Enabled bool   `json:"enabled"`
	Match   Match  `json:"match"`
	Action  Action `json:"action"`
	// Outbound 是 ActionRoute 时的出站 tag（用户的出站或内置的 direct）；拒绝时为空。
	Outbound  string    `json:"outbound,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// Match 是规则的匹配条件。语义与 sing-box 的默认规则相同（见 Conditions 的 Group）：
// 同一组里的条件之间、同一条件的多个值之间是"或"，不同组之间是"且"。其中目标地址一组包括域名、后缀、关键字、geosite、
// 目标 IP 段与 geoip：sing-box 把它们放在同一组里，所以"后缀是 google.com"与"geoip 是 us"写在一条规则里是"或"。
// 哪些条件存在只在 conditions 里写一遍（前端按 GET /route-rules/conditions 渲染）。
type Match struct {
	Domain        []string `json:"domain,omitempty"`
	DomainSuffix  []string `json:"domain_suffix,omitempty"`
	DomainKeyword []string `json:"domain_keyword,omitempty"`
	GeoSite       []string `json:"geosite,omitempty"`
	IPCIDR        []string `json:"ip_cidr,omitempty"`
	GeoIP         []string `json:"geoip,omitempty"`
	Port          []string `json:"port,omitempty"` // "443" 或 "1000-2000"
	SourceIPCIDR  []string `json:"source_ip_cidr,omitempty"`
	Inbound       []int64  `json:"inbound,omitempty"`  // 入站 id；sing-box 里是入站的标签 in-<id>
	Protocol      []string `json:"protocol,omitempty"` // sing-box 嗅探出的协议
	// Users 是用户 id（5.5）；sing-box 里是 auth_user，值为入站认证出的用户名，即用户的名称（生成配置时由 id 查出）。
	Users []int64 `json:"users,omitempty"`
	// QueryType 只用于 DNS 规则（5.3）：DNS 查询的类型。路由规则与 DNS 规则共用 Match，各自只认自己条件表里的字段，
	// 其余在规范化时清掉（见 normalizeMatch），所以同一个结构、同一套值的规范化与 core 里的写法两边共用。
	QueryType []string `json:"query_type,omitempty"`
}

// ConditionKind 是条件在表单里的样子。
type ConditionKind string

const (
	CondValues   ConditionKind = "values"   // 一组文字值
	CondOptions  ConditionKind = "options"  // 从 Options 里多选
	CondInbounds ConditionKind = "inbounds" // 若干个入站
	CondUsers    ConditionKind = "users"    // 若干个用户（5.5）
)

// Group 是 sing-box 默认规则里的条件分组：组内"或"，组间"且"。
type Group string

const (
	GroupDestination Group = "destination" // 目标地址：域名类、geosite、目标 IP 段、geoip
	GroupPort        Group = "port"        // 目标端口
	GroupSource      Group = "source"      // 来源 IP
	GroupInbound     Group = "inbound"
	GroupProtocol    Group = "protocol"
	GroupUser        Group = "user"       // sing-box 的 auth_user 自成一组
	GroupQueryType   Group = "query_type" // 只在 DNS 规则里
)

// Condition 是一个匹配条件的定义。ID 是 Match 的 json 键。
type Condition struct {
	ID       string        `json:"id"`
	Label    string        `json:"label"`
	Kind     ConditionKind `json:"kind"`
	Group    Group         `json:"group"`
	Advanced bool          `json:"advanced"` // 收进"高级"
	Hint     string        `json:"hint,omitempty"`
	Options  []string      `json:"options,omitempty"` // CondOptions 的取值
}

// Protocols 是可以按它匹配的嗅探协议，即 sing-box 1.14 路由规则 protocol 字段的全部取值。
var Protocols = []string{"http", "tls", "quic", "dns", "stun", "bittorrent", "dtls", "ssh", "rdp", "ntp"}

// condition 是一个条件的定义加上它的取值与规范化：文字值用 values 与 norm；入站与用户的值是 id，用 ids（values 为 nil）。
type condition struct {
	Condition
	values func(*Match) *[]string
	norm   func(string) (string, error)
	ids    func(*Match) *[]int64
}

func ruleValue(m rules.Match) func(string) (string, error) {
	return func(v string) (string, error) { return rules.NormalizeValue(m, v) }
}

// 域名类条件与 geosite 路由规则和 DNS 规则（dnsConditions）都有，定义只写一遍。
var (
	condDomainSuffix = condition{Condition{ID: "domain_suffix", Label: "域名后缀", Kind: CondValues, Group: GroupDestination, Hint: "含所有子域名，如 google.com"},
		func(m *Match) *[]string { return &m.DomainSuffix }, ruleValue(rules.DomainSuffix), nil}
	condDomain = condition{Condition{ID: "domain", Label: "域名", Kind: CondValues, Group: GroupDestination, Hint: "完整域名，如 example.com"},
		func(m *Match) *[]string { return &m.Domain }, ruleValue(rules.Domain), nil}
	condDomainKeyword = condition{Condition{ID: "domain_keyword", Label: "域名关键字", Kind: CondValues, Group: GroupDestination, Hint: "域名中包含的字符串，如 google"},
		func(m *Match) *[]string { return &m.DomainKeyword }, ruleValue(rules.DomainKeyword), nil}
	condGeoSite = condition{Condition{ID: "geosite", Label: "域名规则集（geosite）", Kind: CondValues, Group: GroupDestination, Hint: "Loyalsoldier/clash-rules 的域名规则集名，如 google、gfw、reject、direct"},
		func(m *Match) *[]string { return &m.GeoSite }, ruleValue(rules.Loyalsoldier), nil}
)

// conditions 按界面展示的顺序列出路由规则的全部条件；sing-box JSON 的写法在 core 的 ruleMatchers 里一条件一条（有测试盯着两边对齐）。
var conditions = []condition{
	condDomainSuffix, condDomain, condDomainKeyword, condGeoSite,
	{Condition{ID: "ip_cidr", Label: "目标 IP 段", Kind: CondValues, Group: GroupDestination, Hint: "如 10.0.0.0/8，单个地址也可以"},
		func(m *Match) *[]string { return &m.IPCIDR }, ruleValue(rules.IPCIDR), nil},
	{Condition{ID: "geoip", Label: "IP 规则集（geoip）", Kind: CondValues, Group: GroupDestination, Hint: "Loyalsoldier/geoip 的名字，如 cn、private、telegram"},
		func(m *Match) *[]string { return &m.GeoIP }, ruleValue(rules.GeoIP), nil},
	{Condition{ID: "port", Label: "目标端口", Kind: CondValues, Group: GroupPort, Hint: "单个端口如 443，或范围如 1000-2000"},
		func(m *Match) *[]string { return &m.Port }, normalizePort, nil},
	// 用户放在「基础」里：按用户分流是这类规则的主要用途。七种入站都把认证出的用户名交给路由（5.5 对 sing-box 1.14.4 逐个核实，
	// 见 inbound 的 userRouting）；停用或被配额暂停的用户不在服务端配置里，引用他们的规则只是不命中，配置照常。
	{Condition{ID: "users", Label: "用户", Kind: CondUsers, Group: GroupUser, Hint: "只匹配这些用户的连接（与其他条件之间是「且」）"}, nil, nil,
		func(m *Match) *[]int64 { return &m.Users }},
	{Condition{ID: "source_ip_cidr", Label: "来源 IP 段", Kind: CondValues, Group: GroupSource, Advanced: true, Hint: "客户端的 IP，如 203.0.113.0/24"},
		func(m *Match) *[]string { return &m.SourceIPCIDR }, ruleValue(rules.IPCIDR), nil},
	{Condition{ID: "inbound", Label: "入站", Kind: CondInbounds, Group: GroupInbound, Advanced: true, Hint: "只匹配从这些入站进来的连接"}, nil, nil,
		func(m *Match) *[]int64 { return &m.Inbound }},
	{Condition{ID: "protocol", Label: "协议（嗅探）", Kind: CondOptions, Group: GroupProtocol, Advanced: true, Options: Protocols, Hint: "sing-box 从连接内容嗅探出的协议"},
		func(m *Match) *[]string { return &m.Protocol }, normalizeProtocol, nil},
}

// RuleCatalog 是规则表单需要的全部定义：条件、动作，以及可以被引用的内置出站。
type RuleCatalog struct {
	Conditions []Condition `json:"conditions"`
	Actions    []Action    `json:"actions"`
	Builtin    []string    `json:"builtin"`
}

// DescribeRules 返回规则的字段定义。
func DescribeRules() RuleCatalog {
	return RuleCatalog{Conditions: describe(conditions), Actions: []Action{ActionRoute, ActionReject}, Builtin: []string{BuiltinDirect}}
}

func describe(conds []condition) []Condition {
	out := make([]Condition, 0, len(conds))
	for _, c := range conds {
		c := c.Condition
		c.Options = slices.Clone(c.Options)
		out = append(out, c)
	}
	return out
}

// ConditionIDs 按界面顺序返回路由规则条件的 id（core 据此按固定顺序写 sing-box 规则）。
func ConditionIDs() []string { return conditionIDs(conditions) }

func conditionIDs(conds []condition) []string {
	ids := make([]string, 0, len(conds))
	for _, c := range conds {
		ids = append(ids, c.ID)
	}
	return ids
}

// 上限：请求体本身限制在 64 KiB，这里再收住数量，免得一条规则让配置膨胀、或让规则集更新一次下载太多文件。
const (
	maxRuleNameRunes = 64
	maxRuleValues    = 1000 // 一条规则里所有条件的值加起来
	maxRuleSets      = 20   // 一条规则引用的不同规则集
	maxRules         = 200  // 全部规则
	maxAllRuleSets   = 50   // 全部规则引用的不同规则集
)

// NormalizeRule 补全默认值并校验 r：创建与编辑都走它，幂等。这里是信任边界：值原样写进 sing-box 配置与规则集文件名，
// 字符集与 rules.Normalize 一样收得很窄（复用 rules.NormalizeValue）。引用的出站与入站是否存在要查库，见 RuleService。
func NormalizeRule(r *Rule) error {
	if err := checkRuleName(&r.Name); err != nil {
		return err
	}
	switch r.Action {
	case ActionRoute:
		r.Outbound = strings.TrimSpace(r.Outbound)
		if !validTag(r.Outbound) {
			return invalid("a rule that routes to an outbound needs a valid outbound tag")
		}
	case ActionReject:
		r.Outbound = ""
	default:
		return invalid(`action must be "route" or "reject"`)
	}
	total, err := normalizeMatch(&r.Match, conditions)
	if err != nil {
		return err
	}
	if total == 0 {
		// 匹配一切的规则会让它之后的规则与兜底全部失效；要改所有流量的去向，改兜底出站。
		return invalid("a rule needs at least one condition; to change where all other traffic goes, set the final outbound instead")
	}
	return checkMatchSize(r.Match, total)
}

func checkRuleName(name *string) error {
	*name = strings.TrimSpace(*name)
	if utf8.RuneCountInString(*name) > maxRuleNameRunes || strings.ContainsFunc(*name, unicode.IsControl) {
		return invalid(fmt.Sprintf("name must be at most %d characters without control characters", maxRuleNameRunes))
	}
	return nil
}

// normalizeMatch 规范化 conds 列出的条件的值，清掉其余条件（不属于这种规则的，如路由规则里的 query_type、DNS 规则里的端口），
// 返回值的总数。空的条件变成 nil：编码时省略，同样的规则总是同样的 JSON。
func normalizeMatch(m *Match, conds []condition) (int, error) {
	var out Match
	total := 0
	for _, c := range conds {
		if c.ids != nil { // 入站、用户：值是 id，存在与否要查库（见 checkRuleRefs）
			ids := *c.ids(m)
			for _, id := range ids {
				if id <= 0 {
					return 0, invalid(fmt.Sprintf("%s %d is not a valid id", c.ID, id))
				}
			}
			if len(ids) > 0 {
				*c.ids(&out) = ids
			}
			total += len(ids)
			continue
		}
		var kept []string
		for _, v := range *c.values(m) {
			nv, err := c.norm(v)
			if err != nil {
				return 0, invalid(fmt.Sprintf("%s %q: %v", c.ID, v, err))
			}
			kept = append(kept, nv)
		}
		*c.values(&out) = kept
		total += len(kept)
	}
	*m = out
	return total, nil
}

// checkMatchSize 收住一条规则的规模（值与规则集的个数）。
func checkMatchSize(m Match, total int) error {
	switch {
	case total > maxRuleValues:
		return invalid(fmt.Sprintf("a rule has at most %d values in all", maxRuleValues))
	case len(setsOf(m)) > maxRuleSets:
		return invalid(fmt.Sprintf("a rule uses at most %d different rule sets", maxRuleSets))
	}
	return nil
}

// Sets 是规则引用的规则集（geosite 在前，geoip 在后，按出现顺序，不重复）。
func (r Rule) Sets() []rules.Set { return setsOf(r.Match) }

func setsOf(m Match) []rules.Set {
	var out []rules.Set
	for _, s := range []struct {
		kind  rules.Match
		names []string
	}{{rules.Loyalsoldier, m.GeoSite}, {rules.GeoIP, m.GeoIP}} {
		for _, n := range s.names {
			if set := (rules.Set{Kind: s.kind, Name: n}); !slices.Contains(out, set) {
				out = append(out, set)
			}
		}
	}
	return out
}

// Label 是给人看的规则描述，pos 是它在列表里的位置（从 0 起），引用保护的 409 信息里用它。
func (r Rule) Label(pos int) string {
	if r.Name == "" {
		return fmt.Sprintf("route rule %d", pos+1)
	}
	return fmt.Sprintf("route rule %d (%q)", pos+1, r.Name)
}

func normalizeProtocol(v string) (string, error) {
	v = strings.ToLower(strings.TrimSpace(v))
	if !slices.Contains(Protocols, v) {
		return "", errors.New("not a protocol sing-box can sniff (" + strings.Join(Protocols, ", ") + ")")
	}
	return v, nil
}

// normalizePort 接受 443、1000-2000 与 sing-box 的 1000:2000 写法，存成 443 或 1000-2000；首尾相同的范围就是单个端口。
func normalizePort(v string) (string, error) {
	v = strings.TrimSpace(v)
	lo, hi, isRange := strings.Cut(strings.ReplaceAll(v, ":", "-"), "-")
	if !isRange {
		hi = lo
	}
	a, errA := parsePort(lo)
	b, errB := parsePort(hi)
	switch {
	case errA != nil || errB != nil:
		return "", errors.New("a port is 1-65535, a range is like 1000-2000")
	case a > b:
		return "", errors.New("a port range must go from low to high")
	case a == b:
		return strconv.Itoa(a), nil
	}
	return fmt.Sprintf("%d-%d", a, b), nil
}

func parsePort(s string) (int, error) {
	p, err := strconv.Atoi(s)
	if err != nil || p < 1 || p > 65535 || s != strconv.Itoa(p) { // 不收 +443、0443 这类写法
		return 0, errors.New("bad port")
	}
	return p, nil
}

// ErrRuleNotFound 表示没有这条规则。
var ErrRuleNotFound = errors.New("route rule not found")
