package inbound

import (
	"fmt"
	"net/netip"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/KnifelfStudio/cantabox/internal/hostname"
)

const (
	// 借用握手的默认站点：大站、全球可达、支持 TLS 1.3，客户端无需改 SNI 之外的任何东西。
	defaultRealityServer = "www.microsoft.com"
	defaultRealityPort   = 443

	maxNameRunes = 64
)

// spec 描述一种协议允许什么、默认什么。每种协议一条，加协议就是加一条，不在别处堆 switch。
// sing-box 配置的生成不在这里（见 core.Builder），这里只管"用户能填什么"。
type spec struct {
	tlsModes   []TLSMode       // 允许的 TLS 方式；第一个是默认
	transports []TransportType // 允许的传输；nil 表示没有传输层（基于 QUIC 的协议）
	options    func(*Options) error
	// tlsTuning 是证书模式下管理员能调的 TLS 项。QUIC 协议只有 TLS 1.3，版本与套件没有可调的；
	// Hysteria2 与 Naive 的 ALPN 由协议定死（h3、h2），改了只会连不上。
	tlsTuning TLSTuning
	// userRouting：sing-box 的这种入站会把认证出的用户名（配置里的用户名，即用户的名称）交给路由，路由规则的用户条件（auth_user）
	// 才能命中经它进来的连接（5.5）。七种协议都核实过（1.14.4 源码与实测）：TCP 与 UDP 两条路径都设置 metadata.User，
	// VLESS/VMess 的 Mux.cool 与 XUDP 子连接沿用同一个 context，sing-mux 多路复用的子流从 context 复制它，
	// AnyTLS 的 UDP（UoT）复用外层连接的它，Naive 的 HTTP/2 与 HTTP/3 都设置；VLESS 的 Vision、Reality 不影响。
	// 写成字段而不是假定"都支持"：将来的协议或核心版本不支持时，页面据此提示，而不是让规则悄悄不命中。
	userRouting bool
	// multiplex：入站能开 sing-mux 多路复用（VLESS、VMess、Trojan；QUIC 协议自带复用，AnyTLS 与 Naive 在 sing-box 里没有这一节）。
	multiplex bool
}

var specs = map[Protocol]spec{
	// Reality 不需要证书，所以是 VLESS 的默认：只填名称就能得到一个可用的入站。
	VLESS:  {tlsModes: []TLSMode{TLSReality, TLSCert, TLSNone}, transports: []TransportType{TransportTCP, TransportWS, TransportGRPC, TransportHTTPUpgrade}, options: muxOptions, multiplex: true, tlsTuning: tuneAll, userRouting: true},
	VMess:  {tlsModes: []TLSMode{TLSNone, TLSCert}, transports: []TransportType{TransportTCP, TransportWS, TransportGRPC, TransportHTTPUpgrade}, options: muxOptions, multiplex: true, tlsTuning: tuneAll, userRouting: true},
	Trojan: {tlsModes: []TLSMode{TLSCert, TLSNone}, transports: []TransportType{TransportTCP, TransportWS, TransportGRPC, TransportHTTPUpgrade}, options: trojanOptions, multiplex: true, tlsTuning: tuneAll, userRouting: true},
	// 下面四种协议在 sing-box 里要么强制 TLS（Hysteria2、TUIC、Naive 基于 QUIC），要么不带 TLS 没有意义（AnyTLS）。
	Hysteria2: {tlsModes: []TLSMode{TLSCert}, options: hysteria2Options, tlsTuning: TLSTuning{SNI: true}, userRouting: true},
	TUIC:      {tlsModes: []TLSMode{TLSCert}, options: tuicOptions, tlsTuning: TLSTuning{SNI: true, ALPN: true}, userRouting: true},
	AnyTLS:    {tlsModes: []TLSMode{TLSCert}, options: anytlsOptions, tlsTuning: tuneAll, userRouting: true},
	Naive:     {tlsModes: []TLSMode{TLSCert}, tlsTuning: TLSTuning{SNI: true}, userRouting: true},
	// Snell 自带加密，没有 TLS 也没有传输层。userRouting 没有核实（没读过 sing-box 的 Snell 入站源码），
	// 保守写 false：规则的用户条件对它是否命中不确定时，页面提示比悄悄不命中好。
	Snell: {tlsModes: []TLSMode{TLSNone}, options: snellOptions},
}

var tuneAll = TLSTuning{SNI: true, ALPN: true, Versions: true}

// Normalize 补全默认值并校验 in：创建与编辑都走它，保证落库的入站总是完整且合法的。
// 它是幂等的——对规范化过的入站再调一次不改变任何字段（编辑时 Reality 密钥因此保持不变）。
// 对不适用于所选协议或模式的字段，直接清掉而不是报错，这样前端切换协议后不必逐个字段清理。
func Normalize(in *Inbound) error {
	sp, ok := specs[in.Protocol]
	if !ok {
		return invalid(fmt.Sprintf("unsupported protocol %q", in.Protocol))
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || utf8.RuneCountInString(in.Name) > maxNameRunes {
		return invalid(fmt.Sprintf("name must be 1-%d characters", maxNameRunes))
	}
	if err := validatePort(in.Port); err != nil {
		return err
	}
	in.NodeAddress = strings.TrimSpace(in.NodeAddress)
	if in.NodeAddress != "" && !hostname.Valid(in.NodeAddress) {
		return invalid("node_address must be a host name or an IP address, without scheme or port")
	}
	if err := normalizeListener(&in.Listener, in.Network()); err != nil {
		return err
	}
	if err := normalizeTLS(&in.TLS, sp); err != nil {
		return err
	}
	if err := normalizeTransport(in, sp); err != nil {
		return err
	}
	if err := normalizeOptions(&in.Options, sp); err != nil {
		return err
	}
	// 回落只在纯 TCP 上有效：sing-box 的 check 放行 ws 等传输加回落，但探测请求拿不到回应（实测），留着只会误导。
	if in.Transport.Type != TransportTCP {
		in.Options.Fallback = nil
	}
	return nil
}

func validatePort(p int) error {
	switch {
	case p < 1 || p > 65535:
		return invalid("port must be between 1 and 65535")
	case p == 80 || p == 443:
		// 80 给证书的 HTTP-01 验证用，443 留给面板前面可能有的 HTTPS 入口。
		return invalid("port 80 and 443 are reserved")
	}
	return nil
}

func normalizeTLS(t *TLS, sp spec) error {
	if t.Mode == "" {
		t.Mode = sp.tlsModes[0]
	}
	if !slices.Contains(sp.tlsModes, t.Mode) {
		return invalid(fmt.Sprintf("tls mode %q is not available for this protocol", t.Mode))
	}
	switch t.Mode {
	case TLSCert:
		t.Reality = nil
		if err := normalizeCertSource(t); err != nil {
			return err
		}
		return normalizeTLSTuning(t, sp.tlsTuning)
	case TLSReality:
		t.CertID, t.CertificatePath, t.KeyPath = 0, "", ""
		t.ServerName, t.ALPN, t.MinVersion, t.MaxVersion, t.CipherSuites = "", nil, "", "", nil
		if t.Reality == nil {
			t.Reality = &Reality{}
		}
		return normalizeReality(t.Reality)
	default: // TLSNone
		*t = TLS{Mode: TLSNone}
	}
	return nil
}

func normalizeCertSource(t *TLS) error {
	switch {
	case t.CertID < 0:
		return invalid("cert_id must be the id of a panel certificate")
	case t.CertID > 0:
		// 两种来源同时给出说明请求自相矛盾，不替用户挑一个。
		if t.CertificatePath != "" || t.KeyPath != "" {
			return invalid("choose either a panel certificate (cert_id) or certificate and key file paths, not both")
		}
		return nil
	}
	if t.CertificatePath == "" || t.KeyPath == "" {
		return invalid("a panel certificate (cert_id) or a certificate and a private key file are required for TLS")
	}
	if !filepath.IsAbs(t.CertificatePath) || !filepath.IsAbs(t.KeyPath) {
		return invalid("certificate and key paths must be absolute")
	}
	return nil
}

// 服务端 TLS 能调的取值。版本只给 1.2 与 1.3：1.0/1.1 早已被浏览器与 Go 的缺省弃用。
// 套件取 sing-box 文档里"TLS 1.0–1.2"的那些；TLS 1.3 的套件不可配置，列出来也不会生效。
var (
	tlsVersions  = []string{"1.2", "1.3"}
	tlsALPNs     = []string{"h3", "h2", "http/1.1"}
	cipherSuites = []string{
		"TLS_RSA_WITH_AES_128_CBC_SHA", "TLS_RSA_WITH_AES_256_CBC_SHA",
		"TLS_RSA_WITH_AES_128_GCM_SHA256", "TLS_RSA_WITH_AES_256_GCM_SHA384",
		"TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA", "TLS_ECDHE_ECDSA_WITH_AES_256_CBC_SHA",
		"TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA", "TLS_ECDHE_RSA_WITH_AES_256_CBC_SHA",
		"TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256", "TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384",
		"TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256", "TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384",
		"TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256", "TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256",
	}
)

// CipherSuites 是服务端 TLS 允许选的密码套件，页面据此列出选项。
func CipherSuites() []string { return slices.Clone(cipherSuites) }

// normalizeTLSTuning 校验证书模式下的 SNI、ALPN、版本范围、套件；这个协议调不了的项直接清掉。
func normalizeTLSTuning(t *TLS, tune TLSTuning) error {
	if !tune.SNI {
		t.ServerName = ""
	}
	if !tune.ALPN {
		t.ALPN = nil
	}
	if !tune.Versions {
		t.MinVersion, t.MaxVersion, t.CipherSuites = "", "", nil
	}

	t.ServerName = strings.TrimSpace(t.ServerName)
	if t.ServerName != "" && (!hostRe.MatchString(t.ServerName) || len(t.ServerName) > 253) {
		return invalid("tls server name must be a bare host name such as example.com")
	}
	if t.ServerName != "" {
		if _, err := netip.ParseAddr(t.ServerName); err == nil {
			return invalid("tls server name must be a host name, not an IP address")
		}
	}

	for _, a := range t.ALPN {
		if !slices.Contains(tlsALPNs, a) {
			return invalid(fmt.Sprintf("tls alpn %q is not supported, choose from %s", a, strings.Join(tlsALPNs, ", ")))
		}
	}
	t.ALPN = slices.Compact(slices.Clone(t.ALPN)) // 重复的没有意义；顺序是偏好顺序，保留
	if len(t.ALPN) == 0 {
		t.ALPN = nil
	}

	for _, v := range []string{t.MinVersion, t.MaxVersion} {
		if v != "" && !slices.Contains(tlsVersions, v) {
			return invalid("tls version must be 1.2 or 1.3")
		}
	}
	if t.MinVersion == "1.3" && t.MaxVersion == "1.2" {
		return invalid("tls minimum version must not be above the maximum version")
	}
	for _, c := range t.CipherSuites {
		if !slices.Contains(cipherSuites, c) {
			return invalid(fmt.Sprintf("unknown tls cipher suite %q", c))
		}
	}
	// 最低版本是 1.3 时套件不起作用（1.3 的套件不可配置），留着只会让页面显示一个无效的设置。
	if len(t.CipherSuites) == 0 || t.MinVersion == "1.3" {
		t.CipherSuites = nil
	} else {
		t.CipherSuites = slices.Compact(slices.Clone(t.CipherSuites))
	}
	return nil
}

// normalizeListener：地址必须是 IP（sing-box 的 listen 不解析域名），空表示 ::（双栈）。
// TCP Fast Open 与 MPTCP 只对 TCP 监听有意义，QUIC 协议（UDP）清掉。
func normalizeListener(l *Listener, network string) error {
	l.Address = strings.TrimSpace(l.Address)
	if l.Address != "" {
		a, err := netip.ParseAddr(l.Address)
		if err != nil || a.Zone() != "" {
			return invalid("listen address must be an IP address such as 0.0.0.0 or ::")
		}
		l.Address = a.String()
	}
	if network != "tcp" {
		l.TCPFastOpen, l.MPTCP = false, false
	}
	return nil
}

// hostRe 只接受裸的域名或 IPv4：握手站点会被原样写进 sing-box 配置和客户端的 SNI。
var hostRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$`)

func normalizeReality(r *Reality) error {
	if r.HandshakeServer == "" {
		r.HandshakeServer = defaultRealityServer
	}
	if !hostRe.MatchString(r.HandshakeServer) || len(r.HandshakeServer) > 253 {
		return invalid("reality handshake server must be a bare host name such as www.microsoft.com")
	}
	if r.HandshakePort == 0 {
		r.HandshakePort = defaultRealityPort
	}
	if r.HandshakePort < 1 || r.HandshakePort > 65535 {
		return invalid("reality handshake port must be between 1 and 65535")
	}

	if r.PrivateKey == "" {
		k, err := newRealityPrivateKey()
		if err != nil {
			return err
		}
		r.PrivateKey = k
	}
	pub, err := realityPublicKey(r.PrivateKey)
	if err != nil {
		return invalid("reality private key must be a base64url-encoded X25519 key")
	}
	r.PublicKey = pub // 总是由私钥推出，忽略请求里带来的值

	if r.ShortID == "" {
		id, err := randomHex(8)
		if err != nil {
			return err
		}
		r.ShortID = id
	}
	if !validShortID(r.ShortID) {
		return invalid("reality short id must be an even number of hex characters, at most 16")
	}
	return nil
}

var shortIDRe = regexp.MustCompile(`^[0-9a-fA-F]{2,16}$`)

func validShortID(s string) bool { return len(s)%2 == 0 && shortIDRe.MatchString(s) }

// 传输参数里的名称与 Host 会进配置和链接，限制字符集以免带入空白或引号。
var (
	serviceNameRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	pathRe        = regexp.MustCompile(`^/[A-Za-z0-9._~!$&'()*+,;=:@/%-]{0,127}$`)
)

func normalizeTransport(in *Inbound, sp spec) error {
	t := &in.Transport
	if sp.transports == nil {
		if t.Type != "" && t.Type != TransportTCP {
			return invalid("this protocol has no transport layer")
		}
		*t = Transport{}
		return nil
	}
	if t.Type == "" {
		t.Type = TransportTCP
	}
	if !slices.Contains(sp.transports, t.Type) {
		return invalid(fmt.Sprintf("transport %q is not available for this protocol", t.Type))
	}
	// Reality 伪装的是一次普通的 TLS 握手，只能承载在 tcp 或 gRPC（HTTP/2）上，WebSocket 与 HTTPUpgrade 不行。
	if in.TLS.Mode == TLSReality && (t.Type == TransportWS || t.Type == TransportHTTPUpgrade) {
		return invalid("reality cannot be used with websocket or httpupgrade, choose tcp or grpc")
	}

	switch t.Type {
	case TransportWS, TransportHTTPUpgrade:
		t.ServiceName = ""
		if t.Path == "" {
			p, err := randomHex(4)
			if err != nil {
				return err
			}
			t.Path = "/" + p
		}
		if !pathRe.MatchString(t.Path) {
			return invalid("websocket path must start with / and contain only URL-safe characters")
		}
		if strings.ContainsAny(t.Host, " \t\r\n\"'\\") {
			return invalid("websocket host must not contain whitespace or quotes")
		}
	case TransportGRPC:
		t.Path, t.Host = "", ""
		if t.ServiceName == "" {
			s, err := randomHex(4)
			if err != nil {
				return err
			}
			t.ServiceName = s
		}
		if !serviceNameRe.MatchString(t.ServiceName) {
			return invalid("grpc service name may only contain letters, digits, dot, underscore and dash")
		}
	default: // tcp
		*t = Transport{Type: TransportTCP}
	}
	return nil
}

func normalizeOptions(o *Options, sp spec) error {
	if sp.options == nil {
		*o = Options{}
		return nil
	}
	return sp.options(o)
}

// maxMbps 只是防手滑（多写了几个零）的上限：10 Tbps 的服务器还不存在。
const maxMbps = 1_000_000

// muxOptions 只留多路复用的两个开关；padding 脱离多路复用没有意义，一并清掉。
func muxOptions(o *Options) error {
	*o = Options{Multiplex: o.Multiplex, MultiplexPadding: o.Multiplex && o.MultiplexPadding}
	return nil
}

func anytlsOptions(o *Options) error {
	scheme, err := normalizePaddingScheme(o.PaddingScheme)
	*o = Options{PaddingScheme: scheme}
	return err
}

func trojanOptions(o *Options) error {
	*o = Options{Multiplex: o.Multiplex, MultiplexPadding: o.Multiplex && o.MultiplexPadding, Fallback: o.Fallback}
	return normalizeFallback(&o.Fallback)
}

// normalizeFallback：服务器与端口都留空表示不回落；只填一个或填得不合法报错。
func normalizeFallback(f **Fallback) error {
	if *f == nil {
		return nil
	}
	c := **f
	c.Server = strings.TrimSpace(c.Server)
	if c.Server == "" && c.Port == 0 {
		*f = nil
		return nil
	}
	if !hostname.Valid(c.Server) {
		return invalid("fallback server must be a host name or an IP address, without scheme or port")
	}
	if c.Port < 1 || c.Port > 65535 {
		return invalid("fallback port must be between 1 and 65535")
	}
	*f = &c
	return nil
}

func hysteria2Options(o *Options) error {
	*o = Options{
		ObfsPassword: o.ObfsPassword, Masquerade: o.Masquerade, PortRange: o.PortRange,
		UpMbps: o.UpMbps, DownMbps: o.DownMbps, IgnoreClientBandwidth: o.IgnoreClientBandwidth,
	}
	if o.UpMbps < 0 || o.UpMbps > maxMbps || o.DownMbps < 0 || o.DownMbps > maxMbps {
		return invalid(fmt.Sprintf("hysteria2 bandwidth must be between 0 and %d Mbps", maxMbps))
	}
	// 设了带宽是"禁止客户端用 BBR"，忽略客户端带宽是"命令客户端用 BBR"，两个方向相反（sing-box 同样拒绝）。
	if o.IgnoreClientBandwidth && (o.UpMbps > 0 || o.DownMbps > 0) {
		return invalid("hysteria2 bandwidth limits and ignore_client_bandwidth cannot be used together")
	}
	var err error
	if o.PortRange, err = normalizePortRange(o.PortRange); err != nil {
		return err
	}
	return normalizeMasquerade(&o.Masquerade)
}

const maxPortSegments = 16

// normalizePortRange 校验端口跳跃范围 "20000-30000,40000-40100"：每段起点小于终点、都在 1–65535 内、段与段不重叠
// （nft 的区间集合不接受重叠），并去掉空白、按起点排序，让同一组范围只有一种写法。
func normalizePortRange(s string) (string, error) {
	if strings.TrimSpace(s) == "" {
		return "", nil
	}
	bad := invalid("hysteria2 port range must look like 20000-30000,40000-40100 (ports 1-65535, start below end, no overlap)")
	segs := strings.Split(s, ",")
	if len(segs) > maxPortSegments {
		return "", invalid(fmt.Sprintf("hysteria2 port range allows at most %d segments", maxPortSegments))
	}
	ranges := make([][2]int, 0, len(segs))
	for _, seg := range segs {
		seg = strings.TrimSpace(seg)
		var r [2]int
		if n, err := fmt.Sscanf(seg, "%d-%d", &r[0], &r[1]); n != 2 || err != nil ||
			r[0] < 1 || r[1] > 65535 || r[0] >= r[1] || seg != fmt.Sprintf("%d-%d", r[0], r[1]) {
			return "", bad
		}
		ranges = append(ranges, r)
	}
	slices.SortFunc(ranges, func(a, b [2]int) int { return a[0] - b[0] })
	out := make([]string, len(ranges))
	for i, r := range ranges {
		if i > 0 && r[0] <= ranges[i-1][1] {
			return "", bad
		}
		out[i] = fmt.Sprintf("%d-%d", r[0], r[1])
	}
	return strings.Join(out, ","), nil
}

// 应答头只允许 HTTP 的 token 字符，值不能含换行：它们会原样进应答。
var headerNameRe = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+.^_`|~-]{1,64}$")

const (
	maxMasqueradeContent = 8 << 10
	maxMasqueradeHeaders = 16
)

// normalizeMasquerade 校验并整理 Hysteria2 的伪装应答：类型不同字段不同，不属于所选类型的清掉。
func normalizeMasquerade(mp **Masquerade) error {
	m := *mp
	if m == nil || m.Type == "" {
		*mp = nil // 不伪装：sing-box 对认证失败的请求回 404
		return nil
	}
	switch m.Type {
	case "proxy":
		*m = Masquerade{Type: m.Type, URL: m.URL, RewriteHost: m.RewriteHost}
		u, err := url.Parse(m.URL)
		// 反向代理只代到 http(s) 网站；本地目录要明说用 file 类型。
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return invalid("masquerade proxy URL must be an http or https URL")
		}
	case "file":
		*m = Masquerade{Type: m.Type, Directory: m.Directory}
		// 目录里的东西会被任何人读到，所以必须是绝对路径、不能是根目录：写错一个字就把整台机器摆出去不是我们想要的后果。
		if !filepath.IsAbs(m.Directory) || filepath.Clean(m.Directory) == string(filepath.Separator) {
			return invalid("masquerade directory must be an absolute path other than /")
		}
		m.Directory = filepath.Clean(m.Directory)
	case "string":
		*m = Masquerade{Type: m.Type, StatusCode: m.StatusCode, Headers: m.Headers, Content: m.Content}
		if m.StatusCode == 0 {
			m.StatusCode = 200
		}
		if m.StatusCode < 100 || m.StatusCode > 599 {
			return invalid("masquerade status code must be between 100 and 599")
		}
		if len(m.Content) > maxMasqueradeContent {
			return invalid(fmt.Sprintf("masquerade content must be at most %d bytes", maxMasqueradeContent))
		}
		if len(m.Headers) > maxMasqueradeHeaders {
			return invalid(fmt.Sprintf("masquerade allows at most %d headers", maxMasqueradeHeaders))
		}
		for k, v := range m.Headers {
			if !headerNameRe.MatchString(k) || strings.ContainsAny(v, "\r\n") {
				return invalid(fmt.Sprintf("masquerade header %q is not valid", k))
			}
		}
		if len(m.Headers) == 0 {
			m.Headers = nil
		}
	default:
		return invalid("masquerade type must be proxy, file or string")
	}
	return nil
}

const maxAuthTimeout = 60

func tuicOptions(o *Options) error {
	*o = Options{CongestionControl: o.CongestionControl, ZeroRTT: o.ZeroRTT, AuthTimeout: o.AuthTimeout}
	if o.AuthTimeout < 0 || o.AuthTimeout > maxAuthTimeout {
		return invalid(fmt.Sprintf("tuic auth timeout must be between 0 and %d seconds", maxAuthTimeout))
	}
	if o.CongestionControl == "" {
		o.CongestionControl = "bbr"
	}
	if !slices.Contains([]string{"bbr", "cubic", "new_reno"}, o.CongestionControl) {
		return invalid("tuic congestion control must be bbr, cubic or new_reno")
	}
	return nil
}

// snellPSKRe 限定在 URL 的"非保留字符"里：PSK 要原样进分享链接与各格式的订阅；长度下限 12 字节是版本 6 的要求，
// 版本 5 没有明说，两个版本用同一条规则，免得切版本时才发现密钥不合格。
var snellPSKRe = regexp.MustCompile(`^[A-Za-z0-9._~-]{12,255}$`)

func snellOptions(o *Options) error {
	*o = Options{SnellVersion: o.SnellVersion, PSK: o.PSK, ObfsMode: o.ObfsMode, Shaping: o.Shaping}
	if o.SnellVersion == 0 {
		o.SnellVersion = 5 // 现行稳定版；版本 6 是 Surge 的测试版
	}
	switch o.SnellVersion {
	case 5:
		o.Shaping = ""
		if o.ObfsMode == "" {
			o.ObfsMode = "none"
		}
		if !slices.Contains([]string{"none", "http"}, o.ObfsMode) {
			return invalid("snell obfs mode must be none or http")
		}
	case 6:
		o.ObfsMode = ""
		if o.Shaping == "" {
			o.Shaping = "default"
		}
		if !slices.Contains([]string{"default", "unshaped", "unsafe-raw"}, o.Shaping) {
			return invalid("snell shaping must be default, unshaped or unsafe-raw")
		}
	default:
		return invalid("snell version must be 5 or 6")
	}
	if o.PSK == "" {
		k, err := randomHex(16)
		if err != nil {
			return err
		}
		o.PSK = k
	}
	if !snellPSKRe.MatchString(o.PSK) {
		return invalid("snell psk must be 12-255 characters from A-Z, a-z, 0-9, '.', '_', '~' and '-'")
	}
	return nil
}
