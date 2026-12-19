package store

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/cert"
	"github.com/KnifelfStudio/cantabox/internal/inbound"
)

func TestCertsRoundTrip(t *testing.T) {
	ctx := context.Background()
	repo := NewCerts(newTestDB(t))

	created := time.Unix(1_700_000_000, 0).UTC()
	c, err := repo.Create(ctx, cert.Cert{Domain: "a.example.com", Challenge: cert.ChallengeHTTP01, Status: cert.StatusPending, CreatedAt: created})
	if err != nil {
		t.Fatal(err)
	}
	// 新建的记录没有到期时间与结果：零值时间往返后仍是零值。来源缺省 acme，覆盖的域名缺省就是 domain。
	want := cert.Cert{ID: c.ID, Domain: "a.example.com", Source: cert.SourceACME, Names: []string{"a.example.com"}, Challenge: cert.ChallengeHTTP01, Status: cert.StatusPending, CreatedAt: created}
	if !reflect.DeepEqual(c, want) {
		t.Fatalf("Create = %+v, want %+v", c, want)
	}
	if got, err := repo.Get(ctx, c.ID); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Get = %+v %v, want %+v", got, err, want)
	}
	if got, err := repo.ByDomain(ctx, "a.example.com"); err != nil || got.ID != c.ID {
		t.Fatalf("ByDomain = %+v %v", got, err)
	}

	want.Status, want.CertFile, want.KeyFile = cert.StatusIssued, "/d/a.crt", "/d/a.key"
	want.NotAfter = created.Add(90 * 24 * time.Hour)
	want.LastResult, want.LastResultAt = cert.ResultOK, created.Add(time.Minute)
	if err := repo.UpdateState(ctx, want); err != nil {
		t.Fatal(err)
	}
	list, err := repo.List(ctx)
	if err != nil || len(list) != 1 || !reflect.DeepEqual(list[0], want) {
		t.Fatalf("List = %+v %v, want %+v", list, err, want)
	}

	if _, err := repo.Create(ctx, cert.Cert{Domain: "a.example.com", Challenge: cert.ChallengeHTTP01, Status: cert.StatusPending}); err == nil {
		t.Error("duplicate domain was stored")
	}
	if _, err := repo.Create(ctx, cert.Cert{Domain: "b.example.com", Challenge: cert.ChallengeHTTP01, Status: "bogus"}); err == nil {
		t.Error("unknown status was stored")
	}
	if _, err := repo.Create(ctx, cert.Cert{Domain: "c.example.com", Challenge: "tls-alpn-01", Status: cert.StatusPending}); err == nil {
		t.Error("unknown challenge was stored")
	}
	// 泛域名与根域名是两条记录；验证方式与提供商往返不丢。
	w, err := repo.Create(ctx, cert.Cert{Domain: "*.example.com", Challenge: cert.ChallengeDNS01, Provider: "cloudflare", Status: cert.StatusPending, CreatedAt: created})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := repo.ByDomain(ctx, "*.example.com"); err != nil || got.ID != w.ID || got.Challenge != cert.ChallengeDNS01 || got.Provider != "cloudflare" {
		t.Errorf("wildcard ByDomain = %+v, %v", got, err)
	}
	if err := repo.Delete(ctx, w.ID); err != nil {
		t.Fatal(err)
	}

	// 上传的证书：来源与全部域名往返；没有验证方式（列里的缺省值读出时清空）；UpdateState 能换掉覆盖的域名。
	u, err := repo.Create(ctx, cert.Cert{Domain: "u.example.com", Source: cert.SourceCustom, Names: []string{"u.example.com", "*.u.example.com"}, Status: cert.StatusPending, CreatedAt: created})
	if err != nil {
		t.Fatal(err)
	}
	u.Status, u.Names, u.CertFile, u.KeyFile = cert.StatusIssued, []string{"u.example.com", "v.example.com"}, "/d/custom/3/fullchain.pem", "/d/custom/3/privkey.pem"
	if err := repo.UpdateState(ctx, u); err != nil {
		t.Fatal(err)
	}
	if got, err := repo.Get(ctx, u.ID); err != nil || !reflect.DeepEqual(got, u) || got.Challenge != "" {
		t.Errorf("custom Get = %+v %v, want %+v", got, err, u)
	}
	if _, err := repo.Create(ctx, cert.Cert{Domain: "x.example.com", Source: "manual", Status: cert.StatusPending}); err == nil {
		t.Error("unknown source was stored")
	}
	if err := repo.Delete(ctx, u.ID); err != nil {
		t.Fatal(err)
	}

	if err := repo.Delete(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"get":      second(repo.Get(ctx, c.ID)),
		"bydomain": second(repo.ByDomain(ctx, "a.example.com")),
		"update":   repo.UpdateState(ctx, want),
		"delete":   repo.Delete(ctx, c.ID),
	} {
		if !errors.Is(err, cert.ErrNotFound) {
			t.Errorf("%s after delete: err = %v, want ErrNotFound", name, err)
		}
	}
}

func second[T any](_ T, err error) error { return err }

func TestCertSettings(t *testing.T) {
	ctx := context.Background()
	repo := NewCerts(newTestDB(t))
	if _, ok, err := repo.Settings(ctx); ok || err != nil {
		t.Fatalf("empty Settings = ok %v, err %v", ok, err)
	}
	want := cert.Settings{Email: "a@example.com", CA: cert.CAZeroSSL, Agreed: true, HTTPPort: 8081}
	if err := repo.SaveSettings(ctx, want); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := repo.Settings(ctx); !ok || err != nil || got != want {
		t.Fatalf("Settings = %+v %v %v, want %+v", got, ok, err, want)
	}
}

// DNS 凭据存的是密文的 base64：往返不变，没有时 ok 为 false，删除幂等；各提供商互不影响。
func TestDNSCredentials(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	repo := NewCerts(db)
	if _, ok, err := repo.DNSCredentials(ctx, "cloudflare"); ok || err != nil {
		t.Fatalf("empty = ok %v, err %v", ok, err)
	}
	sealed := []byte{0, 1, 2, 254, 255}
	if err := repo.SaveDNSCredentials(ctx, "cloudflare", sealed); err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveDNSCredentials(ctx, "other", []byte("o")); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := repo.DNSCredentials(ctx, "cloudflare"); err != nil || !ok || !reflect.DeepEqual(got, sealed) {
		t.Errorf("DNSCredentials = %v %v %v", got, ok, err)
	}
	if err := repo.SaveDNSCredentials(ctx, "cloudflare", []byte("v2")); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := repo.DNSCredentials(ctx, "cloudflare"); string(got) != "v2" {
		t.Errorf("overwrite = %q", got)
	}
	for range 2 {
		if err := repo.DeleteDNSCredentials(ctx, "cloudflare"); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok, _ := repo.DNSCredentials(ctx, "cloudflare"); ok {
		t.Error("still there after delete")
	}
	if _, ok, _ := repo.DNSCredentials(ctx, "other"); !ok {
		t.Error("deleting one provider removed another")
	}
	// 库里的值被改坏：报错而不是返回垃圾。
	if _, err := db.ExecContext(ctx, "INSERT INTO settings(key, value) VALUES (?, '!!notbase64')", cert.DNSCredentialKey("bad")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := repo.DNSCredentials(ctx, "bad"); err == nil {
		t.Error("corrupt value accepted")
	}
}

// 入站引用面板证书：cert_id 随 TLS 的 JSON 列往返；Inbounds.Cert 给出"能不能用"，Certs.InboundsUsing 给出谁在用。
func TestInboundCertReferences(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	certs, ins := NewCerts(db), NewInbounds(db)
	mk := func(c cert.Cert) int64 {
		t.Helper()
		c.Challenge, c.CreatedAt = cert.ChallengeDNS01, time.Unix(1, 0)
		created, err := certs.Create(ctx, c)
		if err != nil {
			t.Fatal(err)
		}
		return created.ID
	}
	issued := mk(cert.Cert{Domain: "a.example.com", Status: cert.StatusIssued, CertFile: "/d/a.crt", KeyFile: "/d/a.key"})
	failed := mk(cert.Cert{Domain: "b.example.com", Status: cert.StatusFailed, CertFile: "/d/b.crt", KeyFile: "/d/b.key"}) // 曾经签发过，后来重签失败
	pending := mk(cert.Cert{Domain: "c.example.com", Status: cert.StatusPending})

	tests := []struct {
		id     int64
		ok     bool
		issued bool
	}{{issued, true, true}, {failed, true, false}, {pending, true, false}, {999, false, false}}
	for _, tt := range tests {
		got, ok, err := ins.Cert(ctx, tt.id)
		if err != nil || ok != tt.ok || got.Issued != tt.issued {
			t.Errorf("Cert(%d) = %+v %v %v, want ok=%v issued=%v", tt.id, got, ok, err, tt.ok, tt.issued)
		}
	}
	if got, _, _ := ins.Cert(ctx, issued); got.Domain != "a.example.com" || got.CertFile != "/d/a.crt" || got.KeyFile != "/d/a.key" {
		t.Errorf("Cert(issued) = %+v", got)
	}

	a := sampleInbound("a", 20001)
	a.TLS = inbound.TLS{Mode: inbound.TLSCert, CertID: issued}
	b := sampleInbound("b", 20002)
	b.TLS, b.Enabled = inbound.TLS{Mode: inbound.TLSCert, CertID: issued}, false // 停用的也算在用：重新启用时要有证书
	for _, in := range []inbound.Inbound{a, b, sampleInbound("c", 20003)} {
		if _, err := ins.Create(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := ins.Get(ctx, 1); err != nil || got.TLS.CertID != issued {
		t.Errorf("cert_id did not round-trip: %+v %v", got.TLS, err)
	}
	if got, err := certs.InboundsUsing(ctx, issued); err != nil || !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Errorf("InboundsUsing(issued) = %v %v", got, err)
	}
	if got, err := certs.InboundsUsing(ctx, pending); err != nil || len(got) != 0 {
		t.Errorf("InboundsUsing(pending) = %v %v", got, err)
	}
}

// 面板 HTTPS 的证书按域名找：只认已签发且有文件的；精确域名优先于泛域名。
func TestPanelHTTPSCertFor(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	certs := NewCerts(db)
	for _, c := range []cert.Cert{
		{Domain: "*.example.com", Challenge: cert.ChallengeDNS01, Status: cert.StatusIssued, CertFile: "/d/w.crt", KeyFile: "/d/w.key"},
		{Domain: "panel.example.com", Challenge: cert.ChallengeDNS01, Status: cert.StatusFailed, CertFile: "/d/f.crt", KeyFile: "/d/f.key"},
		// 已过期的证书不会被选中。
		{Domain: "old.example.com", Challenge: cert.ChallengeDNS01, Status: cert.StatusIssued, CertFile: "/d/o.crt", KeyFile: "/d/o.key", NotAfter: time.Now().Add(-time.Hour)},
	} {
		c.CreatedAt = time.Unix(1, 0)
		if _, err := certs.Create(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	p := NewPanelHTTPS(db)
	for _, tt := range []struct {
		host string
		want string // 命中的证书域名，空表示没有
	}{
		{"panel.example.com", "*.example.com"}, // 精确域名那张没签发成功，退到泛域名
		{"example.com", ""},
		{"a.b.example.com", ""},
		{"old.example.com", "*.example.com"}, // 精确域名那张过期了，退到泛域名
	} {
		got, ok, err := p.CertFor(ctx, tt.host)
		if err != nil || ok != (tt.want != "") || got.Domain != tt.want {
			t.Errorf("CertFor(%q) = %+v %v %v, want %q", tt.host, got, ok, err, tt.want)
		}
	}
	// 精确域名的证书签发成功后，它优先于泛域名。
	failed, err := certs.ByDomain(ctx, "panel.example.com")
	if err != nil {
		t.Fatal(err)
	}
	failed.Status = cert.StatusIssued
	if err := certs.UpdateState(ctx, failed); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := p.CertFor(ctx, "panel.example.com"); err != nil || !ok || got.Domain != "panel.example.com" {
		t.Errorf("CertFor after issuing = %+v %v %v, want the exact certificate", got, ok, err)
	}
}
