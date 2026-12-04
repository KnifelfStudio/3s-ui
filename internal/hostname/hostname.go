// Package hostname 判断一个字符串能不能当作"主机名或 IP"写进分享链接与订阅。
// 全局的节点地址（settings）与入站自己的节点地址（inbound）共用这一条规则。
package hostname

import (
	"net"
	"regexp"
	"strings"
)

// 主机名：点分的标签，每段 1–63 个字母数字或连字符，不以连字符开头结尾。不接受非 ASCII（要写 punycode）：
// 客户端各有各的处理，链接里放原样的 IDN 不可靠。
var label = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)

// Valid 报告 h 是不是合法的主机名或 IP（不带协议、端口、路径，也不带首尾空白）。
func Valid(h string) bool {
	if net.ParseIP(h) != nil {
		return true
	}
	if len(h) > 253 {
		return false
	}
	for _, l := range strings.Split(h, ".") {
		if !label.MatchString(l) {
			return false
		}
	}
	return true
}
