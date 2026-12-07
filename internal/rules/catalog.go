package rules

import "slices"

// CatalogItem 是 Loyalsoldier 规则集目录里的一项：管理员能加进分流表的规则集。
type CatalogItem struct {
	Name     string `json:"name"`
	Behavior string `json:"behavior"` // mihomo 的 behavior：domain | ipcidr | classical
	Target   Target `json:"target"`   // 添加时的默认去向
}

// catalog 是已知的规则集（见 Loyalsoldier/clash-rules 的 README）。顺序就是界面里列出的顺序：
// 默认表引用的在前、按默认表的顺序，其余（gfw、tld-not-cn）接着，网段类最后。
// 默认去向与 Table() 一致（测试盯着）；表里没有的 gfw、tld-not-cn 是"被墙的域名"，默认走代理。
var catalog = []CatalogItem{
	{"applications", "classical", Direct}, // PROCESS-NAME 一类的规则，只有桌面端有意义
	{"private", "domain", Direct},
	{"reject", "domain", Reject},
	{"icloud", "domain", Direct},
	{"apple", "domain", Direct},
	{"google", "domain", Proxy},
	{"proxy", "domain", Proxy},
	{"direct", "domain", Direct},
	{"gfw", "domain", Proxy},
	{"tld-not-cn", "domain", Proxy},
	{"lancidr", "ipcidr", Direct},
	{"cncidr", "ipcidr", Direct},
	{"telegramcidr", "ipcidr", Proxy},
}

// Catalog 返回规则集目录，每次一份新的。
func Catalog() []CatalogItem { return slices.Clone(catalog) }
