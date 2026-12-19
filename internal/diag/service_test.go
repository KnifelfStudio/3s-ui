package diag

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/netip"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/cert"
	"github.com/KnifelfStudio/cantabox/internal/inbound"
)

var testNow = time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)

type fakeSource struct {
	in  Input
	err error
}

func (f fakeSource) Load(context.Context, string) (Input, error) { return f.in, f.err }

type fakeNet struct {
	hosts    map[string][]netip.Addr
	local    []netip.Addr
	complete bool
	hsErr    error
	hsCalls  atomic.Int32
}

func (f *fakeNet) Resolve(ctx context.Context, host string) ([]netip.Addr, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if a, ok := f.hosts[host]; ok {
		return a, nil
	}
	return nil, errors.New("no such host")
}

func (f *fakeNet) LocalAddrs(context.Context) ([]netip.Addr, bool) { return f.local, f.complete }

func (f *fakeNet) Handshake(ctx context.Context, _, _ string) error {
	f.hsCalls.Add(1)
	if err := ctx.Err(); err != nil {
		return err
	}
	return f.hsErr
}

type fakeProber func(context.Context, inbound.Inbound, string) error

func (f fakeProber) Probe(ctx context.Context, in inbound.Inbound, host string) error {
	return f(ctx, in, host)
}

func addrs(s ...string) (out []netip.Addr) {
	for _, a := range s {
		out = append(out, netip.MustParseAddr(a))
	}
	return
}

// scene 是基准场景：一切正常的一个 Trojan TLS TCP 入站，每个用例改一处。
type scene struct {
	in    Input
	net   *fakeNet
	probe fakeProber
}

func baseline() *scene {
	return &scene{
		in: Input{
			Inbounds: []Target{{
				In:   inbound.Inbound{ID: 1, Name: "t", Protocol: inbound.Trojan, Port: 31000, Enabled: true, TLS: inbound.TLS{Mode: inbound.TLSCert, CertID: 1}, Transport: inbound.Transport{Type: inbound.TransportTCP}},
				Host: "n.example.com", SNI: "n.example.com", Listen: "ok",
			}},
			Certs: []cert.Cert{{ID: 1, Domain: "n.example.com", Names: []string{"n.example.com"}, Challenge: cert.ChallengeDNS01, Status: cert.StatusIssued, NotAfter: testNow.Add(60 * 24 * time.Hour), LastResult: cert.ResultOK}},
		},
		net:   &fakeNet{hosts: map[string][]netip.Addr{"n.example.com": addrs("203.0.113.7")}, local: addrs("203.0.113.7"), complete: true},
		probe: func(context.Context, inbound.Inbound, string) error { return nil },
	}
}

func (s *scene) run(t *testing.T) Report {
	t.Helper()
	svc, err := New(Config{Source: fakeSource{in: s.in}, Net: s.net, Prober: s.probe, Now: func() time.Time { return testNow }})
	if err != nil {
		t.Fatal(err)
	}
	r, err := svc.Run(context.Background(), "panel.test")
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func find(t *testing.T, s Subject, code string) Finding {
	t.Helper()
	i := slices.IndexFunc(s.Findings, func(f Finding) bool { return f.Code == code })
	if i < 0 {
		t.Fatalf("no %s in %v", code, codes(s.Findings))
	}
	return s.Findings[i]
}

func TestRunInbound(t *testing.T) {
	resolve := func(a ...string) func(*scene) {
		return func(s *scene) { s.net.hosts["n.example.com"] = addrs(a...) }
	}
	probeErr := func(err error) func(*scene) {
		return func(s *scene) { s.probe = func(context.Context, inbound.Inbound, string) error { return err } }
	}
	for _, tt := range []struct {
		name      string
		change    func(*scene)
		want, not []string
	}{
		{"baseline", func(*scene) {}, []string{"dns_local", "cert_ok", "handshake_ok", "listen_ok", "connect_ok"}, nil},
		{"aaaa elsewhere", resolve("203.0.113.7", "2001:db8::9"), []string{"dns_other"}, []string{"dns_local"}},
		{"loopback in hosts file", resolve("127.0.1.1"), []string{"dns_loopback"}, []string{"dns_other"}},
		{"public address unknown", func(s *scene) { s.net.local, s.net.complete = nil, false }, []string{"dns_local_unknown"}, []string{"dns_other"}},
		{"unresolved", func(s *scene) { delete(s.net.hosts, "n.example.com") }, []string{"dns_unresolved"}, nil},
		{"behind cloudflare", func(s *scene) {
			resolve("104.16.1.1")(s)
			s.in.Certs[0].Challenge = cert.ChallengeHTTP01
		}, []string{"dns_cloudflare", "cdn_transport", "cdn_http01"}, nil},
		{"ip host without sni", func(s *scene) { s.in.Inbounds[0].Host, s.in.Inbounds[0].SNI = "203.0.113.7", "" },
			[]string{"dns_local", "cert_ip_host"}, []string{"handshake_ok", "handshake_failed"}},
		{"no node address", func(s *scene) { s.in.Inbounds[0].Host, s.in.Inbounds[0].SNI = "", "" },
			[]string{"dns_no_address", "listen_ok"}, []string{"connect_ok", "cert_ip_host"}},
		{"expiring", func(s *scene) { s.in.Certs[0].NotAfter = testNow.Add(13 * 24 * time.Hour) }, []string{"cert_expiring"}, []string{"cert_ok"}},
		{"expired", func(s *scene) { s.in.Certs[0].NotAfter = testNow.Add(-time.Hour) }, []string{"cert_expired"}, []string{"cert_ok"}},
		{"renewal failed", func(s *scene) { s.in.Certs[0].LastResult = cert.ResultError }, []string{"cert_renew_failed"}, nil},
		{"never issued", func(s *scene) { s.in.Certs[0].Status, s.in.Certs[0].NotAfter = cert.StatusFailed, time.Time{} },
			[]string{"cert_not_issued"}, []string{"cert_ok", "cert_expired"}},
		{"sni not covered", func(s *scene) {
			s.in.Inbounds[0].In.TLS.ServerName, s.in.Inbounds[0].SNI = "other.test", "other.test"
			s.net.hosts["other.test"] = addrs("203.0.113.7")
		}, []string{"cert_not_cover"}, nil},
		{"handshake fails", func(s *scene) { s.net.hsErr = errors.New("bad certificate") }, []string{"handshake_failed"}, []string{"handshake_ok"}},
		{"not listening", func(s *scene) { s.in.Inbounds[0].Listen = "not_listening" }, []string{"listen_failed"}, nil},
		{"port taken", func(s *scene) { s.in.Inbounds[0].Listen = "occupied_by_other" }, []string{"listen_occupied"}, []string{"listen_failed"}},
		{"no health result", func(s *scene) { s.in.Inbounds[0].Listen = "" }, []string{"listen_unknown"}, nil},
		{"no user", probeErr(ErrNoUser), []string{"connect_no_user"}, []string{"connect_ok"}},
		{"no core", probeErr(ErrNoCore), []string{"connect_no_core"}, nil},
		{"unsupported", probeErr(ErrUnsupported), []string{"connect_unsupported"}, nil},
		{"probe fails", probeErr(errors.New("reset")), []string{"connect_failed"}, nil},
	} {
		s := baseline()
		tt.change(s)
		got := codes(s.run(t).Subjects[1].Findings)
		for _, c := range tt.want {
			if !slices.Contains(got, c) {
				t.Errorf("%s: %v lacks %s", tt.name, got, c)
			}
		}
		for _, c := range tt.not {
			if slices.Contains(got, c) {
				t.Errorf("%s: %v has %s", tt.name, got, c)
			}
		}
	}
}

func TestRunHysteria2(t *testing.T) {
	s := baseline()
	in := &s.in.Inbounds[0].In
	in.Protocol, in.Transport = inbound.Hysteria2, inbound.Transport{}
	got := codes(s.run(t).Subjects[1].Findings)
	if slices.Contains(got, "handshake_ok") || s.net.hsCalls.Load() != 0 {
		t.Errorf("TCP handshake against a UDP inbound: %v", got)
	}
	in.Options.PortRange = "20000-30000"
	got = codes(s.run(t).Subjects[1].Findings)
	if !slices.Contains(got, "connect_ok_hop") || slices.Contains(got, "connect_ok") {
		t.Errorf("port hopping: %v", got)
	}
}

func TestRunPanel(t *testing.T) {
	s := baseline()
	r := s.run(t)
	if p := r.Subjects[0]; p.Kind != "panel" || !slices.Equal(codes(p.Findings), []string{"panel_no_domain"}) {
		t.Fatalf("panel = %+v", p)
	}
	if !r.RanAt.Equal(testNow) {
		t.Errorf("RanAt = %v", r.RanAt)
	}

	s.in.Panel = Panel{Domain: "n.example.com", Port: 9527, HTTPS: "no_cert"}
	find(t, s.run(t).Subjects[0], "panel_no_cert")

	s.net.hosts["n.example.com"] = addrs("104.16.1.1")
	if f := find(t, s.run(t).Subjects[0], "panel_cdn_port"); f.Params["port"] != "9527" {
		t.Errorf("params = %v", f.Params)
	}
	// 面板可以用 443（入站不行），Cloudflare 当然代理它。
	s.in.Panel.Port, s.in.Panel.HTTPS = 443, "on"
	got := codes(s.run(t).Subjects[0].Findings)
	if slices.Contains(got, "panel_cdn_port") || !slices.Contains(got, "panel_https_on") {
		t.Errorf("443: %v", got)
	}
	s.in.Panel.HTTPSError = "read: permission denied"
	find(t, s.run(t).Subjects[0], "panel_https_stale")
	s.in.Panel.HTTPS = "error"
	find(t, s.run(t).Subjects[0], "panel_https_error")
}

func TestProbeTimeoutIsPerInbound(t *testing.T) {
	s := baseline()
	slow := s.in.Inbounds[0]
	slow.In.ID = 2
	s.in.Inbounds = append([]Target{slow}, s.in.Inbounds...) // 故意乱序：结果按 id
	svc, err := New(Config{Source: fakeSource{in: s.in}, Net: s.net, ProbeTimeout: 50 * time.Millisecond,
		Prober: fakeProber(func(ctx context.Context, in inbound.Inbound, _ string) error {
			if in.ID != 2 {
				return nil
			}
			<-ctx.Done()
			return ctx.Err()
		})})
	if err != nil {
		t.Fatal(err)
	}
	r, err := svc.Run(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if r.Subjects[1].ID != 1 || r.Subjects[2].ID != 2 {
		t.Fatalf("order = %d, %d", r.Subjects[1].ID, r.Subjects[2].ID)
	}
	find(t, r.Subjects[1], "connect_ok")
	find(t, r.Subjects[2], "connect_failed")
}

func TestLinks(t *testing.T) {
	s := baseline()
	s.net.hosts["n.example.com"] = addrs("198.51.100.1")
	if l := find(t, s.run(t).Subjects[1], "dns_other").Link; l == nil || *l != (Link{Target: "settings-general"}) {
		t.Errorf("global node address: link = %+v", l)
	}
	s.in.Inbounds[0].In.NodeAddress = "n.example.com"
	if l := find(t, s.run(t).Subjects[1], "dns_other").Link; l == nil || *l != (Link{Target: "edit-inbound", ID: 1, Tab: "basic"}) {
		t.Errorf("own node address: link = %+v", l)
	}
	// SNI 是另一个名字时，它的解析问题改的是安全页里的 SNI。
	s = baseline()
	s.in.Inbounds[0].SNI = "gone.test"
	if l := find(t, s.run(t).Subjects[1], "dns_unresolved").Link; l == nil || *l != (Link{Target: "edit-inbound", ID: 1, Tab: "security"}) {
		t.Errorf("sni: link = %+v", l)
	}
}

func TestRunLoadError(t *testing.T) {
	s := baseline()
	boom := errors.New("boom")
	svc, err := New(Config{Source: fakeSource{err: boom}, Net: s.net, Prober: s.probe})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Run(context.Background(), ""); !errors.Is(err, boom) {
		t.Errorf("err = %v", err)
	}
}

// 橙云后面的源站用 Cloudflare Origin CA 证书（SSL 模式"完全（严格）"认它）：系统根证书不认，但这不是故障。
func TestOriginCertificateBehindCloudflare(t *testing.T) {
	s := baseline()
	s.net.hsErr = &tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}
	find(t, s.run(t).Subjects[1], "handshake_failed") // 直连时客户端同样不认它
	s.net.hosts["n.example.com"] = addrs("104.16.1.1")
	if got := codes(s.run(t).Subjects[1].Findings); slices.Contains(got, "handshake_failed") || slices.Contains(got, "handshake_ok") {
		t.Errorf("behind cloudflare: %v", got)
	}
	s.net.hsErr = errors.New("connection refused")
	find(t, s.run(t).Subjects[1], "handshake_failed")
}

// 没有用户时核心不初始化的入站（Naive）：端口上没人是应当的，只该说缺用户。
func TestIdleInbound(t *testing.T) {
	s := baseline()
	s.in.Inbounds[0].In.Protocol, s.in.Inbounds[0].Listen, s.in.Inbounds[0].Idle = inbound.Naive, "", true
	s.probe = func(context.Context, inbound.Inbound, string) error { return ErrUnsupported }
	got := codes(s.run(t).Subjects[1].Findings)
	if !slices.Contains(got, "connect_no_user") || slices.Contains(got, "connect_unsupported") || s.net.hsCalls.Load() != 0 {
		t.Errorf("idle inbound: %v, %d handshakes", got, s.net.hsCalls.Load())
	}
}

// 总期限到了（入站很多又大多连不上）：没查完的说"没查完"，不能编出解析失败、握手失败；不用联网的项照常。
func TestRunOutOfTime(t *testing.T) {
	s := baseline()
	s.in.Panel = Panel{Domain: "n.example.com", Port: 8443, HTTPS: "on"}
	s.probe = func(ctx context.Context, _ inbound.Inbound, _ string) error { return ctx.Err() }
	svc, err := New(Config{Source: fakeSource{in: s.in}, Net: s.net, Prober: s.probe, Now: func() time.Time { return testNow }})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	r, err := svc.Run(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := codes(r.Subjects[0].Findings); !slices.Equal(got, []string{"timed_out", "panel_https_on"}) {
		t.Errorf("panel = %v", got)
	}
	if got := codes(r.Subjects[1].Findings); !slices.Equal(got, []string{"timed_out", "cert_ok", "listen_ok"}) {
		t.Errorf("inbound = %v", got)
	}
}

// 核心没在运行：直说，不再去握手、拨号凑出一串后果。
func TestCoreDown(t *testing.T) {
	s := baseline()
	s.in.Inbounds[0].Listen = "core_down"
	sub := s.run(t).Subjects[1]
	if got := codes(sub.Findings); !slices.Equal(got, []string{"dns_local", "cert_ok", "listen_no_core"}) || s.net.hsCalls.Load() != 0 {
		t.Errorf("findings = %v, %d handshakes", got, s.net.hsCalls.Load())
	}
	if l := find(t, sub, "listen_no_core").Link; l == nil || l.Target != "home" {
		t.Errorf("link = %+v", l)
	}
}
