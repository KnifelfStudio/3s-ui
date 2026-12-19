package core

import (
	"fmt"
	"net/netip"

	"github.com/KnifelfStudio/cantabox/internal/route"
)

// endpointTypes 是写进 endpoints 而不是 outbounds 的类型。sing-box 1.11 起 WireGuard 是 endpoint（1.14 删了旧的出站类型），
// 它的标签与出站同一个命名空间（重名时 check 报 duplicate outbound/endpoint tag），规则、分组、detour、route.final
// 与 DNS 服务器的 detour 都能按标签引用它（实测 1.14.4），所以引用与 tag 的规则不用为它区分。
var endpointTypes = map[route.Type]bool{route.WireGuard: true}

// unusableKey 是私钥解不开时写进配置的全零私钥：sing-box 照常启动（实测 1.14.4），引用它的规则、分组、兜底仍然有效，
// 只是握手不会成功、经它的连接失败（fail closed）。若是略去这个 endpoint，引用它的配置启动不了；若是让整份配置失败，
// 主密钥不匹配时任何 Apply（含配额判定的暂停）都做不成，而两个以上这样的出站连逐个修都修不了。
const unusableKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="

// outboundKinds 是每种出站类型在 sing-box 配置里的字段（type 与 tag 由 renderOutbound 统一加上）。
// 与 inboundKinds 并列：加类型要在 route 的 specs 与这里各加一条，有测试盯着两边对齐。
var outboundKinds = map[route.Type]func(route.Options) map[string]any{
	route.Direct:      directOutbound,
	route.SOCKS:       socksOutbound,
	route.HTTP:        httpOutbound,
	route.Shadowsocks: shadowsocksOutbound,
	route.Selector:    selectorOutbound,
	route.URLTest:     urltestOutbound,
	route.WireGuard:   wireguardEndpoint,
	route.Tor:         torOutbound,
}

// builtinDirect 是内置的直连出站，总在第一个：没有路由规则命中时 sing-box 用第一个出站，这样加出站不改变现有流量的走向。
func builtinDirect() map[string]any {
	return map[string]any{"type": "direct", "tag": route.BuiltinDirect}
}

// buildOutbounds 输出内置的 direct 与全部出站（按 id），WireGuard 单独放进 endpoints（没有时为 nil，配置里就没有这一节）。
// 出站没有启停：没人引用就不起作用（见 route.Service）。
// resolver 非空时写进每个直连出站（内置的与用户建的）的 domain_resolver：直连出站自己解析客户端的目标域名，
// 用的是这里指定的 DNS 服务器（没写就是 default_domain_resolver，即 local，见 buildRoute），DNS 设置的兜底服务器要靠它生效。
// WireGuard 不用写：它解析目标域名时不指定服务器，本来就经 DNS 规则与兜底（1.14.4 源码）。
func (b Builder) buildOutbounds(all []route.Outbound, resolver string) (outbounds, endpoints []any, err error) {
	direct := builtinDirect()
	outbounds = []any{direct}
	keys := map[int64]skipResult{}
	for _, o := range all {
		if o.Type == route.WireGuard {
			o.Options.PrivateKey = b.wireguardKey(o, keys)
		}
		obj, ok := renderOutbound(o)
		if !ok {
			return nil, nil, fmt.Errorf("outbound %q: unsupported type %q", o.Tag, o.Type)
		}
		if endpointTypes[o.Type] {
			endpoints = append(endpoints, obj)
			continue
		}
		if o.Type == route.Direct {
			setIf(obj, "domain_resolver", resolver)
		}
		outbounds = append(outbounds, obj)
	}
	setIf(direct, "domain_resolver", resolver)
	b.keySkips.report(keys)
	return outbounds, endpoints, nil
}

// wireguardKey 解密 o 的私钥；解不开（主密钥换了、库被单独搬走）时返回 unusableKey 并记进 keys，日志只说一次。
func (b Builder) wireguardKey(o route.Outbound, keys map[int64]skipResult) string {
	key, err := route.OpenPrivateKey(b.secrets, o)
	keys[o.ID] = skipResult{name: o.Tag, err: err}
	if err != nil {
		return unusableKey
	}
	return key
}

func renderOutbound(o route.Outbound) (map[string]any, bool) {
	fields, ok := outboundKinds[o.Type]
	if !ok {
		return nil, false
	}
	obj := fields(o.Options)
	obj["type"], obj["tag"] = string(o.Type), o.Tag
	return obj, true
}

// dial 是代理出站共有的部分：服务器、端口，以及链式代理的 detour。
func dial(o route.Options) map[string]any {
	m := map[string]any{"server": o.Server, "server_port": o.Port}
	if o.Detour != "" {
		m["detour"] = o.Detour
	}
	return m
}

// setIf 只写非空的值：sing-box 把空串与缺省同等对待，但少写几个空字段配置更好读。
func setIf(m map[string]any, key, v string) {
	if v != "" {
		m[key] = v
	}
}

// directOutbound 不写 detour：sing-box 的 direct 不接受它（"detour is not supported in direct context"）。
func directOutbound(o route.Options) map[string]any {
	m := map[string]any{}
	setIf(m, "bind_interface", o.BindInterface)
	setIf(m, "inet4_bind_address", o.Inet4Bind)
	setIf(m, "inet6_bind_address", o.Inet6Bind)
	return m
}

func socksOutbound(o route.Options) map[string]any {
	m := dial(o)
	m["version"] = "5"
	setIf(m, "username", o.Username)
	setIf(m, "password", o.Password)
	return m
}

func httpOutbound(o route.Options) map[string]any {
	m := dial(o)
	setIf(m, "username", o.Username)
	setIf(m, "password", o.Password)
	if o.TLS {
		// 证书一律校验，不写 insecure（与订阅同一原则）；服务器是 IP 时不写 SNI，按 IP 校验证书。
		tls := map[string]any{"enabled": true}
		if _, err := netip.ParseAddr(o.Server); err != nil {
			tls["server_name"] = o.Server
		}
		m["tls"] = tls
	}
	return m
}

func shadowsocksOutbound(o route.Options) map[string]any {
	m := dial(o)
	m["method"], m["password"] = o.Method, o.Password
	return m
}

func selectorOutbound(o route.Options) map[string]any {
	m := map[string]any{"outbounds": o.Members}
	setIf(m, "default", o.Default)
	return m
}

func urltestOutbound(o route.Options) map[string]any {
	return map[string]any{
		"outbounds": o.Members,
		"url":       o.URL,
		"interval":  fmt.Sprintf("%ds", o.Interval),
		"tolerance": o.Tolerance,
	}
}

// torOutbound 用 PATH 里的 tor（不写 executable_path）。data_directory 必须写：不写则每次启动都重新引导整个 Tor 网络，慢得多。
// 相对路径按核心的工作目录解析，即 <数据目录>/core/tor，随数据卷持久化；目录由 sing-box 创建，tor 自己收紧权限。
func torOutbound(o route.Options) map[string]any {
	m := map[string]any{"data_directory": "tor"}
	setIf(m, "detour", o.Detour)
	return m
}

// wireguardEndpoint 是 sing-box 的 WireGuard endpoint：一个对端、用户态网络栈（不写 system，不需要 root 与 TUN 设备）。
func wireguardEndpoint(o route.Options) map[string]any {
	peer := map[string]any{"address": o.Server, "port": o.Port, "public_key": o.PeerPublicKey, "allowed_ips": o.AllowedIPs}
	if r, err := route.ParseReserved(o.Reserved); err == nil {
		peer["reserved"] = r
	}
	return map[string]any{"address": o.Address, "private_key": o.PrivateKey, "mtu": o.MTU, "peers": []any{peer}}
}
