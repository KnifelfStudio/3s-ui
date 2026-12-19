package diag

import (
	"cmp"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/cert"
	"github.com/KnifelfStudio/cantabox/internal/inbound"
)

// Panel 是面板自身要检查的部分。HTTPS 是 off、no_cert、on 或 error（同 panelhttps.State）。
type Panel struct {
	Domain     string
	Port       int
	HTTPS      string
	HTTPSError string
}

// ListenCoreDown 表示核心此刻没在运行（没装、停了或起不来），端口上自然没有监听。
const ListenCoreDown = "core_down"

// Target 是一个要检查的入站（只含启用的）。
type Target struct {
	In   inbound.Inbound
	Host string // 生效的节点地址，取不到为 ""
	SNI  string // 客户端握手用的名字（share.Node.ServerName）
	// Listen 是端口健康检查的结果（health.State），还没有结果为 ""；核心没在运行时是 ListenCoreDown。
	Listen string
	// Idle 表示核心此刻不初始化这个入站（Naive、Snell 没有生效的用户）：端口上没人是应当的。
	Idle bool
}

// Input 是一次体检要看的全部数据。
type Input struct {
	Panel    Panel
	Inbounds []Target
	Certs    []cert.Cert
}

// Source 读出体检要看的数据。requestHost 是这次请求访问面板用的主机（节点地址的最后退路）。
type Source interface {
	Load(ctx context.Context, requestHost string) (Input, error)
}

// Net 是对网络的观察，生产实现是 HostNet。
type Net interface {
	Resolve(ctx context.Context, host string) ([]netip.Addr, error)
	// LocalAddrs 返回本机的地址；complete 为 false 表示公网出口地址没查到，列表可能不全。
	LocalAddrs(ctx context.Context) (addrs []netip.Addr, complete bool)
	// Handshake 与 addr 做 TLS 握手，校验证书链、域名与有效期。
	Handshake(ctx context.Context, addr, sni string) error
}

// Prober 经节点实际访问一次外网。
type Prober interface {
	Probe(ctx context.Context, in inbound.Inbound, host string) error
}

// Prober 用这三个错误说明为什么没法测。
var (
	ErrNoUser      = errors.New("no active user on this inbound")
	ErrNoCore      = errors.New("sing-box is not installed")
	ErrUnsupported = errors.New("the bundled core has no client for this protocol")
)

// Config 是 Service 的依赖。
type Config struct {
	Source       Source
	Net          Net
	Prober       Prober
	Now          func() time.Time
	ProbeTimeout time.Duration // 缺省 10s
}

// Service 运行体检。
type Service struct{ cfg Config }

func New(cfg Config) (*Service, error) {
	if cfg.Source == nil || cfg.Net == nil || cfg.Prober == nil {
		return nil, errors.New("diag: Source, Net and Prober are required")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.ProbeTimeout <= 0 {
		cfg.ProbeTimeout = 10 * time.Second
	}
	return &Service{cfg: cfg}, nil
}

const (
	parallel     = 4                   // 同时检查的对象数：每个入站的连通测试要起一个 sing-box 进程
	expiringSoon = 14 * 24 * time.Hour // 证书剩不到这么久就提醒
	errorLimit   = 300                 // 结果里错误文字的最长字符数
)

// run 是一次体检里各对象共用的东西。
type run struct {
	*Service
	certs []cert.Cert
	local func() localAddrs // 一次体检只查一次本机地址，没有要解析的就不查
}

type localAddrs struct {
	addrs    []netip.Addr
	complete bool
}

// Run 检查面板与各启用的入站。单项失败写进结果，只有读不出数据才返回错误。
func (s *Service) Run(ctx context.Context, requestHost string) (Report, error) {
	input, err := s.cfg.Source.Load(ctx, requestHost)
	if err != nil {
		return Report{}, fmt.Errorf("load diagnostics input: %w", err)
	}
	r := &run{Service: s, certs: input.Certs, local: sync.OnceValue(func() localAddrs {
		addrs, complete := s.cfg.Net.LocalAddrs(ctx)
		return localAddrs{addrs, complete}
	})}
	targets := slices.SortedFunc(slices.Values(input.Inbounds), func(a, b Target) int { return cmp.Compare(a.In.ID, b.In.ID) })
	report := Report{RanAt: s.cfg.Now(), Subjects: make([]Subject, len(targets)+1)}
	var wg sync.WaitGroup
	slots := make(chan struct{}, parallel)
	check := func(i int, f func() Subject) {
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() { <-slots; wg.Done() }()
			report.Subjects[i] = f()
		}()
	}
	check(0, func() Subject { return r.panel(ctx, input.Panel) })
	for i, t := range targets {
		check(i+1, func() Subject { return r.inbound(ctx, t) })
	}
	wg.Wait()
	return report, nil
}

func (r *run) panel(ctx context.Context, p Panel) Subject {
	s := Subject{Kind: "panel", Findings: []Finding{}}
	if p.Domain == "" {
		s.Findings = append(s.Findings, Finding{Check: "https", Status: StatusSkip, Code: "panel_no_domain", Link: link("settings-general")})
		return s
	}
	dns := r.dns(ctx, p.Domain, link("settings-general"))
	s.Findings = append(s.Findings, dns)
	https := Finding{Check: "https"}
	switch {
	case p.HTTPS == "on" && p.HTTPSError == "":
		https.Status, https.Code = StatusOK, "panel_https_on"
	case p.HTTPS == "on":
		https.Status, https.Code, https.Params, https.Link = StatusWarn, "panel_https_stale", errParams(p.HTTPSError), link("certs")
	case p.HTTPS == "error":
		https.Status, https.Code, https.Params, https.Link = StatusFail, "panel_https_error", errParams(p.HTTPSError), link("certs")
	default:
		https.Status, https.Code, https.Link = StatusFail, "panel_no_cert", link("certs")
	}
	s.Findings = append(s.Findings, https)
	if dns.Code != "dns_cloudflare" {
		return s
	}
	// 面板与入站不同，可以用 443/80。在用证书时订阅地址是 https，只有 HTTPS 端口能用；没有证书时两类都行。
	https443 := append([]int{443}, cfHTTPSPorts...)
	proxied := https443
	if p.HTTPS != "on" {
		proxied = append(append(proxied, 80), cfHTTPPorts...)
	}
	if !slices.Contains(proxied, p.Port) {
		s.Findings = append(s.Findings, Finding{Check: "cdn", Status: StatusFail, Code: "panel_cdn_port",
			Params: map[string]string{"port": strconv.Itoa(p.Port), "allowed": portList(https443)}, Link: link("settings-general")})
	}
	return s
}

func (r *run) inbound(ctx context.Context, t Target) Subject {
	in := t.In
	s := Subject{Kind: "inbound", ID: in.ID, Name: in.Name, Findings: []Finding{}}
	add := func(f ...Finding) { s.Findings = append(s.Findings, f...) }
	addressLink := link("settings-general")
	if in.NodeAddress != "" {
		addressLink = editLink(in.ID, "basic")
	}
	record, hasRecord := r.cert(in.TLS)
	coreDown := t.Listen == ListenCoreDown // 握手与连通测试的失败只会是它的后果，不做

	behindCloudflare := false
	if t.Host == "" {
		add(Finding{Check: "dns", Status: StatusFail, Code: "dns_no_address", Link: link("settings-general")})
	} else {
		dns := r.dns(ctx, t.Host, addressLink)
		add(dns)
		if t.SNI != "" && t.SNI != t.Host && in.TLS.Mode != inbound.TLSReality {
			add(r.dns(ctx, t.SNI, editLink(in.ID, "security")))
		}
		if behindCloudflare = dns.Code == "dns_cloudflare"; behindCloudflare {
			add(cdnFindings(in)...)
			if hasRecord && record.Challenge == cert.ChallengeHTTP01 {
				add(Finding{Check: "cdn", Status: StatusWarn, Code: "cdn_http01", Link: link("certs")})
			}
		}
	}

	if in.TLS.Mode == inbound.TLSCert {
		if in.TLS.CertID != 0 {
			add(r.certFindings(record)...)
		}
		switch {
		case t.SNI == "":
			if t.Host != "" {
				add(Finding{Check: "cert", Status: StatusFail, Code: "cert_ip_host", Link: editLink(in.ID, "security")})
			}
		default:
			if hasRecord && !record.Covers(strings.TrimSuffix(strings.ToLower(t.SNI), ".")) {
				add(Finding{Check: "cert", Status: StatusFail, Code: "cert_not_cover",
					Params: map[string]string{"sni": t.SNI, "domain": record.Domain}, Link: editLink(in.ID, "security")})
			}
			if in.Network() == "tcp" && !t.Idle && !coreDown {
				// 橙云后面的源站可以用 Cloudflare Origin CA 证书，只有 Cloudflare 认它：签发者不认识不能算故障，
				// 真连不上由下面的连通测试发现。名字与有效期的问题照报（它们先于签发链被检查）。
				err := r.handshake(ctx, in, t.SNI)
				var unknown x509.UnknownAuthorityError
				switch {
				case err != nil && ctx.Err() != nil:
					add(timedOut("cert"))
				case !behindCloudflare || !errors.As(err, &unknown):
					add(handshakeFinding(err))
				}
			}
		}
	}

	add(listenFinding(t))
	switch {
	case t.Idle:
		add(Finding{Check: "connect", Status: StatusSkip, Code: "connect_no_user", Link: link("users")})
	case t.Host != "" && !coreDown:
		add(r.connect(ctx, t))
	}
	s.Findings = onceTimedOut(s.Findings)
	return s
}

// timedOut 是整次体检的期限到了、这一项没查完：不能把被打断说成检查失败。
func timedOut(check string) Finding {
	return Finding{Check: check, Status: StatusSkip, Code: "timed_out"}
}

// onceTimedOut 只留第一条"没查完"：一个对象里的几条文字完全一样。
func onceTimedOut(fs []Finding) []Finding {
	seen := false
	return slices.DeleteFunc(fs, func(f Finding) bool {
		dup := seen && f.Code == "timed_out"
		seen = seen || f.Code == "timed_out"
		return dup
	})
}

// cert 找出入站引用的面板证书记录；手填路径的没有记录。
func (r *run) cert(t inbound.TLS) (cert.Cert, bool) {
	if t.Mode != inbound.TLSCert || t.CertID == 0 {
		return cert.Cert{}, false
	}
	i := slices.IndexFunc(r.certs, func(c cert.Cert) bool { return c.ID == t.CertID })
	if i < 0 {
		return cert.Cert{}, false
	}
	return r.certs[i], true
}

// certFindings 按记录判断证书能不能用；记录不存在时 c 是零值，同样是"没签发出来"。
func (r *run) certFindings(c cert.Cert) []Finding {
	f := Finding{Check: "cert", Status: StatusFail, Link: link("certs")}
	left := c.NotAfter.Sub(r.cfg.Now())
	days := map[string]string{"days": strconv.Itoa(int(left / (24 * time.Hour)))}
	switch {
	case c.Status != cert.StatusIssued:
		f.Code, f.Params = "cert_not_issued", errParams(c.LastError)
		return []Finding{f}
	case left <= 0:
		f.Code = "cert_expired"
	case left < expiringSoon:
		f.Status, f.Code, f.Params = StatusWarn, "cert_expiring", days
	default:
		f.Status, f.Code, f.Params, f.Link = StatusOK, "cert_ok", days, nil
	}
	out := []Finding{f}
	if c.LastResult == cert.ResultError {
		out = append(out, Finding{Check: "cert", Status: StatusWarn, Code: "cert_renew_failed", Params: errParams(c.LastError), Link: link("certs")})
	}
	return out
}

// dns 判断 host（域名或 IP）指向哪里。按解析失败、回环、Cloudflare、本机、说不准、别处的顺序：
// 前面几种情况下和本机地址比对没有意义，本机公网地址没查全时不能断言"指向别处"。
func (r *run) dns(ctx context.Context, host string, fix *Link) Finding {
	f := Finding{Check: "dns", Params: map[string]string{"host": host}}
	var addrs []netip.Addr
	if a, err := netip.ParseAddr(host); err == nil {
		addrs = []netip.Addr{a}
	} else {
		addrs, err = r.cfg.Net.Resolve(ctx, host)
		if err == nil && len(addrs) == 0 {
			err = errors.New("no address records")
		}
		if err != nil {
			if ctx.Err() != nil {
				return timedOut("dns")
			}
			f.Status, f.Code, f.Link = StatusFail, "dns_unresolved", fix
			f.Params["error"] = truncate(err.Error())
			return f
		}
	}
	switch {
	case slices.ContainsFunc(addrs, func(a netip.Addr) bool { return a.Unmap().IsLoopback() }):
		f.Status, f.Code = StatusSkip, "dns_loopback"
		return f
	case slices.ContainsFunc(addrs, isCloudflare):
		f.Status, f.Code = StatusOK, "dns_cloudflare"
		return f
	}
	local := r.local()
	var elsewhere []string
	for _, a := range addrs {
		if !slices.ContainsFunc(local.addrs, func(l netip.Addr) bool { return l.Unmap() == a.Unmap() }) {
			elsewhere = append(elsewhere, a.Unmap().String())
		}
	}
	if len(elsewhere) == 0 {
		f.Status, f.Code = StatusOK, "dns_local"
		return f
	}
	f.Params["ips"] = strings.Join(elsewhere, ", ")
	if !local.complete {
		f.Status, f.Code = StatusSkip, "dns_local_unknown"
		return f
	}
	f.Status, f.Code, f.Link = StatusWarn, "dns_other", fix
	return f
}

// handshake 连本机的入站端口，看实际出示的证书。
func (r *run) handshake(ctx context.Context, in inbound.Inbound, sni string) error {
	host := in.Listener.Address
	if a, err := netip.ParseAddr(host); host == "" || err == nil && a.IsUnspecified() {
		host = "127.0.0.1"
	}
	return r.cfg.Net.Handshake(ctx, net.JoinHostPort(host, strconv.Itoa(in.Port)), sni)
}

func handshakeFinding(err error) Finding {
	if err != nil {
		return Finding{Check: "cert", Status: StatusFail, Code: "handshake_failed", Params: errParams(err.Error()), Link: link("logs")}
	}
	return Finding{Check: "cert", Status: StatusOK, Code: "handshake_ok"}
}

func listenFinding(t Target) Finding {
	port := map[string]string{"port": strconv.Itoa(t.In.Port)}
	switch t.Listen {
	case "ok":
		return Finding{Check: "listen", Status: StatusOK, Code: "listen_ok"}
	case "not_listening":
		return Finding{Check: "listen", Status: StatusFail, Code: "listen_failed", Params: port, Link: link("logs")}
	case "occupied_by_other":
		return Finding{Check: "listen", Status: StatusFail, Code: "listen_occupied", Params: port, Link: editLink(t.In.ID, "basic")}
	case ListenCoreDown:
		return Finding{Check: "listen", Status: StatusFail, Code: "listen_no_core", Link: link("home")}
	}
	return Finding{Check: "listen", Status: StatusSkip, Code: "listen_unknown"}
}

func (r *run) connect(ctx context.Context, t Target) Finding {
	probeCtx, cancel := context.WithTimeout(ctx, r.cfg.ProbeTimeout)
	defer cancel()
	err := r.cfg.Prober.Probe(probeCtx, t.In, t.Host)
	f := Finding{Check: "connect", Status: StatusSkip}
	switch {
	case err == nil && t.In.Options.PortRange != "":
		f.Status, f.Code = StatusOK, "connect_ok_hop" // 本机发出的包不经转发规则，测的是监听端口
	case err == nil:
		f.Status, f.Code = StatusOK, "connect_ok"
	case errors.Is(err, ErrNoUser):
		f.Code, f.Link = "connect_no_user", link("users")
	case errors.Is(err, ErrNoCore):
		f.Code, f.Link = "connect_no_core", link("versions")
	case errors.Is(err, ErrUnsupported):
		f.Code = "connect_unsupported"
	case ctx.Err() != nil: // 整次的期限到了；单次探测超时仍算失败
		return timedOut("connect")
	default:
		f.Status, f.Code, f.Params, f.Link = StatusFail, "connect_failed", errParams(err.Error()), link("logs")
	}
	return f
}

func errParams(msg string) map[string]string { return map[string]string{"error": truncate(msg)} }

// truncate 按字符截断，不切坏中文。
func truncate(s string) string {
	if r := []rune(s); len(r) > errorLimit {
		return string(r[:errorLimit])
	}
	return s
}
