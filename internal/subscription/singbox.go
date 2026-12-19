package subscription

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/rules"
	"github.com/KnifelfStudio/cantabox/internal/share"
)

// singBox 渲染 sing-box 的完整客户端配置（官方图形客户端 SFI/SFA/SFM 与命令行通用），按面板核心的版本 1.14 的结构写：
// 特殊出站 block/dns 已由路由动作取代（1.13 删除），DNS 服务器是带 type 的新格式（旧格式 1.14 删除），
// 节点域名的解析器要显式指定（route.default_domain_resolver）。
// 这是客户端的配置，与 core 生成的服务端配置是两套结构，各写各的：订阅不该认识服务端的 Builder，反之亦然。
//
// 骨架按官方手册"Basic TUN usage for Chinese users"的示例：TUN 接管全部流量，嗅探、劫持 DNS、私有地址直连，
// 之后是分流表的规则（见 singBoxRouting），没命中的走 proxy 组。
type singBox struct{}

func (singBox) ContentType() string { return "application/json; charset=utf-8" }

func (singBox) RuleSetFormat() rules.Format { return rules.SRS }

// sing-box 的出站覆盖面板的全部七种协议（singBoxProtocols 有测试盯着），没有表示不了的节点。
func (singBox) Unsupported(share.Node) string { return "" }

// 配置里固定的出站名：节点选择、自动测速、直连。节点名避开它们（uniqueTags）。
const (
	sbSelect = "proxy"
	sbAuto   = "auto"
	sbDirect = "direct"
)

func (singBox) Render(p Profile) ([]byte, error) {
	tags := uniqueTags(p.Nodes, sbSelect, sbAuto, sbDirect)
	selector := map[string]any{"type": "selector", "tag": sbSelect}
	outbounds := []any{selector}
	routeRules := []any{
		map[string]any{"action": "sniff"},
		map[string]any{"protocol": "dns", "action": "hijack-dns"},
		map[string]any{"ip_is_private": true, "outbound": sbDirect},
	}
	dns := map[string]any{"servers": []any{
		// 第一个是默认：经代理查询，免得被本地网络污染。用 DoT（TCP）而不是 UDP：Naive 不转发 UDP，TCP 的查询哪个节点都能走。
		map[string]any{"type": "tls", "tag": "remote", "server": "8.8.8.8", "detour": sbSelect},
		// 节点自己的域名只能直连解析（route.default_domain_resolver），否则要先连上代理才能找到代理。
		map[string]any{"type": "udp", "tag": "local", "server": "223.5.5.5"},
	}}
	route := map[string]any{
		"final":                   sbSelect,
		"auto_detect_interface":   true,
		"default_domain_resolver": "local",
	}
	cfg := map[string]any{
		"dns": dns,
		"inbounds": []any{map[string]any{
			"type": "tun",
			"tag":  "tun-in",
			// TUN 地址避开 Docker 默认的 172.16/12 与 FakeIP 的 198.18/15。
			"address":      []string{"10.255.0.1/30", "fdfe:dcba:9876::1/126"},
			"auto_route":   true,
			"strict_route": true,
		}},
		"route": route,
		// 缓存规则集（客户端重启时不必重新下载，面板一时连不上也起得来）与选择组上次的选择。
		"experimental": map[string]any{"cache_file": map[string]any{"enabled": true}},
	}
	if len(p.Nodes) == 0 {
		// 没有节点时仍给一份能导入、能更新的配置，但拒绝所有连接，而不是悄悄直连：开着客户端的人会以为流量走了代理。
		// 选择组至少要有一个成员（DNS 与 route.final 都引用它），只好放直连，实际走不到。
		selector["outbounds"] = []string{sbDirect}
		routeRules = append(routeRules, map[string]any{"action": "reject"})
	} else {
		selector["outbounds"] = append([]string{sbAuto}, tags...)
		selector["default"] = sbAuto
		outbounds = append(outbounds, map[string]any{"type": "urltest", "tag": sbAuto, "outbounds": tags})
		for i, n := range p.Nodes {
			o, err := singBoxOutbound(n, tags[i])
			if err != nil {
				return nil, err
			}
			outbounds = append(outbounds, o)
		}
		moreRules, dnsRules, ruleSets := singBoxRouting(p.Custom, p.Table, p.RuleSets)
		routeRules = append(routeRules, moreRules...)
		if len(dnsRules) > 0 {
			dns["rules"] = dnsRules
		}
		if len(ruleSets) > 0 {
			route["rule_set"] = ruleSets
			// 规则集从面板下载（订阅里只有面板缓存的地址），直连即可：拉得到订阅就连得上面板。显式给出下载用的 HTTP 客户端：
			// 1.14 起隐式的默认客户端已弃用（1.16 删除），所以用到规则集的配置需要 1.14 及以上的客户端。
			cfg["http_clients"] = []any{map[string]any{"tag": "direct"}}
		}
	}
	outbounds = append(outbounds, map[string]any{"type": "direct", "tag": sbDirect})
	cfg["outbounds"] = outbounds
	route["rules"] = routeRules
	return json.MarshalIndent(cfg, "", "  ")
}

// singBoxRouting 把自定义规则与分流表（自定义的在前）写成路由规则、DNS 规则与规则集定义：每个 Loyalsoldier 规则集是一条规则，
// 规则集定义是面板编译好的 srs（远程）。拿不到文件的规则集连同它的规则一起省略（sing-box 没有内置的同名数据）。
// 表里的 GEOIP 行不写：sing-box 没有内置的 GEOIP 数据，局域网与国内网段由 lancidr、cncidr 两个规则集覆盖；
// 兜底 MATCH 走代理时就是 route.final（不写）；走直连或拒绝时写成最后一条没有条件的规则（final 只能是出站，拒绝不是出站）。
// 域名类的规则（域名行为的规则集与 DOMAIN 行）另抄一份进 DNS 规则：直连的域名用本地 DNS 解析（拿到离自己近的 CDN 地址，也不必绕代理），
// 走代理的用远端；网段类与进程名的不进 DNS（1.14 起 DNS 规则按 IP 匹配要改用应答匹配），拒绝的不用解析。
func singBoxRouting(custom, table []rules.Entry, sets map[rules.Set]string) (route, dnsRules, ruleSets []any) {
	for _, e := range slices.Concat(custom, table) {
		match := map[string]any{}
		domain := true // 能进 DNS 规则
		switch e.Type {
		case "RULE-SET":
			s := rules.Set{Kind: rules.Loyalsoldier, Name: e.Value}
			url := sets[s]
			if url == "" {
				continue
			}
			ruleSets = append(ruleSets, map[string]any{"type": "remote", "tag": s.Tag(), "format": "binary", "url": url})
			match["rule_set"] = []string{s.Tag()}
			domain = rules.IsDomainSet(e.Value)
		case "DOMAIN":
			match["domain"] = []string{e.Value}
		case "MATCH":
			if e.Target != rules.Proxy {
				route = append(route, sbTarget(map[string]any{}, e.Target))
			}
			continue
		default: // 自定义规则的其他类型；GEOIP、GEOSITE（sing-box 没有内置数据）不写
			var ok bool
			if domain, ok = sbCustomMatch(e, match); !ok {
				continue
			}
		}
		route = append(route, sbTarget(maps.Clone(match), e.Target))
		if e.Target != rules.Reject && domain {
			server := "remote"
			if e.Target == rules.Direct {
				server = "local"
			}
			match["server"] = server
			dnsRules = append(dnsRules, match)
		}
	}
	return route, dnsRules, ruleSets
}

// sbTarget 给路由规则 rule 写上命中后的去向。
func sbTarget(rule map[string]any, t rules.Target) map[string]any {
	switch t {
	case rules.Reject:
		rule["action"] = "reject"
	case rules.Direct:
		rule["outbound"] = sbDirect
	default:
		rule["outbound"] = sbSelect
	}
	return rule
}

// sbCustomMatch 把自定义规则（rules.ParseCustom）里 sing-box 写得出的类型写成路由规则的匹配字段，返回它是否域名类
// （域名类的另抄一份进 DNS 规则）；写不出的返回 ok=false。值已由 ParseCustom 规范过。
func sbCustomMatch(e rules.Entry, match map[string]any) (domain, ok bool) {
	v := []string{e.Value}
	switch e.Type {
	case "DOMAIN-SUFFIX":
		match["domain_suffix"] = v
		return true, true
	case "DOMAIN-KEYWORD":
		match["domain_keyword"] = v
		return true, true
	case "IP-CIDR", "IP-CIDR6":
		match["ip_cidr"] = v
	case "SRC-IP-CIDR":
		match["source_ip_cidr"] = v
	case "PROCESS-NAME":
		match["process_name"] = v
	case "DST-PORT": // 443 是 port（数字），1000-2000 是 port_range（"1000:2000"）
		if lo, hi, isRange := strings.Cut(e.Value, "-"); isRange {
			match["port_range"] = []string{lo + ":" + hi}
		} else {
			n, _ := strconv.Atoi(e.Value)
			match["port"] = []int{n}
		}
	default:
		return false, false
	}
	return false, true
}

// singBoxProtocols 一种协议一条：协议专属的字段（身份与协议参数）。服务器、TLS、传输对七种协议是共通的，由 singBoxOutbound 统一生成。
// 与 share 的 linkers 并列：加协议要一起加，有测试盯着。
var singBoxProtocols = map[inbound.Protocol]func(share.Node) map[string]any{
	inbound.VLESS:     vlessOutbound,
	inbound.VMess:     vmessOutbound,
	inbound.Trojan:    passwordOutbound,
	inbound.Hysteria2: hysteria2Outbound,
	inbound.TUIC:      tuicOutbound,
	inbound.AnyTLS:    passwordOutbound,
	inbound.Naive:     naiveOutbound,
	inbound.Snell:     snellOutbound,
}

// snellNoUserkey 是 Clash 格式跳过 Snell 的原因：面板的 Snell 入站是多用户的（见 core.inboundKinds），
// 客户端要同时带 psk 与 userkey，而它们的 Snell 节点只有 psk。没有 userkey 的单用户服务端它们能连，但那样没有按用户的流量与配额。
const snellNoUserkey = "snell has no userkey field, so it cannot join a multi-user snell server"

func singBoxOutbound(n share.Node, tag string) (map[string]any, error) {
	fields, ok := singBoxProtocols[n.Inbound.Protocol]
	if !ok {
		return nil, fmt.Errorf("no sing-box outbound for protocol %q", n.Inbound.Protocol)
	}
	m := fields(n)
	m["type"] = string(n.Inbound.Protocol) // sing-box 的类型名与协议名相同
	m["tag"] = tag
	m["server"] = n.Host
	m["server_port"] = n.Inbound.Port
	if rs := n.Inbound.Options.PortRanges(); len(rs) > 0 { // 规范化只给 Hysteria2 留着它
		// 端口跳跃：sing-box 的 server_ports 与 server_port 互斥，范围写成 "起:止"。
		ports := make([]string, len(rs))
		for i, r := range rs {
			ports[i] = fmt.Sprintf("%d:%d", r[0], r[1])
		}
		delete(m, "server_port")
		m["server_ports"] = ports
	}
	if tls := singBoxTLS(n); tls != nil {
		m["tls"] = tls
	}
	if tr := singBoxTransport(n.Inbound.Transport); tr != nil {
		m["transport"] = tr
	}
	if padding, on := n.Inbound.ClientMultiplex(); on {
		mux := map[string]any{"enabled": true, "protocol": "smux"}
		if padding {
			mux["padding"] = true // 服务端开了 padding 就拒绝不带它的客户端，所以必须照写
		}
		m["multiplex"] = mux
	}
	return m, nil
}

// singBoxTLS 是出站的 TLS。证书模式总是校验证书，不写 insecure：面板的证书来自 ACME（阶段 3 的 certmagic，
// 现在手填的路径一般也是 Caddy 签的），关掉校验等于让中间人拿走 Trojan 等协议的密码；Naive 出站也根本不接受 insecure。
// 自签证书因此连不上，要支持应当钉住证书（certificate_public_key_sha256），而不是关掉校验。
func singBoxTLS(n share.Node) map[string]any {
	t := n.Inbound.TLS
	if t.Mode != inbound.TLSCert && t.Mode != inbound.TLSReality {
		return nil
	}
	m := map[string]any{"enabled": true}
	if sni := n.ServerName(); sni != "" {
		m["server_name"] = sni
	}
	if alpn := n.Inbound.ALPN(); alpn != nil {
		m["alpn"] = alpn // TUIC：服务端写明了 h3，不发 ALPN 的客户端被拒（见 Inbound.ALPN）
	}
	if t.Mode == inbound.TLSReality {
		m["utls"] = map[string]any{"enabled": true, "fingerprint": "chrome"} // sing-box 的 Reality 客户端必须开 uTLS
		m["reality"] = map[string]any{"enabled": true, "public_key": t.Reality.PublicKey, "short_id": t.Reality.ShortID}
	}
	return m
}

// singBoxTransport 与服务端（core 的 renderTransport）是同一份 V2Ray 传输结构，两边的参数必须一致。
func singBoxTransport(t inbound.Transport) map[string]any {
	switch t.Type {
	case inbound.TransportWS:
		m := map[string]any{"type": "ws", "path": t.Path}
		if t.Host != "" {
			m["headers"] = map[string]any{"Host": t.Host}
		}
		return m
	case inbound.TransportHTTPUpgrade:
		m := map[string]any{"type": "httpupgrade", "path": t.Path}
		if t.Host != "" {
			m["host"] = t.Host
		}
		return m
	case inbound.TransportGRPC:
		return map[string]any{"type": "grpc", "service_name": t.ServiceName}
	}
	return nil
}

func vlessOutbound(n share.Node) map[string]any {
	m := map[string]any{"uuid": n.Account.UUID}
	if flow := n.Inbound.VisionFlow(); flow != "" { // 与服务端配置共用同一条规则
		m["flow"] = flow
	}
	return m
}

// VMess 的加密（security）与 alter_id 用 sing-box 的默认值 auto 与 0，与服务端一致。
func vmessOutbound(n share.Node) map[string]any {
	return map[string]any{"uuid": n.Account.UUID}
}

// Trojan、AnyTLS 的身份只有密码。
func passwordOutbound(n share.Node) map[string]any {
	return map[string]any{"password": n.Account.Password}
}

// Hysteria2 不写 up_mbps/down_mbps：留空用 BBR，服务端也没有配带宽。
func hysteria2Outbound(n share.Node) map[string]any {
	m := passwordOutbound(n)
	if p := n.Inbound.Options.ObfsPassword; p != "" {
		m["obfs"] = map[string]any{"type": "salamander", "password": p}
	}
	return m
}

// TUIC 的 ALPN（h3）在 singBoxTLS 里写：sing-box 的 TUIC 两端都没有缺省 ALPN，见 Inbound.ALPN。
func tuicOutbound(n share.Node) map[string]any {
	o := n.Inbound.Options
	m := map[string]any{"uuid": n.Account.UUID, "password": n.Account.Password}
	if o.CongestionControl != "" {
		m["congestion_control"] = o.CongestionControl
	}
	if o.ZeroRTT {
		m["zero_rtt_handshake"] = true
	}
	return m
}

// Naive 靠用户名 + 密码登录，用户名就是用户的名称，与服务端配置里的同源（由 share.Nodes 从绑定填进 Account.Name）。
func naiveOutbound(n share.Node) map[string]any {
	return map[string]any{"username": n.Account.Name, "password": n.Account.Password}
}

// snellOutbound：入站只有版本 5 与 6，出站只有 4 与 6。sing-box 有意不实现版本 5 的 QUIC 代理模式，所以版本 5 的线上协议
// 与版本 4 相同，服务端的 5 就写成出站的 4（HTTP 混淆也只在 4 上有）。多用户服务端的客户端要同时带 psk 与 userkey。
func snellOutbound(n share.Node) map[string]any {
	o := n.Inbound.Options
	m := map[string]any{"psk": o.PSK, "userkey": n.Account.Password}
	if o.SnellVersion == 6 {
		m["version"] = 6
		if o.Shaping != "" && o.Shaping != "default" {
			m["mode"] = o.Shaping
		}
		return m
	}
	m["version"] = 4
	if o.ObfsMode == "http" {
		m["obfs_mode"] = "http"
	}
	return m
}
