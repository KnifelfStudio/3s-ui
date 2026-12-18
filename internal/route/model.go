// Package route 是出站（sing-box 把流量送出去的方式）的领域模块：模型、各类型的规则、出站之间的引用、
// 增删改查与"改完即生效"的流程。5.2 起路由规则、5.3 起 DNS 也放在这里；5.4 的 WireGuard（Warp）是出站的一种类型。
// 这里只表达"用户想要什么样的出站"，sing-box 的配置 JSON 由 core.Builder 生成（只有 core 认识那个结构）。
package route

import (
	"errors"
	"time"
)

// Type 是出站类型。没有 block/dns：sing-box 1.11 起它们被路由动作（reject、hijack-dns）取代，1.13 删除，
// 拒绝流量由 5.2 的路由规则表达。
type Type string

const (
	Direct      Type = "direct"
	SOCKS       Type = "socks"
	HTTP        Type = "http"
	Shadowsocks Type = "shadowsocks" // 只作出站：入站协议里有意不做 Shadowsocks
	Selector    Type = "selector"
	URLTest     Type = "urltest"
	// WireGuard（5.4，Warp 就是它）在 sing-box 1.11 起是 endpoint 而不是 outbound（旧的出站类型在 1.14 已删），
	// 但标签与出站同一个命名空间、可以被规则、分组、detour 当出站引用（实测 1.14.4），所以在面板里仍是出站的一种，
	// 只是 core.Builder 把它写进 endpoints。
	WireGuard Type = "wireguard"
	// Tor 由 sing-box 拉起外部的 tor 进程（核心 1.14 起总是编译了它，不需要 tag，但机器上要装 tor），只转发 TCP。
	Tor Type = "tor"
)

// Types 按界面展示的顺序返回所有类型。
func Types() []Type {
	return []Type{SOCKS, HTTP, Shadowsocks, WireGuard, Tor, Selector, URLTest, Direct}
}

// BuiltinDirect 是面板内置的直连出站，不在库里、不能改也不能删，其他出站可以引用它（分组成员）。
// core.Builder 总把它写成配置里的第一个出站：没有路由规则命中时 sing-box 把流量交给第一个出站，
// 所以新增出站不会改变现有流量的走向。
const BuiltinDirect = "direct"

// Outbound 是一个出站。Tag 就是它在 sing-box 里的标签，也是分组成员、detour（以及 5.2 的路由规则）引用它的名字。
// Options 落库为一列 JSON，同一套 json 标签也是 HTTP API 的形状。
type Outbound struct {
	ID        int64     `json:"id"`
	Tag       string    `json:"tag"`
	Type      Type      `json:"type"`
	Options   Options   `json:"options"`
	CreatedAt time.Time `json:"created_at"`
	// SealedKey 是加密后的 WireGuard 私钥（base64，见 key.go），库里单独一列。json:"-" 让它不可能经 API 出去：
	// 私钥只写不读，响应里只有由它算出的 Options.PublicKey。
	SealedKey string `json:"-"`
}

// Options 是各类型的参数，不同类型用到的字段不同，不适用的字段在规范化时被清掉。
// 哪种类型有哪些字段只在 spec.go 的 specs 里写一遍（前端也按它渲染表单）。
type Options struct {
	// 代理（socks、http、shadowsocks）。
	Server   string `json:"server,omitempty"`
	Port     int    `json:"port,omitempty"`
	Username string `json:"username,omitempty"` // socks、http
	Password string `json:"password,omitempty"` // socks、http、shadowsocks
	Method   string `json:"method,omitempty"`   // shadowsocks 的加密方式
	TLS      bool   `json:"tls,omitempty"`      // http：经 TLS 连接代理（HTTPS 代理），证书一律校验
	// Detour 是链式代理：先经这个出站（tag）再连到 Server。
	Detour string `json:"detour,omitempty"`

	// direct：从哪块网卡、哪个源地址出去（多 IP 的服务器选出口）。
	BindInterface string `json:"bind_interface,omitempty"`
	Inet4Bind     string `json:"inet4_bind_address,omitempty"`
	Inet6Bind     string `json:"inet6_bind_address,omitempty"`

	// 分组（selector、urltest）：成员是其他出站的 tag。
	Members   []string `json:"members,omitempty"`
	Default   string   `json:"default,omitempty"`   // selector：缺省选中的成员，空即第一个
	URL       string   `json:"url,omitempty"`       // urltest：测速地址
	Interval  int      `json:"interval,omitempty"`  // urltest：测速间隔，秒
	Tolerance int      `json:"tolerance,omitempty"` // urltest：延迟差在这个毫秒数之内不切换

	// wireguard：对端是上面的 Server、Port（wg-quick 的 Endpoint）。
	Address []string `json:"address,omitempty"` // 本端地址，带前缀
	// PrivateKey 只在请求里出现（base64）：Service 加密成 Outbound.SealedKey 后清空，库里与响应里都没有它；
	// 编辑时留空即保持原值。Builder 解密后临时填回来写进配置。
	PrivateKey    string   `json:"private_key,omitempty"`
	PublicKey     string   `json:"public_key,omitempty"` // 本端公钥，由私钥算出、只读；有它即"私钥已设置"
	PeerPublicKey string   `json:"peer_public_key,omitempty"`
	AllowedIPs    []string `json:"allowed_ips,omitempty"`
	MTU           int      `json:"mtu,omitempty"`
	Reserved      string   `json:"reserved,omitempty"` // 3 个字节，规范写法 "a,b,c"（Warp 的 client_id）
}

// InputError 表示请求的内容不合法，Msg 可以直接给用户看。httpapi 映射成 400。
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }

func invalid(msg string) error { return &InputError{Msg: msg} }

// ConflictError 表示与已有出站冲突（tag 重复），或出站还被引用着不能删、不能改名。httpapi 映射成 409。
type ConflictError struct{ Msg string }

func (e *ConflictError) Error() string { return e.Msg }

// WarpFailure 是 Warp 注册失败的种类，前端据此给出不同的说明。
type WarpFailure string

const (
	WarpUnreachable WarpFailure = "unreachable"  // 连不上注册接口（网络不通、超时、TLS 失败）
	WarpRejected    WarpFailure = "rejected"     // 接口拒绝了请求（非 2xx，如 429、403）
	WarpBadResponse WarpFailure = "bad_response" // 接口答了，但内容认不出（格式变了）
)

// WarpError 表示向 Cloudflare 注册 Warp 设备失败。Msg 里没有私钥（私钥从不离开本机）。httpapi 映射成 502。
type WarpError struct {
	Kind WarpFailure
	Msg  string
}

func (e *WarpError) Error() string { return e.Msg }

// ErrNotFound 表示没有这个出站。
var ErrNotFound = errors.New("outbound not found")
