package subscription

import (
	"bytes"
	"fmt"
	"slices"

	"go.yaml.in/yaml/v3"

	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/rules"
	"github.com/KnifelfStudio/cantabox/internal/share"
)

// clash 渲染 Clash Meta（mihomo 内核）的配置，Clash Verge Rev、FlClash、Clash Meta for Android 等都是它。
// 字段名以 mihomo 官方文档（wiki.metacubex.one 的 config/proxies）为准，七种协议里它不支持 Naive，
// 也不能连没有 TLS 的 Trojan（Trojan 在 mihomo 里强制 TLS）；这些节点由 Unsupported 报告、Service 跳过。
//
// 骨架是两个策略组：PROXY（选择组，首位是 auto，其后是全部节点）与 auto（自动测速，成员是全部节点）。
// 规则照分流表（Profile.Table；默认表 rules.Table 取自 Loyalsoldier/clash-rules 的白名单模式）写，见 clashTableRules。
type clash struct{}

func (clash) ContentType() string { return "text/yaml; charset=utf-8" }

func (clash) RuleSetFormat() rules.Format { return rules.YAML }

// 配置里固定的名字：策略组与 mihomo 内置的出站名。节点名要避开它们（uniqueTags），
// 内置名之外还有 GLOBAL（mihomo 自动生成的全局组）。
const (
	clashSelect = "PROXY"
	clashAuto   = "AUTO"
	clashTest   = "https://www.gstatic.com/generate_204" // 自动测速用的地址
)

var clashReserved = []string{clashSelect, clashAuto, "DIRECT", "REJECT", "REJECT-DROP", "PASS", "COMPATIBLE", "GLOBAL"}

// clashProtocols 一种协议一条：身份与协议专属参数；与 share 的 linkers、subscription 的 singBoxProtocols 并列，
// 加协议要一起加，没有对应项的协议（Naive）就是 mihomo 不支持，有测试盯着。
var clashProtocols = map[inbound.Protocol]func(share.Node, *clashProxy){
	inbound.VLESS:     clashVLESS,
	inbound.VMess:     clashVMess,
	inbound.Trojan:    clashPassword,
	inbound.Hysteria2: clashHysteria2,
	inbound.TUIC:      clashTUIC,
	inbound.AnyTLS:    clashPassword,
}

func (clash) Unsupported(n share.Node) string {
	if n.Inbound.Protocol == inbound.Snell {
		return "mihomo " + snellNoUserkey
	}
	if _, ok := clashProtocols[n.Inbound.Protocol]; !ok {
		return fmt.Sprintf("mihomo has no %s outbound", n.Inbound.Protocol)
	}
	if n.Inbound.Protocol == inbound.Trojan && n.Inbound.TLS.Mode == inbound.TLSNone {
		return "mihomo always uses TLS for trojan"
	}
	return ""
}

// clashProxy 是 proxies 里的一项。各协议用到的字段不同，没用到的留零值由 omitempty 去掉；
// 用结构体而不是 map 是为了让字段顺序固定（name、type、server 在前），订阅内容稳定、看着也舒服。
// 不写 skip-cert-verify：证书一律校验，理由见 singBoxTLS。
type clashProxy struct {
	Name   string `yaml:"name"`
	Type   string `yaml:"type"`
	Server string `yaml:"server"`
	Port   int    `yaml:"port"`
	UDP    bool   `yaml:"udp"`

	UUID     string `yaml:"uuid,omitempty"`
	Password string `yaml:"password,omitempty"`
	AlterID  *int   `yaml:"alterId,omitempty"` // VMess 必填，0 是合法值，所以要用指针才不会被 omitempty 去掉
	Cipher   string `yaml:"cipher,omitempty"`
	Flow     string `yaml:"flow,omitempty"`

	// 只有 VLESS/VMess 用 servername，其余协议叫 sni（mihomo 的 TLS 文档）。
	TLS               bool       `yaml:"tls,omitempty"`
	ServerName        string     `yaml:"servername,omitempty"`
	SNI               string     `yaml:"sni,omitempty"`
	ALPN              []string   `yaml:"alpn,omitempty"`
	ClientFingerprint string     `yaml:"client-fingerprint,omitempty"`
	RealityOpts       *clashReal `yaml:"reality-opts,omitempty"`
	Network           string     `yaml:"network,omitempty"`
	WSOpts            *clashWS   `yaml:"ws-opts,omitempty"`
	GRPCOpts          *clashGRPC `yaml:"grpc-opts,omitempty"`
	Smux              *clashSmux `yaml:"smux,omitempty"`

	Ports                string `yaml:"ports,omitempty"` // Hysteria2 端口跳跃的范围，与 port 并存
	Obfs                 string `yaml:"obfs,omitempty"`
	ObfsPassword         string `yaml:"obfs-password,omitempty"`
	CongestionController string `yaml:"congestion-controller,omitempty"`
	ReduceRTT            bool   `yaml:"reduce-rtt,omitempty"`
}

type clashReal struct {
	PublicKey string `yaml:"public-key"`
	ShortID   string `yaml:"short-id,omitempty"`
}

type clashSmux struct {
	Enabled  bool   `yaml:"enabled"`
	Protocol string `yaml:"protocol"`
	Padding  bool   `yaml:"padding,omitempty"`
}

type clashWS struct {
	Path    string            `yaml:"path"`
	Headers map[string]string `yaml:"headers,omitempty"`
	// HTTPUpgrade：Clash 没有单独的 httpupgrade 网络类型，是 ws 加这个开关（mihomo 的写法）。
	HTTPUpgrade bool `yaml:"v2ray-http-upgrade,omitempty"`
}

type clashGRPC struct {
	ServiceName string `yaml:"grpc-service-name"`
}

type clashGroup struct {
	Name     string   `yaml:"name"`
	Type     string   `yaml:"type"`
	Proxies  []string `yaml:"proxies"`
	URL      string   `yaml:"url,omitempty"`
	Interval int      `yaml:"interval,omitempty"`
}

type clashDNS struct {
	Enable            bool     `yaml:"enable"`
	EnhancedMode      string   `yaml:"enhanced-mode"`
	DefaultNameserver []string `yaml:"default-nameserver"`
	Nameserver        []string `yaml:"nameserver"`
}

// clashProvider 是 rule-providers 里的一项：面板提供的规则集（Loyalsoldier 的 yaml 原文），mihomo 自己定时下载（直连：拉得到订阅就连得上面板）。
type clashProvider struct {
	Type     string `yaml:"type"`
	Behavior string `yaml:"behavior"`
	Format   string `yaml:"format"`
	URL      string `yaml:"url"`
	Interval int    `yaml:"interval"`
}

type clashConfig struct {
	MixedPort     int                      `yaml:"mixed-port"`
	AllowLAN      bool                     `yaml:"allow-lan"`
	Mode          string                   `yaml:"mode"`
	LogLevel      string                   `yaml:"log-level"`
	DNS           clashDNS                 `yaml:"dns"`
	Proxies       []clashProxy             `yaml:"proxies"`
	Groups        []clashGroup             `yaml:"proxy-groups"`
	RuleProviders map[string]clashProvider `yaml:"rule-providers,omitempty"`
	Rules         []string                 `yaml:"rules"`
}

func (clash) Render(p Profile) ([]byte, error) {
	tags := uniqueTags(p.Nodes, clashReserved...)
	proxies := make([]clashProxy, 0, len(p.Nodes))
	for i, n := range p.Nodes {
		px, err := clashNode(n, tags[i])
		if err != nil {
			return nil, err
		}
		proxies = append(proxies, px)
	}

	cfg := clashConfig{
		MixedPort: 7890,
		Mode:      "rule",
		LogLevel:  "info",
		DNS: clashDNS{
			Enable: true,
			// fake-ip：走代理的域名由节点那一端解析，本地只需要查直连用的 DNS，用国内的 DoH。
			// default-nameserver 只用来解析这些 DoH 服务器自己的域名，必须是 IP。
			EnhancedMode:      "fake-ip",
			DefaultNameserver: []string{"223.5.5.5", "119.29.29.29"},
			Nameserver:        []string{"https://dns.alidns.com/dns-query", "https://doh.pub/dns-query"},
		},
		Proxies: proxies,
	}
	if len(tags) == 0 {
		// 没有节点时仍给一份能导入、能更新的配置，但拒绝所有连接，而不是悄悄直连（理由同 sing-box 格式）。
		// 选择组至少要有一个成员，只好放直连，实际走不到。
		cfg.Groups = []clashGroup{{Name: clashSelect, Type: "select", Proxies: []string{"DIRECT"}}}
		cfg.Rules = []string{"GEOIP,LAN,DIRECT,no-resolve", "MATCH,REJECT"}
	} else {
		cfg.Groups = []clashGroup{
			{Name: clashSelect, Type: "select", Proxies: append([]string{clashAuto}, tags...)},
			{Name: clashAuto, Type: "url-test", Proxies: tags, URL: clashTest, Interval: 300},
		}
		cfg.Rules, cfg.RuleProviders = clashTableRules(p.Custom, p.Table, p.RuleSets)
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(cfg); err != nil {
		return nil, fmt.Errorf("encode clash config: %w", err)
	}
	return buf.Bytes(), nil
}

// clashTableRules 把自定义规则与分流表（自定义的在前）写成规则行，规则集写成 rule-providers（键就是规则集名，yaml 原文，mihomo 自己定时下载）。
// 规则集没缓存、或缓存了但给不出下载地址（没设面板对外地址）时省略那一行：Loyalsoldier 的规则集没有 mihomo 内置的同名数据可退回，
// 表末尾的 GEOIP 规则用内置数据，所以国内流量仍直连。
func clashTableRules(custom, table []rules.Entry, sets map[rules.Set]string) (lines []string, providers map[string]clashProvider) {
	for _, e := range slices.Concat(custom, table) {
		target := clashTarget(e.Target)
		switch e.Type {
		case "RULE-SET":
			url := sets[rules.Set{Kind: rules.Loyalsoldier, Name: e.Value}]
			if url == "" {
				continue
			}
			if providers == nil {
				providers = make(map[string]clashProvider)
			}
			behavior, _ := rules.LoyalsoldierBehavior(e.Value)
			providers[e.Value] = clashProvider{Type: "http", Behavior: behavior, Format: "yaml", URL: url, Interval: 86400}
			lines = append(lines, "RULE-SET,"+e.Value+","+target)
		case "MATCH":
			lines = append(lines, "MATCH,"+target)
		default: // DOMAIN、GEOIP 与自定义规则的各类型：Clash 原样认得
			line := e.Type + "," + e.Value + "," + target
			if e.NoResolve {
				line += ",no-resolve"
			}
			lines = append(lines, line)
		}
	}
	return lines, providers
}

func clashTarget(t rules.Target) string {
	switch t {
	case rules.Direct:
		return "DIRECT"
	case rules.Reject:
		return "REJECT"
	}
	return clashSelect
}

func clashNode(n share.Node, tag string) (clashProxy, error) {
	fill, ok := clashProtocols[n.Inbound.Protocol]
	if !ok {
		return clashProxy{}, fmt.Errorf("no clash proxy for protocol %q", n.Inbound.Protocol)
	}
	px := clashProxy{Name: tag, Type: string(n.Inbound.Protocol), Server: n.Host, Port: n.Inbound.Port, UDP: true}
	fill(n, &px)
	return px, nil
}

// clashTLS 写 TLS 相关字段：VLESS/VMess 要 tls 开关加 servername，其余协议本来就是 TLS，只写 sni。
// Reality 需要 client-fingerprint（mihomo 的 Reality 客户端靠它模拟浏览器的握手）。
func clashTLS(n share.Node, px *clashProxy) {
	t := n.Inbound.TLS
	if t.Mode != inbound.TLSCert && t.Mode != inbound.TLSReality {
		return
	}
	if px.Type == string(inbound.VLESS) || px.Type == string(inbound.VMess) {
		px.TLS = true
		px.ServerName = n.ServerName()
	} else {
		px.SNI = n.ServerName()
	}
	// Hysteria2 与 TUIC 在调用前已经写了自己的 ALPN；这里只在管理员指定了（或 TUIC 的缺省）时覆盖。
	if alpn := n.Inbound.ALPN(); alpn != nil {
		px.ALPN = alpn
	}
	if t.Mode == inbound.TLSReality {
		px.ClientFingerprint = "chrome"
		px.RealityOpts = &clashReal{PublicKey: t.Reality.PublicKey, ShortID: t.Reality.ShortID}
	}
}

// clashTransport 写 network 与各传输的参数；参数与服务端（core 的 renderTransport）必须一致。
func clashTransport(t inbound.Transport, px *clashProxy) {
	switch t.Type {
	case inbound.TransportWS:
		px.Network = "ws"
		px.WSOpts = &clashWS{Path: t.Path}
		if t.Host != "" {
			px.WSOpts.Headers = map[string]string{"Host": t.Host}
		}
	case inbound.TransportHTTPUpgrade:
		px.Network = "ws"
		px.WSOpts = &clashWS{Path: t.Path, HTTPUpgrade: true}
		if t.Host != "" {
			px.WSOpts.Headers = map[string]string{"Host": t.Host}
		}
	case inbound.TransportGRPC:
		px.Network = "grpc"
		px.GRPCOpts = &clashGRPC{ServiceName: t.ServiceName}
	}
}

// clashMux 与服务端的多路复用对应（规则见 Inbound.ClientMultiplex）。
func clashMux(n share.Node, px *clashProxy) {
	if padding, on := n.Inbound.ClientMultiplex(); on {
		px.Smux = &clashSmux{Enabled: true, Protocol: "smux", Padding: padding}
	}
}

func clashVLESS(n share.Node, px *clashProxy) {
	px.UUID = n.Account.UUID
	px.Flow = n.Inbound.VisionFlow() // 与服务端配置共用同一条规则
	clashTLS(n, px)
	clashTransport(n.Inbound.Transport, px)
	clashMux(n, px)
}

// VMess 的加密与 alterId 用默认的 auto 与 0，与服务端一致。
func clashVMess(n share.Node, px *clashProxy) {
	zero := 0
	px.UUID, px.AlterID, px.Cipher = n.Account.UUID, &zero, "auto"
	clashTLS(n, px)
	clashTransport(n.Inbound.Transport, px)
	clashMux(n, px)
}

// Trojan 与 AnyTLS 的身份只有密码。AnyTLS 没有传输层，Trojan 有；clashTransport 对 tcp 什么也不写。
func clashPassword(n share.Node, px *clashProxy) {
	px.Password = n.Account.Password
	clashTLS(n, px)
	clashTransport(n.Inbound.Transport, px)
	clashMux(n, px)
}

// Hysteria2 不写 up/down：留空用 BBR，服务端也没有配带宽。ALPN 明写 h3，与服务端的缺省一致。
func clashHysteria2(n share.Node, px *clashProxy) {
	px.Password = n.Account.Password
	px.ALPN = []string{"h3"}
	px.Ports = n.Inbound.Options.PortRange
	if p := n.Inbound.Options.ObfsPassword; p != "" {
		px.Obfs, px.ObfsPassword = "salamander", p
	}
	clashTLS(n, px)
}

// TUIC v5（uuid + password，没有 v4 的 token）。udp-relay-mode 缺省就是 native，不写。
// ALPN 与服务端写明的一致（Inbound.ALPN，h3）；mihomo 不写时也发 h3，明写免得依赖它的缺省。
func clashTUIC(n share.Node, px *clashProxy) {
	o := n.Inbound.Options
	px.UUID, px.Password = n.Account.UUID, n.Account.Password
	px.ALPN = n.Inbound.ALPN()
	px.CongestionController = o.CongestionControl
	px.ReduceRTT = o.ZeroRTT
	clashTLS(n, px)
}
