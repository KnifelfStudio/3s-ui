package subscription

import "strings"

// formatNames 是 ?format= 参数认的名字（小写）。别名只收常见写法；认不出的值不报错，见 pickFormat。
var formatNames = map[string]format{
	"sing-box": formatSingBox,
	"singbox":  formatSingBox,
	"clash":    formatClash,
	"v2ray":    formatV2Ray,
}

// clientAgents 是 User-Agent 到格式的对照表，增补客户端只改这里。匹配是对小写 UA 做子串包含，
// 自上而下第一条命中的生效，所以顺序有意义：UA 同时带多个名字的要放在前面。
// UA 取自各客户端的实际行为（未在真实客户端上逐个验证）：
//   - Hiddify：`HiddifyNext/… like ClashMeta v2ray sing-box`，同时含 clash 与 sing-box，原生吃 sing-box 格式，必须排在 clash 前面
//   - sing-box 内核与 SFA/SFI/SFM/SFT：`sing-box 1.x`、`SFA/1.x (…; sing-box 1.x…)`
//   - v2rayN/v2rayNG：`v2rayN/7.x`、`v2rayNG/1.x`
//   - Clash 系：`clash-verge/v…`、`mihomo/…`、`clash.meta`、`ClashMetaForAndroid/…`、`ClashforWindows/…`、`Stash/… Clash/…`、`FlClash/…`、`ClashX/…`
var clientAgents = []struct {
	contains string
	format   format
}{
	{"hiddify", formatSingBox},
	{"sing-box", formatSingBox},
	{"sfa/", formatSingBox},
	{"sfi/", formatSingBox},
	{"sfm/", formatSingBox},
	{"sft/", formatSingBox},
	{"v2ray", formatV2Ray}, // v2rayN、v2rayNG；Hiddify 的 UA 也带 v2ray，已在上面先命中
	{"clash", formatClash}, // Verge、Meta、Meta for Android、CFW、Stash、ClashX 都含 clash
	{"mihomo", formatClash},
	{"stash", formatClash},
}

// defaultFormat 是浏览器、curl 与认不出的客户端得到的格式：Clash Meta 是本项目的主力客户端，
// 一些 Clash 系客户端的 UA 也千奇百怪（拿不到名字），认不出时给它最可能是对的。sing-box 系客户端的 UA 都带名字，不靠默认。
const defaultFormat = formatClash

// pickFormat 决定一次拉取的输出格式：?format= 参数优先，其次按 UA，最后默认。
// 参数写错不报 400：报错的话，"令牌有效但格式写错"与"令牌无效"会得到不同的响应，令牌是否存在就能被探测；
// 所以认不出的参数当作没给，照常走 UA。
func pickFormat(param, userAgent string) format {
	if f, ok := formatNames[strings.ToLower(strings.TrimSpace(param))]; ok {
		return f
	}
	ua := strings.ToLower(userAgent)
	for _, c := range clientAgents {
		if strings.Contains(ua, c.contains) {
			return c.format
		}
	}
	return defaultFormat
}
