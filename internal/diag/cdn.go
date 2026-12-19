package diag

import (
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/KnifelfStudio/cantabox/internal/inbound"
)

// Cloudflare 代理的端口。
var (
	cfHTTPSPorts = []int{2053, 2083, 2087, 2096, 8443}
	cfHTTPPorts  = []int{8080, 8880, 2052, 2082, 2086, 2095}
)

// cloudflareRanges 是 Cloudflare 公布的地址段：https://www.cloudflare.com/ips-v4 与 ips-v6，2026-12-11 抓取。
var cloudflareRanges = []netip.Prefix{
	netip.MustParsePrefix("173.245.48.0/20"),
	netip.MustParsePrefix("103.21.244.0/22"),
	netip.MustParsePrefix("103.22.200.0/22"),
	netip.MustParsePrefix("103.31.4.0/22"),
	netip.MustParsePrefix("141.101.64.0/18"),
	netip.MustParsePrefix("108.162.192.0/18"),
	netip.MustParsePrefix("190.93.240.0/20"),
	netip.MustParsePrefix("188.114.96.0/20"),
	netip.MustParsePrefix("197.234.240.0/22"),
	netip.MustParsePrefix("198.41.128.0/17"),
	netip.MustParsePrefix("162.158.0.0/15"),
	netip.MustParsePrefix("104.16.0.0/13"),
	netip.MustParsePrefix("104.24.0.0/14"),
	netip.MustParsePrefix("172.64.0.0/13"),
	netip.MustParsePrefix("131.0.72.0/22"),
	netip.MustParsePrefix("2400:cb00::/32"),
	netip.MustParsePrefix("2606:4700::/32"),
	netip.MustParsePrefix("2803:f800::/32"),
	netip.MustParsePrefix("2405:b500::/32"),
	netip.MustParsePrefix("2405:8100::/32"),
	netip.MustParsePrefix("2a06:98c0::/29"),
	netip.MustParsePrefix("2c0f:f248::/32"),
}

func isCloudflare(a netip.Addr) bool {
	a = a.Unmap()
	return slices.ContainsFunc(cloudflareRanges, func(p netip.Prefix) bool { return p.Contains(a) })
}

// portList 把端口列表写成给人看的 "2053 / 2083"。
func portList(ports []int) string {
	s := make([]string, len(ports))
	for i, p := range ports {
		s[i] = strconv.Itoa(p)
	}
	return strings.Join(s, " / ")
}

// cdnFindings 判断一个节点地址解析到 Cloudflare 的入站能不能经过它。按协议、Reality、传输、端口的顺序，
// 命中第一个问题就返回：后面的问题在换掉前面的之前没有意义。
func cdnFindings(in inbound.Inbound) []Finding {
	fail := func(code string, l *Link, params map[string]string) []Finding {
		return []Finding{{Check: "cdn", Status: StatusFail, Code: code, Params: params, Link: l}}
	}
	switch {
	case in.Protocol != inbound.VLESS && in.Protocol != inbound.VMess && in.Protocol != inbound.Trojan:
		return fail("cdn_protocol", editLink(in.ID, "basic"), map[string]string{"protocol": string(in.Protocol)})
	case in.TLS.Mode == inbound.TLSReality:
		return fail("cdn_reality", editLink(in.ID, "security"), nil)
	case in.Transport.Type == inbound.TransportGRPC:
		return fail("cdn_grpc", editLink(in.ID, "transport"), nil)
	case in.Transport.Type != inbound.TransportWS && in.Transport.Type != inbound.TransportHTTPUpgrade:
		return fail("cdn_transport", editLink(in.ID, "transport"), nil)
	}
	allowed := cfHTTPPorts
	if in.TLS.Mode == inbound.TLSCert {
		allowed = cfHTTPSPorts
	}
	if !slices.Contains(allowed, in.Port) {
		return fail("cdn_port", editLink(in.ID, "basic"), map[string]string{"port": strconv.Itoa(in.Port), "allowed": portList(allowed)})
	}
	out := []Finding{{Check: "cdn", Status: StatusOK, Code: "cdn_ok", Params: map[string]string{"port": strconv.Itoa(in.Port)}}}
	if in.TLS.Mode == inbound.TLSCert {
		out = append(out, Finding{Check: "cdn", Status: StatusWarn, Code: "cdn_ssl_mode"})
	}
	return out
}
