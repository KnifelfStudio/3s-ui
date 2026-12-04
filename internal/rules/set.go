// Package rules 是订阅里的分流：写死的分流表（Table，取自 Loyalsoldier/clash-rules）与它引用的规则集的本地缓存和每日更新。
// 这是写进订阅、由客户端执行的分流，与 sing-box 服务端的路由无关（服务端的路由规则也用这里缓存的规则集）。
// 分流表只用与客户端格式无关的表示，怎样写成 sing-box、Clash 的配置由 subscription 的各渲染器决定。
package rules

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
)

// Match 是规则按什么匹配。
type Match string

const (
	Domain        Match = "domain"         // 完整域名
	DomainSuffix  Match = "domain_suffix"  // 域名本身及其子域名
	DomainKeyword Match = "domain_keyword" // 域名里含这个词
	IPCIDR        Match = "ip_cidr"        // 目标 IP 在网段内
	GeoIP         Match = "geoip"          // 规则集：IP 列表，值是 Loyalsoldier/geoip 的名字（如 cn、telegram）
	// Loyalsoldier（loyalsoldier.go）也是 Match：值是 Loyalsoldier/clash-rules 的域名规则集名（如 google、gfw），服务端路由规则的 geosite 条件用它。
)

// Target 是命中之后怎么走。
type Target string

const (
	Proxy  Target = "proxy"  // 订阅里的节点选择组
	Direct Target = "direct" // 直连
	Reject Target = "reject" // 拒绝
)

var (
	// 主机名：点分的标签，标签里是字母数字、连字符与下划线（有些 CDN 域名带下划线），首尾不是连字符；单个标签也行（后缀规则写 cn 就是整个顶级域）。
	hostnameRe = regexp.MustCompile(`^([a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?\.)*[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?$`)
	keywordRe  = regexp.MustCompile(`^[a-z0-9_.-]{1,64}$`)
	// geoip 规则集名就是上游的文件名。不许有点和斜杠：
	// 它会拼进缓存的文件名与下载地址，也会出现在 Clash 的逗号分隔行里。
	setNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9!@_-]{0,63}$`)
)

// NormalizeValue 规范化一个按 m 匹配的值（小写、去掉后缀前面的点、网段取规范写法），不合法时返回错误。
// 服务端的路由规则（route 包）用它校验：值原样进 sing-box 配置与规则集文件名，所以字符集收得很窄。
func NormalizeValue(m Match, v string) (string, error) {
	v = strings.ToLower(strings.TrimSpace(v))
	switch m {
	case Domain, DomainSuffix:
		if m == DomainSuffix {
			v = strings.TrimPrefix(v, ".") // 习惯写法 .example.com 也表示后缀
		}
		if len(v) > 253 || !hostnameRe.MatchString(v) {
			return "", errors.New("not a valid domain name (internationalized names need the xn-- form)")
		}
	case DomainKeyword:
		if !keywordRe.MatchString(v) {
			return "", errors.New("a keyword is 1-64 characters of a-z 0-9 . _ -")
		}
	case IPCIDR:
		p, err := netip.ParsePrefix(v)
		if err != nil {
			a, aerr := netip.ParseAddr(v) // 单个地址也收，当作只含它的网段
			if aerr != nil {
				return "", errors.New("not an IP address or CIDR")
			}
			p = netip.PrefixFrom(a, a.BitLen())
		}
		v = p.Masked().String()
	case Loyalsoldier:
		if !IsDomainSet(v) {
			return "", fmt.Errorf("not a domain rule set; one of %s", strings.Join(domainSetNames(), ", "))
		}
	case GeoIP:
		if !setNameRe.MatchString(v) {
			return "", errors.New("a rule set name is 1-64 characters of a-z 0-9 ! @ _ -")
		}
	default:
		return "", fmt.Errorf("unknown match %q", m)
	}
	return v, nil
}

// Set 是一个规则集：Loyalsoldier 的一个域名/网段列表，或 Loyalsoldier/geoip 的一个国家或服务的 IP 段。
type Set struct {
	Kind Match // Loyalsoldier 或 GeoIP
	Name string
}

// Tag 是规则集在配置里的名字（loyalsoldier-google），也是缓存文件名的主干。
func (s Set) Tag() string { return string(s.Kind) + "-" + s.Name }

// File 是规则集在格式 f 下的文件名，缓存与订阅里的下载地址都用它。
func (s Set) File(f Format) string { return s.Tag() + "." + string(f) }

// Format 是规则集文件的格式，也是它的扩展名。带分流的两种客户端各用一种。
type Format string

const (
	SRS  Format = "srs"  // sing-box 的二进制规则集
	YAML Format = "yaml" // Loyalsoldier 规则集的 yaml 文本（payload 列表），原样给 Clash，只有 Loyalsoldier 种类用
)

// ParseFile 是 Set.File 的反向：从文件名（订阅里下载地址的最后一段）认出规则集与格式。认不出时 ok 为 false。
// 只认 Loyalsoldier 的已知名字与它的两种文件（yaml、srs）：不在表里的（包括任何带路径的）都当作不存在，
// geoip 的 srs 只给服务端用，不提供给客户端。认得出的名字只含 setNameRe 的字符，拼进缓存目录不会越界。
func ParseFile(name string) (s Set, f Format, ok bool) {
	stem, ext, found := strings.Cut(name, ".")
	if !found {
		return Set{}, "", false
	}
	kind, setName, found := strings.Cut(stem, "-")
	f = Format(ext)
	s = Set{Match(kind), setName}
	if _, known := LoyalsoldierBehavior(setName); !found || s.Kind != Loyalsoldier || !known {
		return Set{}, "", false
	}
	if !slices.Contains(formatsFor(s), f) {
		return Set{}, "", false
	}
	return s, f, true
}
