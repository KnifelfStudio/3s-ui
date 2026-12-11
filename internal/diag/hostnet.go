package diag

import (
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

const (
	netTimeout      = 5 * time.Second
	defaultTraceURL = "https://www.cloudflare.com/cdn-cgi/trace" // 应答里的 ip= 行是请求方的出口地址
)

// HostNet 是 Net 在本机上的实现。
type HostNet struct {
	TraceURL string         // 缺省 defaultTraceURL
	RootCAs  *x509.CertPool // 测试用；nil 为系统根证书
}

var _ Net = HostNet{}

func (HostNet) Resolve(ctx context.Context, host string) ([]netip.Addr, error) {
	ctx, cancel := context.WithTimeout(ctx, netTimeout)
	defer cancel()
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

// LocalAddrs 是网卡地址加上 IPv4、IPv6 各自的公网出口地址：云主机的网卡上常常只有内网地址。
// 两个出口任一查到就算查全了（多数机器没有其中一种）。
func (n HostNet) LocalAddrs(ctx context.Context) (out []netip.Addr, complete bool) {
	ifaces, _ := net.InterfaceAddrs() // 读不出来时只靠出口地址
	for _, a := range ifaces {
		if p, err := netip.ParsePrefix(a.String()); err == nil {
			out = append(out, p.Addr())
		}
	}
	var (
		wg     sync.WaitGroup
		public [2]netip.Addr
	)
	for i, network := range []string{"tcp4", "tcp6"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			public[i] = n.trace(ctx, network)
		}()
	}
	wg.Wait()
	for _, a := range public {
		if a.IsValid() {
			out, complete = append(out, a), true
		}
	}
	return out, complete
}

// trace 经 network 查一次出口地址，查不到返回零值。
func (n HostNet) trace(ctx context.Context, network string) netip.Addr {
	ctx, cancel := context.WithTimeout(ctx, netTimeout)
	defer cancel()
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DisableKeepAlives = true
	t.Proxy = nil // 要的是本机的出口地址，经代理查到的是代理的
	t.DialContext = func(ctx context.Context, _, addr string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cmp.Or(n.TraceURL, defaultTraceURL), nil)
	if err != nil {
		return netip.Addr{}
	}
	resp, err := (&http.Client{Transport: t}).Do(req)
	if err != nil {
		return netip.Addr{}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	if err != nil {
		return netip.Addr{}
	}
	a, _ := parseTrace(body)
	return a
}

func parseTrace(body []byte) (netip.Addr, bool) {
	for line := range strings.Lines(string(body)) {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "ip="); ok {
			a, err := netip.ParseAddr(v)
			return a, err == nil
		}
	}
	return netip.Addr{}, false
}

func (n HostNet) Handshake(ctx context.Context, addr, sni string) error {
	ctx, cancel := context.WithTimeout(ctx, netTimeout)
	defer cancel()
	conn, err := (&tls.Dialer{Config: &tls.Config{ServerName: sni, RootCAs: n.RootCAs}}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	return conn.Close()
}
