// Package share 生成分享链接：给定入站、客户端连接用的主机和用户在这个入站下的凭据，得到各客户端通用的 URI。
// 链接生成是纯函数；取哪些用户、哪个主机由 Service 决定。
package share

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

// Account 是用户在协议里的身份。Name 只有 Naive 用到（它没有 UUID，靠用户名 + 密码登录）。
type Account struct {
	Name string
	user.Credential
}

// Node 是客户端连上一个入站所需的一切，与客户端格式无关：分享链接（Build）与订阅的各格式渲染器都从它出发。
type Node struct {
	Inbound inbound.Inbound
	Host    string // 客户端连接的主机名或 IP
	Account Account
}

// linkers 一种协议一条，与 inbound 的 specs、core 的 inboundKinds 并列：加协议要三处都加。
// 格式以主流客户端（v2rayN、Clash Meta、sing-box 系、Shadowrocket、Loon）实际接受的为准。
var linkers = map[inbound.Protocol]func(Node) string{
	inbound.VLESS:     vlessLink,
	inbound.VMess:     vmessLink,
	inbound.Trojan:    trojanLink,
	inbound.Hysteria2: hysteria2Link,
	inbound.TUIC:      tuicLink,
	inbound.AnyTLS:    anytlsLink,
	inbound.Naive:     naiveLink,
	inbound.Snell:     snellLink,
}

// Build 返回 n 的分享链接。
func Build(n Node) (string, error) {
	f, ok := linkers[n.Inbound.Protocol]
	if !ok {
		return "", fmt.Errorf("no share link format for protocol %q", n.Inbound.Protocol)
	}
	if n.Host == "" {
		return "", fmt.Errorf("share link of inbound %q: no node address", n.Inbound.Name)
	}
	return f(n), nil
}

// uri 拼出 scheme://userinfo@host:port[path]?query#name。名称放在 fragment 里，客户端导入后用它作节点名。
// path 为 "/" 时 query 前多一个斜杠：Hysteria 2 与 AnyTLS 的官方 URI 规范写成 host:port/?key=value，其余协议的惯例没有它。
func uri(scheme string, user *url.Userinfo, path string, n Node, q url.Values) string {
	u := url.URL{
		Scheme:   scheme,
		User:     user,
		Path:     path,
		Host:     net.JoinHostPort(n.Host, strconv.Itoa(n.Inbound.Port)), // IPv6 会自动加方括号
		RawQuery: q.Encode(),
		Fragment: n.Inbound.Name,
	}
	return u.String()
}

// ServerName 是客户端握手时的 SNI，分享链接与订阅的各格式共用：Reality 是被借用握手的站点；
// 证书模式下管理员在入站里指定了就用它（用 IP 连、证书签给域名，或套了 CDN 时需要），
// 否则节点地址是域名就用它（证书一般签给它），是 IP 则留空，由客户端自己决定；没有 TLS 时为空。
func (n Node) ServerName() string {
	switch {
	case n.Inbound.TLS.Mode == inbound.TLSReality:
		return n.Inbound.TLS.Reality.HandshakeServer
	case n.Inbound.TLS.Mode != inbound.TLSCert:
		return ""
	case n.Inbound.TLS.ServerName != "":
		return n.Inbound.TLS.ServerName
	case net.ParseIP(n.Host) != nil:
		return ""
	}
	return n.Host
}

func setIf(q url.Values, key, value string) {
	if value != "" {
		q.Set(key, value)
	}
}

// tlsQuery 写 security / sni / fp / pbk / sid，TLS 方式不同需要的参数不同。
func tlsQuery(q url.Values, n Node) {
	t := n.Inbound.TLS
	switch t.Mode {
	case inbound.TLSReality:
		r := t.Reality
		q.Set("security", "reality")
		q.Set("sni", n.ServerName())
		q.Set("fp", "chrome") // Reality 要求客户端模拟浏览器指纹
		q.Set("pbk", r.PublicKey)
		setIf(q, "sid", r.ShortID)
	case inbound.TLSCert:
		q.Set("security", "tls")
		setIf(q, "sni", n.ServerName())
		setIf(q, "alpn", strings.Join(n.Inbound.ALPN(), ","))
	default:
		q.Set("security", "none")
	}
}

// transportQuery 写 type 与各传输的参数。没有传输层的协议（Hysteria2 等）不调用它。
func transportQuery(q url.Values, t inbound.Transport) {
	switch t.Type {
	case inbound.TransportWS:
		q.Set("type", "ws")
		q.Set("path", t.Path)
		setIf(q, "host", t.Host)
	case inbound.TransportHTTPUpgrade:
		q.Set("type", "httpupgrade")
		q.Set("path", t.Path)
		setIf(q, "host", t.Host)
	case inbound.TransportGRPC:
		q.Set("type", "grpc")
		q.Set("serviceName", t.ServiceName)
		q.Set("mode", "gun")
	default:
		q.Set("type", "tcp")
		q.Set("headerType", "none")
	}
}

func vlessLink(n Node) string {
	q := url.Values{"encryption": {"none"}}
	tlsQuery(q, n)
	setIf(q, "flow", n.Inbound.VisionFlow()) // 与服务端配置共用同一条规则
	transportQuery(q, n.Inbound.Transport)
	return uri("vless", url.User(n.Account.UUID), "", n, q)
}

// vmessLink 是 v2rayN 的格式：vmess:// 加 base64 的 JSON，没有 query 可放参数。
func vmessLink(n Node) string {
	in := n.Inbound
	v := struct {
		V    string `json:"v"`
		PS   string `json:"ps"`
		Add  string `json:"add"`
		Port string `json:"port"`
		ID   string `json:"id"`
		Aid  string `json:"aid"`
		Scy  string `json:"scy"`
		Net  string `json:"net"`
		Type string `json:"type"`
		Host string `json:"host"`
		Path string `json:"path"`
		TLS  string `json:"tls"`
		SNI  string `json:"sni"`
		ALPN string `json:"alpn,omitempty"`
	}{V: "2", PS: in.Name, Add: n.Host, Port: strconv.Itoa(in.Port), ID: n.Account.UUID, Aid: "0", Scy: "auto", Net: "tcp", Type: "none"}
	switch in.Transport.Type {
	case inbound.TransportWS:
		v.Net, v.Host, v.Path = "ws", in.Transport.Host, in.Transport.Path
	case inbound.TransportHTTPUpgrade:
		v.Net, v.Host, v.Path = "httpupgrade", in.Transport.Host, in.Transport.Path
	case inbound.TransportGRPC:
		v.Net, v.Type, v.Path = "grpc", "gun", in.Transport.ServiceName // grpc 的服务名放在 path 里
	}
	if in.TLS.Mode == inbound.TLSCert {
		v.TLS, v.SNI, v.ALPN = "tls", n.ServerName(), strings.Join(in.ALPN(), ",")
	}
	b, _ := json.Marshal(v) // 只有字符串字段，不会失败
	return "vmess://" + base64.StdEncoding.EncodeToString(b)
}

func trojanLink(n Node) string {
	q := url.Values{}
	tlsQuery(q, n)
	transportQuery(q, n.Inbound.Transport)
	return uri("trojan", url.User(n.Account.Password), "", n, q)
}

func hysteria2Link(n Node) string {
	q := url.Values{}
	setIf(q, "sni", n.ServerName())
	if o := n.Inbound.Options; o.ObfsPassword != "" {
		q.Set("obfs", "salamander")
		q.Set("obfs-password", o.ObfsPassword)
	}
	setIf(q, "mport", n.Inbound.Options.PortRange) // 端口跳跃：v2rayN、sing-box 系客户端都认 mport
	return uri("hysteria2", url.User(n.Account.Password), "/", n, q)
}

func tuicLink(n Node) string {
	// ALPN 与服务端写明的一致（Inbound.ALPN）：TUIC 服务端与客户端的 ALPN 对不上就握手失败。
	q := url.Values{"alpn": {strings.Join(n.Inbound.ALPN(), ",")}, "udp_relay_mode": {"native"}}
	setIf(q, "sni", n.ServerName())
	setIf(q, "congestion_control", n.Inbound.Options.CongestionControl)
	return uri("tuic", url.UserPassword(n.Account.UUID, n.Account.Password), "", n, q)
}

func anytlsLink(n Node) string {
	q := url.Values{}
	setIf(q, "sni", n.ServerName())
	return uri("anytls", url.User(n.Account.Password), "/", n, q)
}

func naiveLink(n Node) string {
	return uri("naive+https", url.UserPassword(n.Account.Name, n.Account.Password), "", n, nil)
}

// snellLink：Snell 是 Surge 的私有协议，没有 URI 规范（Surge 自己用配置行），这是面板自定的 snell://psk@主机:端口?参数 格式，
// 只为方便地复制与扫码带走这些值，不指望哪个客户端直接认它；能直接导入的是订阅里的 sing-box 格式。
// userkey 是用户在多用户服务端上的凭据：没有它连不上，而 Surge、Loon、mihomo 的 Snell 都没有这个字段。
// version 是服务端的版本（5 或 6），不是 sing-box 出站的版本（见 subscription.snellOutbound）。
func snellLink(n Node) string {
	o := n.Inbound.Options
	q := url.Values{"version": {strconv.Itoa(o.SnellVersion)}, "userkey": {n.Account.Password}}
	if o.ObfsMode == "http" {
		q.Set("obfs", "http")
	}
	if o.Shaping != "" && o.Shaping != "default" {
		q.Set("mode", o.Shaping)
	}
	return uri("snell", url.User(o.PSK), "", n, q)
}
