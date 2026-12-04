package cert

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io/fs"
	"log/slog"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/caddyserver/certmagic"
	"go.uber.org/zap"
)

func TestTranslate(t *testing.T) {
	tests := []struct {
		name  string
		event string
		data  map[string]any
		want  Event
		ok    bool
	}{
		{"首次申请", "cert_obtaining", map[string]any{"identifier": "A.example.com"}, Event{Kind: EventObtaining, Domain: "a.example.com"}, true},
		{"续签申请", "cert_obtaining", map[string]any{"identifier": "a.example.com", "renewal": true, "forced": false},
			Event{Kind: EventObtaining, Domain: "a.example.com", Renewal: true}, true},
		{"成功", "cert_obtained", map[string]any{"identifier": "a.example.com", "renewal": false, "issuer": "x"},
			Event{Kind: EventObtained, Domain: "a.example.com"}, true},
		{"失败带原因", "cert_failed", map[string]any{"identifier": "a.example.com", "renewal": true, "error": errors.New("acme: boom")},
			Event{Kind: EventFailed, Domain: "a.example.com", Renewal: true, Err: "acme: boom"}, true},
		{"不关心的事件", "cached_managed_cert", map[string]any{"sans": []string{"a.example.com"}}, Event{}, false},
		{"没有域名", "cert_obtained", map[string]any{}, Event{}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := translate(tc.event, tc.data)
			if ok != tc.ok || got != tc.want {
				t.Errorf("translate = %+v, %v; want %+v, %v", got, ok, tc.want, tc.ok)
			}
		})
	}
}

func newTestMagic(t *testing.T) *Magic {
	t.Helper()
	m, err := NewMagic(filepath.Join(t.TempDir(), "certs"), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	if err := m.Configure(readyConf, nil); err != nil {
		t.Fatal(err)
	}
	return m
}

// plant 在 certmagic 的存储布局里为 domain 放一份自签证书与私钥，模拟 certmagic 签发后的落盘结果。
func plant(t *testing.T, m *Magic, issuerKey, domain string, notAfter time.Time) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: domain}, DNSNames: []string{domain},
		NotBefore: notAfter.Add(-time.Hour), NotAfter: notAfter,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, _ := x509.MarshalECPrivateKey(key)
	for p, b := range map[string][]byte{
		certmagic.StorageKeys.SiteCert(issuerKey, domain):       pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		certmagic.StorageKeys.SitePrivateKey(issuerKey, domain): pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}),
		certmagic.StorageKeys.SiteMeta(issuerKey, domain):       []byte("{}"),
	} {
		full := m.path(p)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMagicLocate(t *testing.T) {
	m := newTestMagic(t)
	if _, ok, err := m.Locate("a.example.com"); ok || err != nil {
		t.Fatalf("Locate before issuance = ok %v, err %v", ok, err)
	}
	notAfter := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	issuer := m.cur.Load().issuerKey
	plant(t, m, issuer, "a.example.com", notAfter)

	f, ok, err := m.Locate("a.example.com")
	if err != nil || !ok {
		t.Fatalf("Locate = %+v, %v, %v", f, ok, err)
	}
	// 路径是绝对路径、在数据目录的 certs/ 下，文件名可以直接填进入站的证书路径。
	if !filepath.IsAbs(f.CertFile) || !strings.HasPrefix(f.CertFile, m.dir+string(filepath.Separator)) || !strings.HasSuffix(f.CertFile, "a.example.com.crt") ||
		!strings.HasSuffix(f.KeyFile, "a.example.com.key") || !f.NotAfter.Equal(notAfter) {
		t.Errorf("Locate = %+v", f)
	}
	if st, err := os.Stat(f.KeyFile); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("key file: %v %v", st, err)
	}

	// 换了 CA 之后，旧 CA 名下的证书不算数。
	other := readyConf
	other.CA = CAZeroSSL
	if err := m.Configure(other, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := m.Locate("a.example.com"); ok {
		t.Error("certificate of another CA was located")
	}
}

func TestMagicRemove(t *testing.T) {
	m := newTestMagic(t)
	issKey := m.cur.Load().issuerKey
	plant(t, m, issKey, "a.example.com", time.Now().Add(time.Hour))
	plant(t, m, "acme-v02.api.letsencrypt.org-directory", "a.example.com", time.Now().Add(time.Hour)) // 另一个 CA 名下的同名证书
	plant(t, m, issKey, "b.example.com", time.Now().Add(time.Hour))
	plant(t, m, issKey, "aa.example.com", time.Now().Add(time.Hour))
	staple := m.path("ocsp/a.example.com-123abc")
	decoy := m.path("ocsp/b.example.com-123abc")
	for _, p := range []string{staple, decoy} {
		_ = os.MkdirAll(filepath.Dir(p), 0o700)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	outside := filepath.Join(filepath.Dir(m.dir), "keep.txt")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := m.Remove("a.example.com"); err != nil {
		t.Fatal(err)
	}
	gone := []string{
		certmagic.StorageKeys.CertsSitePrefix(issKey, "a.example.com"),
		certmagic.StorageKeys.CertsSitePrefix("acme-v02.api.letsencrypt.org-directory", "a.example.com"),
	}
	for _, k := range gone {
		if _, err := os.Stat(m.path(k)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s still exists (err %v)", k, err)
		}
	}
	if _, err := os.Stat(staple); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("OCSP staple still exists (err %v)", err)
	}
	for _, p := range []string{
		m.path(certmagic.StorageKeys.CertsSitePrefix(issKey, "b.example.com")),
		m.path(certmagic.StorageKeys.CertsSitePrefix(issKey, "aa.example.com")), // 后缀相同的另一个域名
		decoy, outside,
	} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s was removed: %v", p, err)
		}
	}

	// 不是规范域名的输入根本不会拼出路径。
	for _, bad := range []string{"../keep.txt", "..", "", "a/b.example.com", "a.*.example.com", "*"} {
		if err := m.Remove(bad); err == nil {
			t.Errorf("Remove(%q) succeeded", bad)
		}
	}
	if _, err := os.Stat(outside); err != nil {
		t.Errorf("file outside the storage was removed: %v", err)
	}
	// 没有 certificates 目录（从没签发过）也不是错误。
	if err := newTestMagic(t).Remove("c.example.com"); err != nil {
		t.Errorf("Remove on empty storage: %v", err)
	}
}

// 回调把事件转发出去、永远返回 nil（返回错误会中止 certmagic 的一次签发）；Close 之后不会卡住发送方。
func TestMagicEvents(t *testing.T) {
	m := newTestMagic(t)
	if err := m.onEvent(context.Background(), "cert_failed", map[string]any{"identifier": "a.example.com", "error": errors.New("x")}); err != nil {
		t.Fatal(err)
	}
	if err := m.onEvent(context.Background(), "tls_get_certificate", nil); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-m.Events():
		if want := (Event{Kind: EventFailed, Domain: "a.example.com", Err: "x"}); ev != want {
			t.Errorf("event = %+v, want %+v", ev, want)
		}
	default:
		t.Fatal("no event forwarded")
	}
	select {
	case ev := <-m.Events():
		t.Errorf("uninteresting event forwarded: %+v", ev)
	default:
	}

	m.Close()
	m.Close() // 幂等
	for range eventBuffer + 5 {
		_ = m.onEvent(context.Background(), "cert_failed", map[string]any{"identifier": "a.example.com"}) // 满了也不能阻塞
	}
}

// 配置只做 HTTP-01：禁用 TLS-ALPN，验证端口取自设置。
func TestMagicConfigure(t *testing.T) {
	m := newTestMagic(t)
	conf := Settings{Email: "me@example.com", CA: CALetsEncrypt, Agreed: true, HTTPPort: 18081}
	if err := m.Configure(conf, nil); err != nil {
		t.Fatal(err)
	}
	iss, ok := m.cur.Load().http.Issuers[0].(*certmagic.ACMEIssuer)
	if !ok {
		t.Fatalf("issuer is %T", m.cur.Load().http.Issuers[0])
	}
	if !iss.DisableTLSALPNChallenge || iss.DisableHTTPChallenge || iss.AltHTTPPort != 18081 || iss.DNS01Solver != nil ||
		iss.Email != conf.Email || !iss.Agreed || iss.CA != certmagic.LetsEncryptProductionCA || iss.NewAccountFunc != nil {
		t.Errorf("issuer = %+v", iss)
	}
	if err := m.Configure(Settings{CA: "bogus"}, nil); err == nil {
		t.Error("unknown CA accepted")
	}
	zero := conf
	zero.CA = CAZeroSSL
	if err := m.Configure(zero, nil); err != nil {
		t.Fatal(err)
	}
	if z := m.cur.Load().http.Issuers[0].(*certmagic.ACMEIssuer); z.CA != certmagic.ZeroSSLProductionCA || z.NewAccountFunc == nil {
		t.Errorf("zerossl issuer = %+v", z)
	}
}

// certmagic 的 zap 日志转进 slog，字段按键排序。
func TestZapToSlog(t *testing.T) {
	var buf bytes.Buffer
	h := slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo, ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
		if a.Key == slog.TimeKey {
			return slog.Attr{}
		}
		return a
	}})
	l := newZapLogger(slog.New(h)).Named("tls").With(zap.String("b", "2"))
	l.Debug("hidden")
	l.Info("obtaining", zap.String("a", "1"), zap.Error(errors.New("boom")))
	l.Error("failed")
	got := strings.Split(strings.TrimSpace(buf.String()), "\n")
	want := []string{
		`level=INFO msg=obtaining logger=tls a=1 b=2 error=boom`,
		`level=ERROR msg=failed logger=tls b=2`,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("log =\n%q\nwant\n%q", got, want)
	}
}

// issuerOf 取配置里唯一的 ACME 签发者。
func issuerOf(t *testing.T, cfg *certmagic.Config) *certmagic.ACMEIssuer {
	t.Helper()
	if len(cfg.Issuers) != 1 {
		t.Fatalf("issuers = %d, want 1", len(cfg.Issuers))
	}
	iss, ok := cfg.Issuers[0].(*certmagic.ACMEIssuer)
	if !ok {
		t.Fatalf("issuer is %T", cfg.Issuers[0])
	}
	return iss
}

// 验证方式的选择：HTTP-01 与 DNS-01 是不同的配置（certmagic 里设了 DNS01Solver 就只做 DNS-01，两者不能并存于一个 Issuer）。
func TestMagicChallengeSelection(t *testing.T) {
	m := newTestMagic(t)
	cf := &fakeDNS{}
	if err := m.Configure(readyConf, map[string]DNSProvider{"cloudflare": cf}); err != nil {
		t.Fatal(err)
	}
	st := m.cur.Load()

	httpCfg, err := st.configFor(assignment{challenge: ChallengeHTTP01})
	if err != nil {
		t.Fatal(err)
	}
	h := issuerOf(t, httpCfg)
	if h.DNS01Solver != nil || h.DisableHTTPChallenge || !h.DisableTLSALPNChallenge || h.AltHTTPPort != DefaultHTTPPort {
		t.Errorf("http issuer = %+v", h)
	}

	dnsCfg, err := st.configFor(assignment{challenge: ChallengeDNS01, provider: "cloudflare"})
	if err != nil {
		t.Fatal(err)
	}
	if dnsCfg == httpCfg {
		t.Fatal("DNS-01 and HTTP-01 share one config")
	}
	d := issuerOf(t, dnsCfg)
	sol, ok := d.DNS01Solver.(*certmagic.DNS01Solver)
	if !ok || sol.DNSProvider != DNSProvider(cf) {
		t.Fatalf("dns solver = %#v", d.DNS01Solver)
	}
	if !d.DisableTLSALPNChallenge || d.CA != h.CA || d.Email != h.Email || !d.Agreed {
		t.Errorf("dns issuer = %+v", d)
	}
	// 两份配置共用 CA 存储键，所以 Locate 对两者一视同仁。
	if h.IssuerKey() != d.IssuerKey() || h.IssuerKey() != st.issuerKey {
		t.Errorf("issuer keys differ: %q %q %q", h.IssuerKey(), d.IssuerKey(), st.issuerKey)
	}

	for name, a := range map[string]assignment{
		"提供商没配置": {challenge: ChallengeDNS01, provider: "route53"},
		"提供商为空":  {challenge: ChallengeDNS01},
		"未知验证方式": {challenge: "tls-alpn-01"},
	} {
		if _, err := st.configFor(a); err == nil {
			t.Errorf("%s: configFor succeeded", name)
		}
	}
}

// 续签经缓存的 GetConfigForCert 找回托管时选的配置；换了提供商凭据（重新 Configure）后拿到的是新配置。
func TestMagicConfigForCert(t *testing.T) {
	m := newTestMagic(t)
	if err := m.Configure(readyConf, map[string]DNSProvider{"cloudflare": &fakeDNS{}}); err != nil {
		t.Fatal(err)
	}
	m.assign["a.example.com"] = assignment{challenge: ChallengeHTTP01}
	m.assign["*.example.com"] = assignment{challenge: ChallengeDNS01, provider: "cloudflare"}
	m.assign["b.example.com"] = assignment{challenge: ChallengeDNS01, provider: "gone"}

	cert := func(name string) certmagic.Certificate { return certmagic.Certificate{Names: []string{name}} }
	st := m.cur.Load()
	if cfg, err := m.configForCert(cert("A.Example.com")); err != nil || cfg != st.http {
		t.Errorf("http cert: %v, %v", cfg, err)
	}
	cfg, err := m.configForCert(cert("*.example.com"))
	if err != nil || cfg != st.dns["cloudflare"] || issuerOf(t, cfg).DNS01Solver == nil {
		t.Errorf("wildcard cert: %v, %v", cfg, err)
	}
	for _, c := range []certmagic.Certificate{cert("b.example.com"), cert("unmanaged.example.com"), {}} {
		if _, err := m.configForCert(c); err == nil {
			t.Errorf("configForCert(%v) succeeded", c.Names)
		}
	}

	old := st.dns["cloudflare"]
	if err := m.Configure(readyConf, map[string]DNSProvider{"cloudflare": &fakeDNS{}}); err != nil {
		t.Fatal(err)
	}
	if cfg, _ := m.configForCert(cert("*.example.com")); cfg == old || cfg == nil {
		t.Error("renewal did not pick up the new configuration")
	}
}

// 没有提供商凭据时 Manage 一个 DNS-01 证书要报错，不会退回 HTTP-01，也不会留下托管。
func TestMagicManageNeedsProvider(t *testing.T) {
	m := newTestMagic(t)
	err := m.Manage(Cert{Domain: "*.example.com", Challenge: ChallengeDNS01, Provider: "cloudflare"})
	if err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Fatalf("err = %v", err)
	}
	if len(m.cancels) != 0 || len(m.assign) != 0 {
		t.Errorf("a failed Manage left state: %v %v", m.cancels, m.assign)
	}
	if err := m.Manage(Cert{Domain: "a.*.example.com", Challenge: ChallengeHTTP01}); err == nil {
		t.Error("invalid domain accepted")
	}
}

// 手动续签同样按证书的验证方式挑配置：提供商没配置就报错（不退回 HTTP-01），也不留下托管状态。
// 真正的续签要联网，不在这里测（Service 的流程用假后端测，真实 CA 留给手动验收）。
func TestMagicRenewNeedsProvider(t *testing.T) {
	m := newTestMagic(t)
	if err := m.Renew(Cert{Domain: "*.example.com", Challenge: ChallengeDNS01, Provider: "cloudflare"}); err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Fatalf("err = %v", err)
	}
	if err := m.Renew(Cert{Domain: "../x", Challenge: ChallengeHTTP01}); err == nil {
		t.Error("invalid domain accepted")
	}
	if len(m.cancels) != 0 || len(m.assign) != 0 {
		t.Errorf("a failed Renew left state: %v %v", m.cancels, m.assign)
	}
}

// 泛域名在存储里是 wildcard_.example.com：能 Locate、能 Remove，且与根域名互不影响。
func TestMagicWildcardStorage(t *testing.T) {
	m := newTestMagic(t)
	issuer := m.cur.Load().issuerKey
	exp := time.Now().Add(time.Hour)
	plant(t, m, issuer, "*.example.com", exp)
	plant(t, m, issuer, "example.com", exp)
	plant(t, m, issuer, "sub.example.com", exp)

	f, ok, err := m.Locate("*.example.com")
	if err != nil || !ok || !strings.HasSuffix(f.CertFile, "/wildcard_.example.com/wildcard_.example.com.crt") || !strings.HasPrefix(f.CertFile, m.dir) {
		t.Fatalf("Locate wildcard = %+v, %v, %v", f, ok, err)
	}
	if root, _, _ := m.Locate("example.com"); strings.Contains(root.CertFile, "wildcard") {
		t.Errorf("root domain located the wildcard: %+v", root)
	}

	staples := map[string]string{
		"wild":  m.path("ocsp/wildcard_.example.com-123abc"),
		"root":  m.path("ocsp/example.com-123abc"),
		"decoy": m.path("ocsp/example.com-b.net-123abc"), // 域名 example.com-b.net 的装订文件，前缀与根域名相同
	}
	for _, p := range staples {
		_ = os.MkdirAll(filepath.Dir(p), 0o700)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	exists := func(p string) bool { _, err := os.Stat(p); return err == nil }
	dir := func(d string) string { return m.path(certmagic.StorageKeys.CertsSitePrefix(issuer, d)) }

	if err := m.Remove("*.example.com"); err != nil {
		t.Fatal(err)
	}
	if exists(dir("*.example.com")) || exists(staples["wild"]) {
		t.Error("wildcard files still exist")
	}
	if !exists(dir("example.com")) || !exists(dir("sub.example.com")) || !exists(staples["root"]) || !exists(staples["decoy"]) {
		t.Error("removing the wildcard removed other domains' files")
	}

	if err := m.Remove("example.com"); err != nil {
		t.Fatal(err)
	}
	if exists(dir("example.com")) || exists(staples["root"]) {
		t.Error("root files still exist")
	}
	if !exists(dir("sub.example.com")) || !exists(staples["decoy"]) {
		t.Error("removing the root removed other domains' files")
	}
	if _, err := os.Stat(m.path("certificates")); err != nil {
		t.Errorf("certificates dir is gone: %v", err)
	}
}

func TestStorageName(t *testing.T) {
	tests := []struct {
		domain  string
		want    string
		wantErr bool
	}{
		{domain: "a.example.com", want: "a.example.com"},
		{domain: "*.example.com", want: "wildcard_.example.com"},
		{domain: "xn--fiq228c.example.com", want: "xn--fiq228c.example.com"},
		// 即使绕过了 NormalizeDomain，这些也不会变成可用的路径分量。
		{domain: "", wantErr: true},
		{domain: "..", wantErr: true},
		{domain: ".", wantErr: true},
		{domain: "../x", wantErr: true},
		{domain: "a/b", wantErr: true},
		{domain: `a\b`, wantErr: true},
		{domain: "a?b", wantErr: true},
		{domain: "a[b", wantErr: true},
	}
	for _, tt := range tests {
		got, err := storageName(tt.domain)
		if (err != nil) != tt.wantErr || got != tt.want {
			t.Errorf("storageName(%q) = %q, %v; want %q (err %v)", tt.domain, got, err, tt.want, tt.wantErr)
		}
	}
	// 经 NormalizeDomain 的任何合法域名都有合法的存储名，且不同域名的存储名不同。
	seen := map[string]string{}
	for _, in := range []string{"a.com", "*.a.com", "wildcard_.a.com", "b.a.com", "*.b.a.com"} {
		d, err := NormalizeDomain(in)
		if err != nil {
			if in == "wildcard_.a.com" {
				continue // 下划线不是合法的域名字符，永远到不了这里
			}
			t.Fatal(err)
		}
		n, err := storageName(d)
		if err != nil {
			t.Errorf("storageName(%q): %v", d, err)
		}
		if prev, dup := seen[n]; dup {
			t.Errorf("%q and %q share storage name %q", prev, d, n)
		}
		seen[n] = d
	}
}

// 注册表里的每一家都能用占位凭据建出提供商，并被 Magic 接受成 DNS-01 配置（不联网）。
func TestMagicAcceptsRegisteredProviders(t *testing.T) {
	m := newTestMagic(t)
	dns := map[string]DNSProvider{}
	for _, spec := range DNSProviders() {
		creds := map[string]string{}
		for _, f := range spec.Fields {
			creds[f.ID] = "placeholder"
		}
		p, err := spec.New(creds)
		if err != nil {
			t.Fatalf("%s: %v", spec.ID, err)
		}
		dns[spec.ID] = p
	}
	if err := m.Configure(readyConf, dns); err != nil {
		t.Fatal(err)
	}
	for id := range dns {
		cfg, err := m.cur.Load().configFor(assignment{challenge: ChallengeDNS01, provider: id})
		if err != nil || issuerOf(t, cfg).DNS01Solver == nil {
			t.Errorf("%s: %v", id, err)
		}
	}
}
