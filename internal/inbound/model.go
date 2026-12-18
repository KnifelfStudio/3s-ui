// Package inbound 是入站（sing-box 的监听端点）的领域模块：模型、各协议的规则、增删改查与"改完即生效"的流程。
// 这里只表达"用户想要什么样的入站"，sing-box 的配置 JSON 由 core.Builder 生成（只有 core 认识那个结构）。
package inbound

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Protocol 是入站协议。只支持这八种，不做 Shadowsocks 等其他协议。
type Protocol string

const (
	VLESS     Protocol = "vless"
	VMess     Protocol = "vmess"
	Trojan    Protocol = "trojan"
	Hysteria2 Protocol = "hysteria2"
	TUIC      Protocol = "tuic"
	AnyTLS    Protocol = "anytls"
	Naive     Protocol = "naive"
	Snell     Protocol = "snell"
)

// Protocols 按界面展示的顺序返回所有支持的协议。
func Protocols() []Protocol {
	return []Protocol{VLESS, VMess, Trojan, Hysteria2, TUIC, AnyTLS, Naive, Snell}
}

// TLSMode 是入站的传输层安全方式。
type TLSMode string

const (
	TLSNone    TLSMode = "none"
	TLSCert    TLSMode = "tls"     // 用证书文件做 TLS
	TLSReality TLSMode = "reality" // 借用别人的 TLS 握手，不需要证书（仅 VLESS）
)

// TransportType 是 TLS 之上的传输方式；没有这一层的协议（基于 QUIC 的 Hysteria2、TUIC 等）不使用它。
type TransportType string

const (
	TransportTCP  TransportType = "tcp" // 直接承载，没有额外的传输层
	TransportWS   TransportType = "ws"
	TransportGRPC TransportType = "grpc"
	// HTTPUpgrade 握手是一次 HTTP Upgrade，之后就是裸流，没有 WebSocket 的帧；同样能经 CDN，路径与 Host 与 ws 共用字段。
	TransportHTTPUpgrade TransportType = "httpupgrade"
)

// Inbound 是一个入站。tls / transport / options 三块各自落库为一列 JSON，所以字段都带 json 标签；
// 同一套标签也是 HTTP API 的形状。
type Inbound struct {
	ID       int64    `json:"id"`
	Name     string   `json:"name"`
	Protocol Protocol `json:"protocol"`
	Port     int      `json:"port"` // 监听端口就是对外端口，不做映射
	Enabled  bool     `json:"enabled"`
	// NodeAddress 是客户端连这个入站用的主机名或 IP（套 CDN、换域名伪装时与别的入站不同）；
	// 空表示沿用设置里的全局节点地址。只进分享链接与订阅，不进服务端配置。
	NodeAddress string `json:"node_address,omitempty"`

	Listener  Listener  `json:"listener"`
	TLS       TLS       `json:"tls"`
	Transport Transport `json:"transport"`
	Options   Options   `json:"options"`
	CreatedAt time.Time `json:"created_at"`
}

// Listener 是入站在服务器上怎么监听：地址与 socket 选项（sing-box 的 Listen Fields）。都是缺省值时一个字段也不写进配置。
type Listener struct {
	Address     string `json:"address,omitempty"`        // 空表示 ::（双栈）；只能是 IP 地址
	TCPFastOpen bool   `json:"tcp_fast_open,omitempty"`  // 仅 TCP 协议
	MPTCP       bool   `json:"tcp_multi_path,omitempty"` // 仅 TCP 协议
}

// TLS 描述入站的 TLS。证书模式下证书有两种来源，二者互斥：CertID 引用面板管理的证书（certs 表的 id，
// 文件路径由 core.Builder 在生成配置时查出，续签后路径不变），或者手动填写的两个文件路径（外部签发的证书）。
type TLS struct {
	Mode            TLSMode  `json:"mode"`
	CertID          int64    `json:"cert_id,omitempty"`          // 仅 TLSCert：面板证书
	CertificatePath string   `json:"certificate_path,omitempty"` // 仅 TLSCert：手动指定
	KeyPath         string   `json:"key_path,omitempty"`         // 仅 TLSCert：手动指定
	Reality         *Reality `json:"reality,omitempty"`          // 仅 TLSReality

	// 以下只在证书模式、且协议允许时有意义（见 spec.tlsTuning），其余在规范化时清掉。
	// ServerName 是客户端握手用的 SNI：写进分享链接与订阅，不写进服务端配置——sing-box 的服务端不校验它（实测），
	// 证书对不上节点地址时（用 IP 连、证书签给域名）靠它让客户端用对名字。
	ServerName   string   `json:"server_name,omitempty"`
	ALPN         []string `json:"alpn,omitempty"`          // 服务端按它协商，客户端必须发同样的值
	MinVersion   string   `json:"min_version,omitempty"`   // 1.2 或 1.3，空为 sing-box 缺省（最低 1.2）
	MaxVersion   string   `json:"max_version,omitempty"`   // 1.2 或 1.3，空为 sing-box 缺省（最高 1.3）
	CipherSuites []string `json:"cipher_suites,omitempty"` // 仅 TLS 1.2 及以下有意义；空为 Go 的安全缺省
}

// TLSTuning 说明一种协议的 TLS 能调哪几项。QUIC 协议只有 TLS 1.3，没有版本与套件可调。
type TLSTuning struct {
	SNI      bool `json:"sni"`
	ALPN     bool `json:"alpn"`
	Versions bool `json:"versions"` // 最低/最高版本与密码套件
}

// PanelCert 是入站引用的面板证书在 inbound 看来的样子：只关心能不能用、文件在哪。
// inbound 不依赖 cert 包，由 store 从 certs 表读出。
type PanelCert struct {
	Domain            string
	Issued            bool // 已签发且有文件；没签发出来的证书不能绑定（sing-box 加载不了，Apply 会失败）
	CertFile, KeyFile string
}

// Reality 是 Reality 的服务端参数。私钥可由用户给出（沿用别处已经发给客户端的密钥），省略则自动生成；
// 公钥总是由私钥推出，不接受客户端传来的值，所以二者不会不一致。
type Reality struct {
	HandshakeServer string `json:"handshake_server"` // 被借用握手的真实站点，同时是客户端的 SNI
	HandshakePort   int    `json:"handshake_port"`
	ShortID         string `json:"short_id"` // 十六进制，最长 16 个字符
	PrivateKey      string `json:"private_key"`
	PublicKey       string `json:"public_key"`
}

// Masquerade 是 Hysteria2 对认证失败的请求（浏览器、扫描器）的应答，让这个端口看起来是个普通的 HTTP/3 网站。
// 三种类型各用各的字段，规范化时清掉不属于所选类型的。不配置时 sing-box 返回 404。
type Masquerade struct {
	Type        string            `json:"type"`                   // proxy / file / string
	URL         string            `json:"url,omitempty"`          // proxy：反向代理的目标
	RewriteHost bool              `json:"rewrite_host,omitempty"` // proxy：把 Host 头改成目标的
	Directory   string            `json:"directory,omitempty"`    // file：文件服务的根目录
	StatusCode  int               `json:"status_code,omitempty"`  // string：固定应答的状态码
	Headers     map[string]string `json:"headers,omitempty"`      // string：固定应答的头
	Content     string            `json:"content,omitempty"`      // string：固定应答的内容
}

// Transport 描述 TLS 之上的传输。
type Transport struct {
	Type        TransportType `json:"type,omitempty"`
	Path        string        `json:"path,omitempty"`         // ws
	Host        string        `json:"host,omitempty"`         // ws 的 Host 头，可空
	ServiceName string        `json:"service_name,omitempty"` // grpc
}

// Options 是协议专属的参数。不同协议用到的字段不同，不适用的字段在规范化时被清掉。
type Options struct {
	ObfsPassword string      `json:"obfs_password,omitempty"` // Hysteria2：Salamander 混淆密码
	Masquerade   *Masquerade `json:"masquerade,omitempty"`    // Hysteria2：对非代理请求怎么应答
	// Hysteria2 端口跳跃的范围，规范化后形如 "20000-30000,40000-40100"（互不重叠，按起点排序）。
	// 写进分享链接与订阅让客户端轮换端口；服务器上把这些 UDP 端口转发到入站端口由 portfwd 配（见 app.inboundTx）。
	PortRange string `json:"port_range,omitempty"`
	// Hysteria2 服务端的最大带宽（Mbps，0 为不限）。设了之后服务端禁止客户端用 BBR；IgnoreClientBandwidth 则命令客户端用 BBR，
	// 二者互斥（sing-box 同样规定）。
	UpMbps                int  `json:"up_mbps,omitempty"`
	DownMbps              int  `json:"down_mbps,omitempty"`
	IgnoreClientBandwidth bool `json:"ignore_client_bandwidth,omitempty"`

	CongestionControl string `json:"congestion_control,omitempty"` // TUIC
	ZeroRTT           bool   `json:"zero_rtt,omitempty"`           // TUIC
	AuthTimeout       int    `json:"auth_timeout,omitempty"`       // TUIC：等客户端发认证命令的秒数，0 为 sing-box 缺省（3 秒）

	// Snell。PSK 是服务端密钥，所有用户共用（用户各自的 userkey 是他们的凭据，见 user 包）；
	// 版本 5 有 HTTP 混淆（ObfsMode），版本 6 改为流量整形（Shaping），二者互斥，规范化时清掉不适用的那个。
	SnellVersion int    `json:"snell_version,omitempty"` // 5 或 6
	PSK          string `json:"psk,omitempty"`
	ObfsMode     string `json:"obfs_mode,omitempty"` // 仅版本 5：none / http
	Shaping      string `json:"shaping,omitempty"`   // 仅版本 6：default / unshaped / unsafe-raw

	// VLESS、VMess、Trojan 的多路复用（sing-mux）。服务端开了只是"接受"，客户端要自己也开才会用，所以订阅里会替客户端写上（见 ClientMultiplex）；
	// 分享链接没有标准字段，v2ray 订阅里没有它。Padding 在服务端是"强制"：开了之后没带 padding 的客户端被拒，订阅因此照写。
	Multiplex        bool `json:"multiplex,omitempty"`
	MultiplexPadding bool `json:"multiplex_padding,omitempty"`

	// Trojan 的回落：TLS 握手之后不是合法 Trojan 请求的连接（探测、浏览器）原样转给这个地址，让入站对外像一个普通的 HTTPS 站点。
	// 只有纯 TCP 传输有效，规范化时其他传输清掉（见 Normalize）。服务端行为，客户端与订阅不涉及。
	Fallback *Fallback `json:"fallback,omitempty"`

	// AnyTLS 的 padding scheme，一行一条（见 normalizePaddingScheme），留空用内置方案。
	// 客户端不用配：AnyTLS 协议会把服务端的方案下发给客户端（实测缺省方案的客户端也会采用）。
	PaddingScheme string `json:"padding_scheme,omitempty"`
}

// Fallback 是回落的目标，通常是本机上的网站（127.0.0.1 加端口）。面板不运行网站，目标要管理员自己准备；
// 不要指向面板自己的端口：那会让任何能连上入站的人看到面板的登录页。
type Fallback struct {
	Server string `json:"server"`
	Port   int    `json:"port"`
}

// InputError 表示请求的内容不合法，Msg 可以直接给用户看。httpapi 映射成 400。
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }

func invalid(msg string) error { return &InputError{Msg: msg} }

// ConflictError 表示与已有入站冲突（名称或端口重复）。httpapi 映射成 409。
type ConflictError struct{ Msg string }

func (e *ConflictError) Error() string { return e.Msg }

// ErrNotFound 表示没有这个入站。
var ErrNotFound = errors.New("inbound not found")

// ProtocolInfo 描述一种协议允许的选项，前端据此渲染表单，规则只在 spec 里写一遍。
type ProtocolInfo struct {
	Protocol   Protocol        `json:"protocol"`
	TLSModes   []TLSMode       `json:"tls_modes"`  // 第一个是默认
	Transports []TransportType `json:"transports"` // 空表示没有传输层；第一个是默认
	// UserRouting 表示经这种入站进来的连接能被路由规则的用户条件匹配（5.5，见 spec.userRouting）。
	UserRouting bool `json:"user_routing"`
	// Network 是监听的传输层协议（tcp / udp，见 Inbound.Network）：只有 TCP 协议才有 TCP Fast Open 与 MPTCP 可选。
	Network string `json:"network"`
	// TLSTuning 是证书模式下能调的 TLS 项，页面据此显示控件。
	TLSTuning TLSTuning `json:"tls_tuning"`
	// Multiplex 表示这种协议的入站可以开多路复用，页面据此显示开关。
	Multiplex bool `json:"multiplex"`
}

// Describe 按界面展示的顺序返回所有协议的可选项。
func Describe() []ProtocolInfo {
	out := make([]ProtocolInfo, 0, len(specs))
	for _, p := range Protocols() {
		sp := specs[p]
		out = append(out, ProtocolInfo{
			Protocol:    p,
			TLSModes:    slices.Clone(sp.tlsModes),
			Transports:  append([]TransportType{}, sp.transports...), // nil 也要序列化成 []
			UserRouting: sp.userRouting,
			Network:     Inbound{Protocol: p}.Network(),
			TLSTuning:   sp.tlsTuning,
			Multiplex:   sp.multiplex,
		})
	}
	return out
}

// VisionFlow 是 VLESS 入站要求客户端使用的 flow（空串表示不用）。XTLS Vision 只在 TCP 之上、且有 TLS（证书或 Reality）时可用，
// 并且客户端必须带上同样的 flow，所以这条规则放在入站模型里：服务端配置和订阅（阶段 2）共用，不会各写一份而对不上。
func (in Inbound) VisionFlow() string {
	if in.Protocol != VLESS || in.TLS.Mode == TLSNone {
		return ""
	}
	if in.Transport.Type != "" && in.Transport.Type != TransportTCP {
		return ""
	}
	// Vision 靠识别 TLS 1.3 的握手工作，服务端最高版本压在 1.2 时用不了。
	if in.TLS.MaxVersion == "1.2" {
		return ""
	}
	return "xtls-rprx-vision"
}

// ClientMultiplex 说明订阅要不要替客户端开多路复用（on），以及是否带 padding。同 VisionFlow，服务端配置之外的各处共用这一条规则。
// 带 Vision 流控的入站不写：Vision 是 TCP 自己的快速路径，客户端同时开 mux 时 sing-box 实测仍走 Vision、mux 被绕过，写了只会误导；
// 服务端照常接受，想用 mux 的客户端手动开即可。
func (in Inbound) ClientMultiplex() (padding, on bool) {
	if !in.Options.Multiplex || in.VisionFlow() != "" {
		return false, false
	}
	return in.Options.MultiplexPadding, true
}

// ALPN 是服务端 TLS 要写明、客户端必须发同样值的 ALPN（nil 表示不写，用两端的缺省）。同 VisionFlow，服务端配置、订阅与分享链接共用。
// 只有 TUIC 需要：sing-box 的 TUIC 服务端没有缺省 ALPN，不写就不选任何协议，客户端发了 h3 会失败（"server did not select an ALPN protocol"）；
// 服务端写了，不发 ALPN 的客户端又被拒（"no application protocol"），sing-box 的 TUIC 出站缺省正是不发（实测 1.14.4，四种组合）。
// 所以两端都写 h3：TUIC 的惯例，mihomo 的 TUIC 出站缺省也发 h3。Hysteria2 两端缺省都是 h3，不用写。
//
// 管理员在 TLS 里指定了 ALPN 就用它（规范化保证只有证书模式才有），否则 TUIC 用 h3。
func (in Inbound) ALPN() []string {
	if len(in.TLS.ALPN) > 0 {
		return in.TLS.ALPN
	}
	if in.Protocol != TUIC {
		return nil
	}
	return []string{"h3"}
}

// Network 是入站在服务器上监听的传输层协议：QUIC 的 Hysteria2 与 TUIC 只监听 UDP，其余协议监听 TCP。
// 健康检查（6.3）据此决定怎么确认端口。Naive 在有 TLS 时 sing-box 也会开 QUIC（UDP），但 TCP 是它的主路径、
// 客户端总能退回 TCP，所以只检查 TCP。
func (in Inbound) Network() string {
	if in.Protocol == Hysteria2 || in.Protocol == TUIC {
		return "udp"
	}
	return "tcp"
}

// ListensUDP 说明入站是否监听 UDP 端口：比 Network 宽，Naive 的 QUIC 也算（Naive 总带 TLS），
// 端口跳跃的转发会截走落在范围里的 UDP 端口，所以冲突检查要认它。
func (in Inbound) ListensUDP() bool { return in.Network() == "udp" || in.Protocol == Naive }

// PortRanges 是 PortRange 拆开后的 [起, 止] 列表。PortRange 已经过规范化，这里不再校验。
func (o Options) PortRanges() [][2]int {
	var out [][2]int
	for _, seg := range strings.Split(o.PortRange, ",") {
		var r [2]int
		if n, _ := fmt.Sscanf(seg, "%d-%d", &r[0], &r[1]); n == 2 {
			out = append(out, r)
		}
	}
	return out
}
