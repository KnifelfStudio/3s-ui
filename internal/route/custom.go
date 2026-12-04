package route

import (
	"context"
	"fmt"
	"strings"
)

// SettingCustomRules 是 settings 里自定义规则的键（设置页「核心模板」里的「自定义规则」）：Clash 规则语法的文本，缺失或空表示没有。
const SettingCustomRules = "route.custom_rules"

// MaxCustomRulesBytes 是自定义规则文本的上限。理由同 core.MaxTemplateBytes：JSON 请求体上限 64 KiB，转义后会变长。
const MaxCustomRulesBytes = 32 << 10

// clashTypes 是支持的 Clash 规则类型 → 写进 Match 的哪个字段。只收 Match 表达得了的目标、来源与端口条件；
// PROCESS-NAME、AND/OR 之类在服务端没有意义或 Match 表达不了，拒绝而不是悄悄忽略。MATCH 不收：改兜底出站。
var clashTypes = map[string]func(*Match) *[]string{
	"DOMAIN":         func(m *Match) *[]string { return &m.Domain },
	"DOMAIN-SUFFIX":  func(m *Match) *[]string { return &m.DomainSuffix },
	"DOMAIN-KEYWORD": func(m *Match) *[]string { return &m.DomainKeyword },
	"GEOSITE":        func(m *Match) *[]string { return &m.GeoSite },
	"IP-CIDR":        func(m *Match) *[]string { return &m.IPCIDR },
	"IP-CIDR6":       func(m *Match) *[]string { return &m.IPCIDR },
	"GEOIP":          func(m *Match) *[]string { return &m.GeoIP },
	"SRC-IP-CIDR":    func(m *Match) *[]string { return &m.SourceIPCIDR },
	"DST-PORT":       func(m *Match) *[]string { return &m.Port },
}

// ParseCustomRules 把 Clash 语法的规则（一行一条：类型,值,策略[,no-resolve]）解析成路由规则，按行的顺序，排在面板的路由规则之前。
// 空行与 # 开头的注释跳过；行首的 "- " 去掉，从 Clash 配置的 rules: 里整段粘贴也能用。策略 DIRECT 是内置直连、
// REJECT/REJECT-DROP 是拒绝，其余按出站 tag（区分大小写）。no-resolve 接受但不起作用：是否为 IP 条件解析域名由 core 统一决定。
// 规则的 ID 是负的行号、Name 说明行号，core 的跳过日志与引用保护的 409 据此指出是哪一行。
// ponytail: 一行一条 sing-box 规则，不合并相邻同去向的行；行多到影响匹配速度再合并。
func ParseCustomRules(text string) ([]Rule, error) {
	if len(text) > MaxCustomRulesBytes {
		return nil, invalid(fmt.Sprintf("custom rules are at most %d KiB", MaxCustomRulesBytes>>10))
	}
	var out []Rule
	for i, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "- "))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		r, err := parseClashRule(line)
		if err != nil {
			return nil, invalid(fmt.Sprintf("custom rules line %d: %v", i+1, err))
		}
		r.ID, r.Name, r.Enabled = -int64(i+1), fmt.Sprintf("custom rule (line %d)", i+1), true
		out = append(out, r)
	}
	return out, nil
}

func parseClashRule(line string) (Rule, error) {
	f := strings.Split(line, ",")
	for i := range f {
		f[i] = strings.TrimSpace(f[i])
	}
	if len(f) < 3 || len(f) > 4 || (len(f) == 4 && f[3] != "no-resolve") {
		return Rule{}, fmt.Errorf("%q is not TYPE,VALUE,POLICY[,no-resolve]", line)
	}
	field, ok := clashTypes[strings.ToUpper(f[0])]
	if !ok {
		return Rule{}, fmt.Errorf("unsupported rule type %q", f[0])
	}
	var r Rule
	*field(&r.Match) = []string{f[1]}
	switch policy := f[2]; strings.ToUpper(policy) {
	case "DIRECT":
		r.Action, r.Outbound = ActionRoute, BuiltinDirect
	case "REJECT", "REJECT-DROP":
		r.Action = ActionReject
	default:
		if !validTag(policy) {
			return Rule{}, fmt.Errorf("%q is not an outbound tag", policy)
		}
		r.Action, r.Outbound = ActionRoute, policy
	}
	if _, err := normalizeMatch(&r.Match, conditions); err != nil {
		return Rule{}, err
	}
	return r, nil
}

// customRules 读出并解析已保存的自定义规则（保存时校验过）。
func customRules(ctx context.Context, st RuleStore) ([]Rule, error) {
	text, err := st.CustomRules(ctx)
	if err != nil {
		return nil, err
	}
	return ParseCustomRules(text)
}

// CustomRules 返回已保存的自定义规则文本；没有时是空串。
func (s *RuleService) CustomRules(ctx context.Context) (string, error) {
	return s.cfg.Store.Rules().CustomRules(ctx)
}

// SetCustomRules 整体替换自定义规则并返回保存后的文本（去掉首尾空白）。与面板规则一样在事务里核对引用的出站存在、
// 规则集总数不超限，然后改库并应用；内容没变不碰核心。
func (s *RuleService) SetCustomRules(ctx context.Context, text string) (string, error) {
	text = strings.TrimSpace(text)
	custom, err := ParseCustomRules(text)
	if err != nil {
		return "", err
	}
	cur, err := s.CustomRules(ctx)
	if err != nil || cur == text {
		return text, err
	}
	err = s.write(ctx, func(st Store) error {
		all, err := st.Rules().List(ctx)
		if err != nil {
			return err
		}
		for _, r := range custom {
			if r.Action != ActionRoute {
				continue
			}
			if err := outboundExists(ctx, st, r.Outbound); err != nil {
				return invalid(fmt.Sprintf("%s: %v", r.Name, err))
			}
		}
		if n := len(allSets(append(all, custom...))); n > maxAllRuleSets {
			return invalid(fmt.Sprintf("route rules use at most %d different rule sets in all, this would make %d", maxAllRuleSets, n))
		}
		return st.Rules().SetCustomRules(ctx, text)
	})
	if err != nil {
		return "", err
	}
	return text, nil
}
