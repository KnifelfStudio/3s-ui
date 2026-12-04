package subscription

import (
	"encoding/base64"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/knifelf/3s-ui/internal/user"
)

// updateIntervalHours 是 Profile-Update-Interval（单位小时）：客户端据此决定多久重新拉一次订阅。
const updateIntervalHours = 24

// responseHeaders 是订阅响应里与内容格式无关的那几个头，三种客户端读法相同。
//
//   - Subscription-Userinfo：事实标准，`upload/download/total` 单位字节，`expire` 是 Unix 秒。
//     不限量、不过期都写 0（3x-ui、Marzban 同此，Clash Verge、mihomo、Loon 把 0 当作"无限"）；四个键总是都写，
//     免得个别客户端因缺键而不显示。已用量按本周期算，已到重置日但还没被清零的累计按零报。
//   - Profile-Update-Interval：小时。
//   - Profile-Title 与 Content-Disposition：配置名（用户名）。前者 sing-box 系/Hiddify 读，后者 Clash Verge、mihomo 读。
func responseHeaders(u user.User, p user.Period, now time.Time, loc *time.Location) map[string]string {
	up, down := p.Up, p.Down
	if user.Evaluate(u, p, now, loc).Reset {
		up, down = 0, 0
	}
	var expire int64
	if u.ExpiresAt != nil {
		expire = u.ExpiresAt.Unix()
	}
	return map[string]string{
		"Subscription-Userinfo":   "upload=" + i64(up) + "; download=" + i64(down) + "; total=" + i64(u.QuotaBytes) + "; expire=" + i64(expire),
		"Profile-Update-Interval": strconv.Itoa(updateIntervalHours),
		"Profile-Title":           profileTitle(u.Name),
		"Content-Disposition":     "attachment; filename*=UTF-8''" + rfc5987(u.Name),
	}
}

func i64(n int64) string { return strconv.FormatInt(n, 10) }

// profileName 是配置名：用户名，去掉首尾空白；空的（用户名不会空，防御）给个固定名。
func profileName(name string) string {
	if name = strings.TrimSpace(name); name != "" {
		return name
	}
	return "subscription"
}

// profileTitle 只在名字是纯可打印 ASCII 时原样写，否则用 `base64:` 前缀（Hiddify 与 sing-box 系客户端的约定），
// 这样头里永远不会出现换行、控制字符或非 ASCII 字节。
func profileTitle(name string) string {
	name = profileName(name)
	for i := 0; i < len(name); i++ {
		if name[i] < 0x20 || name[i] > 0x7e {
			return "base64:" + base64.StdEncoding.EncodeToString([]byte(name))
		}
	}
	return name
}

// rfc5987 按 RFC 5987 对 filename* 的值做百分号编码：只有字母数字与 -_.~ 原样保留，其余（含空格、引号、分号、
// 换行）都编码，所以名字再恶意也跳不出这个参数。无效 UTF-8 先替换成 U+FFFD。
func rfc5987(name string) string {
	name = profileName(name)
	if !utf8.ValidString(name) {
		name = strings.ToValidUTF8(name, "�")
	}
	return strings.ReplaceAll(url.QueryEscape(name), "+", "%20")
}
