package rules

import "slices"

// Loyalsoldier 是 Set.Kind 的一个取值：Loyalsoldier/clash-rules 的规则集。上游只有 yaml 文本一种格式，
// 名字是固定的十三个（见 catalog）；sing-box 的 srs 由面板从 yaml 生成（见 Updater）。
const Loyalsoldier Match = "loyalsoldier"

// LoyalsoldierUpstream 是 Loyalsoldier 规则集的来源：每个规则集一个 <名>.txt（yaml 文本）。
// 写死在代码里：要换来源就改这里。
const LoyalsoldierUpstream = "https://raw.githubusercontent.com/Loyalsoldier/clash-rules/release/"

// LoyalsoldierBehavior 返回规则集 name 的 mihomo behavior；不是已知的规则集时 ok 为 false。
func LoyalsoldierBehavior(name string) (behavior string, ok bool) {
	for _, c := range catalog {
		if c.Name == name {
			return c.Behavior, true
		}
	}
	return "", false
}

// IsDomainSet 报告 Loyalsoldier 规则集 name 是不是按域名匹配的（其余是网段或进程名）。
func IsDomainSet(name string) bool {
	b, _ := LoyalsoldierBehavior(name)
	return b == "domain"
}

// domainSetNames 是按域名匹配的 Loyalsoldier 规则集名，按字母序（用在错误提示里）。
func domainSetNames() []string {
	var out []string
	for _, c := range catalog {
		if c.Behavior == "domain" {
			out = append(out, c.Name)
		}
	}
	slices.Sort(out)
	return out
}
