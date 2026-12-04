package route

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"
)

// DNS（5.3）放在 route 包里而不是单独的包：DNS 服务器经 detour 引用出站、出站被删除或改名时要知道有没有 DNS 服务器在用它，
// 两边的引用检查必须在同一个事务里看到对方；tag 规则、字段定义（Field）、条件的规范化、重排的核对也与出站和路由规则共用。
// 拆成两个包要么互相引用成环，要么把这些再写一遍。这里同样只表达"用户想要什么"，sing-box 的 JSON 由 core 生成。

// DNSType 是用户能建的 DNS 服务器类型：只收服务端实用的几种（sing-box 1.12 起带 type 的新格式）。
// 本机解析器（local）以内置服务器 BuiltinLocal 提供，不在库里；FakeIP 由 DNS 设置开关，也是内置的（FakeIPServer）。
type DNSType string

const (
	DNSHTTPS DNSType = "https" // DoH
	DNSTLS   DNSType = "tls"   // DoT
	DNSUDP   DNSType = "udp"
	DNSTCP   DNSType = "tcp"
)

// DNSTypes 按界面展示的顺序返回用户能建的类型。
func DNSTypes() []DNSType { return []DNSType{DNSHTTPS, DNSTLS, DNSUDP, DNSTCP} }

const (
	// BuiltinLocal 是内置的本机解析器（sing-box 的 local：系统的 DNS 设置），不在库里、不能改删，是没设置过时的兜底服务器。
	// 它与没有 dns 一节时 sing-box 自己用的解析器相同，所以只有它时配置里根本没有 dns 一节（见 core 的 buildDNS）。
	BuiltinLocal = "local"
	// FakeIPServer 是 FakeIP 开启时内置的 fakeip 服务器的 tag，DNS 规则可以把查询交给它。
	FakeIPServer = "fakeip"
)

// DNSServer 是一个上游 DNS 服务器。Tag 是它在 sing-box 里的标签，也是 DNS 规则、兜底与其他服务器的 domain_resolver 引用它的名字。
type DNSServer struct {
	ID        int64      `json:"id"`
	Tag       string     `json:"tag"`
	Type      DNSType    `json:"type"`
	Options   DNSOptions `json:"options"`
	CreatedAt time.Time  `json:"created_at"`
}

// DNSOptions 是各类型的参数，不适用的字段在规范化时清掉；哪种类型有哪些字段只在 dnsSpecs 里写一遍。
type DNSOptions struct {
	Server     string `json:"server,omitempty"`
	Port       int    `json:"port,omitempty"`
	Path       string `json:"path,omitempty"`        // https
	ServerName string `json:"server_name,omitempty"` // tls、https 的 SNI，空即服务器地址
	// Detour 是经哪个出站连到这个服务器（如经代理访问被墙的 DoH），空即直连。
	Detour string `json:"detour,omitempty"`
	// DomainResolver 是解析这个服务器自己域名的 DNS 服务器 tag：服务器是域名时必填（鸡生蛋），是 IP 时清掉。
	DomainResolver string `json:"domain_resolver,omitempty"`
}

// KindDNSServer 是字段的一种：另一个 DNS 服务器的 tag（可空）。
const KindDNSServer FieldKind = "dns_server"

type dnsSpec struct {
	name   string
	port   int // 缺省端口
	fields []Field
}

var (
	dnsFieldServer   = Field{ID: "server", Label: "服务器", Kind: KindText, Required: true, Hint: "IP 地址最省事；写域名要在「高级」里指定解析它的服务器"}
	dnsFieldDetour   = Field{ID: "detour", Label: "经由出站", Kind: KindOutbound, Advanced: true, Hint: "经这个出站连到 DNS 服务器，留空即直连"}
	dnsFieldResolver = Field{ID: "domain_resolver", Label: "解析服务器地址用", Kind: KindDNSServer, Advanced: true, Hint: "服务器写的是域名时必填：用哪个 DNS 服务器解析它"}
	dnsFieldSNI      = Field{ID: "server_name", Label: "TLS 服务器名（SNI）", Kind: KindText, Advanced: true, Hint: "留空即服务器地址；证书一律校验"}
)

func dnsPort(p int) Field {
	return Field{ID: "port", Label: "端口", Kind: KindNumber, Hint: fmt.Sprint(p)}
}

// dnsSpecs 一类型一条；sing-box JSON 的写法在 core 的 dnsKinds 里另加一条（有测试盯着两边对齐）。
var dnsSpecs = map[DNSType]dnsSpec{
	DNSHTTPS: {name: "DoH（HTTPS）", port: 443, fields: []Field{dnsFieldServer, dnsPort(443),
		{ID: "path", Label: "路径", Kind: KindText, Advanced: true, Hint: defaultDoHPath}, dnsFieldSNI, dnsFieldDetour, dnsFieldResolver}},
	DNSTLS: {name: "DoT（TLS）", port: 853, fields: []Field{dnsFieldServer, dnsPort(853), dnsFieldSNI, dnsFieldDetour, dnsFieldResolver}},
	DNSUDP: {name: "UDP", port: 53, fields: []Field{dnsFieldServer, dnsPort(53), dnsFieldDetour, dnsFieldResolver}},
	DNSTCP: {name: "TCP", port: 53, fields: []Field{dnsFieldServer, dnsPort(53), dnsFieldDetour, dnsFieldResolver}},
}

const defaultDoHPath = "/dns-query"

// DNSTypeInfo 是一种 DNS 服务器类型的字段定义。
type DNSTypeInfo struct {
	Type   DNSType `json:"type"`
	Name   string  `json:"name"`
	Fields []Field `json:"fields"`
}

// DNSCatalog 是服务器表单需要的全部定义：各类型的字段，以及不在列表里、可以被引用的内置服务器。
type DNSCatalog struct {
	Builtin []string      `json:"builtin"`
	Types   []DNSTypeInfo `json:"types"`
}

// DescribeDNS 按界面展示的顺序返回所有类型的字段定义。
func DescribeDNS() DNSCatalog {
	types := make([]DNSTypeInfo, 0, len(dnsSpecs))
	for _, t := range DNSTypes() {
		types = append(types, DNSTypeInfo{Type: t, Name: dnsSpecs[t].name, Fields: slices.Clone(dnsSpecs[t].fields)})
	}
	return DNSCatalog{Builtin: []string{BuiltinLocal}, Types: types}
}

// dnsPathRe 是 RFC 3986 的路径字符（不含查询串与片段）：路径原样拼进 DoH 的请求地址。
var dnsPathRe = regexp.MustCompile(`^/[A-Za-z0-9._~%!$&'()*+,;=:@/-]{0,255}$`)

// NormalizeDNSServer 补全默认值并校验 s，幂等。引用（detour 的出站、domain_resolver 的服务器）是否存在、有没有环要查库，见 DNSService。
func NormalizeDNSServer(s *DNSServer) error {
	sp, ok := dnsSpecs[s.Type]
	if !ok {
		return invalid(fmt.Sprintf("unsupported DNS server type %q", s.Type))
	}
	s.Tag = strings.TrimSpace(s.Tag)
	switch {
	case !validTag(s.Tag):
		return invalid("tag must be 1-32 characters of lowercase letters, digits, - and _, starting with a letter or digit")
	case s.Tag == BuiltinLocal || s.Tag == FakeIPServer:
		return invalid(fmt.Sprintf("tag %q is reserved", s.Tag))
	}
	if err := keepFields(&s.Options, sp.fields); err != nil {
		return err
	}
	o := &s.Options
	host, err := normalizeHost(o.Server)
	if err != nil {
		return err
	}
	o.Server = host
	if o.Port == 0 {
		o.Port = sp.port
	}
	if o.Port < 1 || o.Port > 65535 {
		return invalid("port must be between 1 and 65535")
	}
	if s.Type == DNSHTTPS {
		if o.Path == "" {
			o.Path = defaultDoHPath
		}
		if !dnsPathRe.MatchString(o.Path) {
			return invalid("path must start with / and contain only URL path characters (no query or fragment)")
		}
	}
	if o.ServerName != "" {
		if o.ServerName, err = normalizeHost(o.ServerName); err != nil || isIP(o.ServerName) {
			return invalid("server name must be a host name")
		}
	}
	switch {
	case o.Detour == BuiltinDirect:
		// sing-box 拒绝把空的直连出站当作 detour（启动时才报）；留空本来就是直连。
		return invalid("leave the detour empty to connect directly")
	case o.Detour != "" && !validTag(o.Detour):
		return invalid(fmt.Sprintf("detour %q is not a valid outbound tag", o.Detour))
	}
	if isIP(o.Server) {
		o.DomainResolver = "" // IP 不用解析
	} else if o.DomainResolver == "" {
		// 没有它 sing-box 就用兜底服务器解析，兜底若正是它自己就成了鸡生蛋；实测 check 不查，所以这里要求写明。
		return invalid("a DNS server given by domain name needs a domain resolver: the DNS server that resolves its address (or use an IP address)")
	}
	switch {
	case o.DomainResolver == FakeIPServer:
		return invalid("the domain resolver cannot be the FakeIP server")
	case o.DomainResolver != "" && !validTag(o.DomainResolver):
		return invalid(fmt.Sprintf("domain resolver %q is not a valid DNS server tag", o.DomainResolver))
	}
	return nil
}

func isIP(h string) bool { _, err := netip.ParseAddr(h); return err == nil }

// SettingDNS 是 settings 里 DNS 全局设置的键：整体存成一个 JSON 值，写入即原子（同 cert.acme）。缺失即 DefaultDNSSettings。
const SettingDNS = "dns.settings"

// Strategies 是 sing-box dns.strategy 的取值（空即 sing-box 的缺省：A 与 AAAA 都查）。
var Strategies = []string{"prefer_ipv4", "prefer_ipv6", "ipv4_only", "ipv6_only"}

// DNSSettings 是 DNS 的全局设置。没有 independent_cache：sing-box 1.14 已弃用它（1.16 删除）。
type DNSSettings struct {
	// Final 是兜底服务器：没有 DNS 规则命中的查询、以及出站连接域名目标时（route.default_domain_resolver）用它。
	Final string `json:"final"`
	// Strategy 是缺省的解析策略，空即 A 与 AAAA 都查。
	Strategy string `json:"strategy"`
	// HijackDNS 接管客户端经代理发来的明文 DNS 查询（嗅探出 dns 协议的连接），由 sing-box 按 DNS 规则应答。
	// FakeIP 只对这些查询起作用：面板内部的解析（路由规则的 resolve、出站连接域名）不会拿到假地址（sing-box 跳过 fakeip 规则）。
	HijackDNS bool   `json:"hijack_dns"`
	FakeIP    FakeIP `json:"fakeip"`
}

// FakeIP 是内置 fakeip 服务器的设置。开启时为接管的查询分配假地址，客户端连到假地址时 sing-box 换回域名再路由。
type FakeIP struct {
	Enabled    bool   `json:"enabled"`
	Inet4Range string `json:"inet4_range"`
	Inet6Range string `json:"inet6_range"`
}

// 地址段的缺省值是 sing-box 文档里的惯例：198.18.0.0/15 是保留给测试的网段，fc00::/18 在 ULA 里，两者都不会是真实目标。
const (
	DefaultFakeIP4 = "198.18.0.0/15"
	DefaultFakeIP6 = "fc00::/18"
)

// DefaultDNSSettings 是没有保存过时的设置：本机解析器兜底、其余都关。与它相同的设置不生成 dns 一节。
func DefaultDNSSettings() DNSSettings {
	return DNSSettings{Final: BuiltinLocal, FakeIP: FakeIP{Inet4Range: DefaultFakeIP4, Inet6Range: DefaultFakeIP6}}
}

// NormalizeDNSSettings 补全默认值并校验 v，幂等。兜底服务器是否存在、关 FakeIP 时有没有规则在用它要查库，见 DNSService。
func NormalizeDNSSettings(v *DNSSettings) error {
	v.Final = strings.TrimSpace(v.Final)
	if v.Final == "" {
		v.Final = BuiltinLocal
	}
	switch {
	case !validTag(v.Final):
		return invalid("final must be a DNS server tag")
	case v.Final == FakeIPServer:
		// sing-box 拒绝（"default server cannot be fakeip"），而且出站解析域名时会拿到假地址。
		return invalid("the final DNS server cannot be the FakeIP server")
	case v.Strategy != "" && !slices.Contains(Strategies, v.Strategy):
		return invalid(fmt.Sprintf("strategy must be empty or one of %s", strings.Join(Strategies, ", ")))
	case v.FakeIP.Enabled && !v.HijackDNS:
		return invalid("FakeIP only answers DNS queries that sing-box takes over: turn on hijacking client DNS first")
	}
	f := &v.FakeIP
	for _, r := range []struct {
		name     string
		v        *string
		def      string
		v4       bool
		min, max int
	}{{"inet4_range", &f.Inet4Range, DefaultFakeIP4, true, 8, 24}, {"inet6_range", &f.Inet6Range, DefaultFakeIP6, false, 8, 120}} {
		if strings.TrimSpace(*r.v) == "" {
			*r.v = r.def
		}
		p, err := netip.ParsePrefix(strings.TrimSpace(*r.v))
		if err != nil || p.Addr().Zone() != "" || p.Addr().Is4() != r.v4 || p.Addr().Is4In6() || p.Bits() < r.min || p.Bits() > r.max {
			return invalid(fmt.Sprintf("FakeIP %s must be an IPv%s range between /%d and /%d, like %s", r.name, map[bool]string{true: "4", false: "6"}[r.v4], r.min, r.max, r.def))
		}
		// 假地址会盖住段里的真实地址，所以不许回环、未指定、组播这类会撞上本机行为的网段。
		if a := p.Masked().Addr(); a.IsLoopback() || a.IsUnspecified() || a.IsMulticast() || a.IsLinkLocalUnicast() {
			return invalid(fmt.Sprintf("FakeIP %s must not be a loopback, link-local, multicast or unspecified range", r.name))
		}
		*r.v = p.Masked().String()
	}
	return nil
}

// presetServers 与 presetSettings 是"推荐默认值"（DNSService.ApplyPreset）：两个公共加密解析器加内置的本机解析器。
// 服务器都写 IP：域名的话还得先有一个服务器去解析它（鸡生蛋）；1.1.1.1 与 8.8.8.8 的证书都含这个 IP，不用 SNI。
// 兜底取 Cloudflare 的 DoH：面板跑在海外的服务器上，系统解析器是机房给的，有的慢、有的劫持 NXDOMAIN、有的记录查询，
// 加密的公共解析器在各地机房都有就近节点、结果一致；DoH 走 443 比 DoT 的 853 更少被机房防火墙挡。Google 的 DoT 作备选，
// 规则可以把某些域名交给它，或在设置里一键改成兜底。策略取 prefer_ipv4：不少 VPS 没有或只有残缺的 IPv6，
// 优先 IPv4 避免先试一遍不通的 IPv6，同时只有 IPv6 的域名照样能连。没有预设规则：规则会让每条连接先解析一次（见 core），
// 推荐值只改"用谁解析"，不改连接的行为。
var presetServers = []DNSServer{
	{Tag: "cloudflare", Type: DNSHTTPS, Options: DNSOptions{Server: "1.1.1.1"}},
	{Tag: "google", Type: DNSTLS, Options: DNSOptions{Server: "8.8.8.8"}},
}

func presetSettings() DNSSettings {
	v := DefaultDNSSettings()
	v.Final, v.Strategy = "cloudflare", "prefer_ipv4"
	return v
}

// ErrDNSServerNotFound 表示没有这个 DNS 服务器；ErrDNSRuleNotFound 表示没有这条 DNS 规则。
var (
	ErrDNSServerNotFound = errors.New("DNS server not found")
	ErrDNSRuleNotFound   = errors.New("DNS rule not found")
)
