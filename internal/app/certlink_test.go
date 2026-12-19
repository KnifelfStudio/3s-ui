package app

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/cert"
	"github.com/KnifelfStudio/cantabox/internal/config"
	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/store"
)

// fakeApplier 代替 core.Manager，记下 Apply 的次数；err 非空时模拟核心拒绝或起不来。
type fakeApplier struct {
	mu    sync.Mutex
	calls int
	err   error
}

func (f *fakeApplier) Apply(context.Context, store.Querier) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.err
}

func (f *fakeApplier) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// lockedBuffer 是可以在 Run 的协程写日志的同时由测试读取的 bytes.Buffer。
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// newLinkFixture 是一个真实的数据库，入站：1 号启用并绑定证书 1，2 号停用并绑定证书 2，3 号手填路径。
func newLinkFixture(t *testing.T) (*certLink, *fakeApplier, *lockedBuffer) {
	t.Helper()
	ctx := context.Background()
	logs := &lockedBuffer{}
	log := slog.New(slog.NewTextHandler(logs, nil))
	db, err := openStore(ctx, config.Config{DataDir: filepath.Join(t.TempDir(), "data")}, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	tls := func(id int64) inbound.TLS { return inbound.TLS{Mode: inbound.TLSCert, CertID: id} }
	for _, in := range []inbound.Inbound{
		{Name: "on", Protocol: inbound.Trojan, Port: 20001, Enabled: true, TLS: tls(1)},
		{Name: "off", Protocol: inbound.Trojan, Port: 20002, Enabled: false, TLS: tls(2)},
		{Name: "manual", Protocol: inbound.Trojan, Port: 20003, Enabled: true, TLS: inbound.TLS{Mode: inbound.TLSCert, CertificatePath: "/c", KeyPath: "/k"}},
	} {
		if _, err := store.NewInbounds(db).Create(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	fa := &fakeApplier{}
	l := newCertLink(db, fa, log)
	l.delay = 20 * time.Millisecond
	return l, fa, logs
}

// 只有确有启用的入站引用其中某张证书时才 Apply。
func TestCertLinkAppliesOnlyWhenReferenced(t *testing.T) {
	tests := []struct {
		name string
		ids  []int64
		want bool
	}{
		{"enabled inbound uses it", []int64{1}, true},
		{"only a disabled inbound uses it", []int64{2}, false},
		{"nobody uses it", []int64{3}, false},
		{"one of several is used", []int64{3, 2, 1}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l, fa, _ := newLinkFixture(t)
			ids := map[int64]bool{}
			for _, id := range tt.ids {
				ids[id] = true
			}
			applied, err := l.apply(context.Background(), ids)
			if err != nil || applied != tt.want || fa.count() != map[bool]int{true: 1, false: 0}[tt.want] {
				t.Errorf("apply = %v, %v; Apply called %d times, want applied=%v", applied, err, fa.count(), tt.want)
			}
		})
	}
}

// 一阵子里的多次通知合并成一次 Apply；失败只记一次日志，循环不退出，下一次通知照样处理。
func TestCertLinkRun(t *testing.T) {
	l, fa, logs := newLinkFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); l.Run(ctx) }()
	defer func() { cancel(); <-done }()

	for range 3 {
		l.CertObtained(1)
	}
	l.CertObtained(3)
	waitUntil(t, func() bool { return fa.count() >= 1 })
	time.Sleep(10 * l.delay)
	if n := fa.count(); n != 1 {
		t.Errorf("Apply called %d times for one burst, want 1", n)
	}

	l.CertObtained(3) // 没人用：不 Apply
	time.Sleep(10 * l.delay)
	if n := fa.count(); n != 1 {
		t.Errorf("Apply called for an unused certificate (%d calls)", n)
	}

	fa.mu.Lock()
	fa.err = errors.New("core_start_failed: boom")
	fa.mu.Unlock()
	for i := range 2 {
		l.CertObtained(1)
		waitUntil(t, func() bool { return fa.count() == 2+i })
	}
	time.Sleep(5 * l.delay) // 让最后一次的日志落下
	if n := strings.Count(logs.String(), "boom"); n != 1 {
		t.Errorf("failure logged %d times, want once:\n%s", n, logs)
	}
	fa.mu.Lock()
	fa.err = nil
	fa.mu.Unlock()
	l.CertObtained(1)
	waitUntil(t, func() bool {
		return strings.Contains(logs.String(), "applied sing-box config after a certificate was issued")
	})
}

func waitUntil(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// writeCert 像 certmagic 那样写一对自签证书：先写临时文件再改名（原子替换），先私钥后证书（saveCertResource 的顺序）。
func writeCert(t *testing.T, crt, key string, serial int64) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: "a.example.com"}, DNSNames: []string{"a.example.com"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []struct {
		path string
		blk  *pem.Block
	}{{key, &pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}}, {crt, &pem.Block{Type: "CERTIFICATE", Bytes: der}}} {
		tmp, err := os.CreateTemp(filepath.Dir(f.path), ".tmp")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tmp.Write(pem.EncodeToMemory(f.blk)); err != nil {
			t.Fatal(err)
		}
		if err := tmp.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp.Name(), f.path); err != nil {
			t.Fatal(err)
		}
	}
}

// servedSerial 返回入站这一刻握手时出示的证书序列号；连不上为 -1。
func servedSerial(port int) int64 {
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: time.Second}, "tcp", fmt.Sprintf("127.0.0.1:%d", port),
		&tls.Config{InsecureSkipVerify: true, ServerName: "a.example.com"}) // 只看出示的是哪张证书，不校验
	if err != nil {
		return -1
	}
	defer conn.Close()
	return conn.ConnectionState().PeerCertificates[0].SerialNumber.Int64()
}

// 验收（3.3）：入站绑定面板证书后在真实 sing-box 上生效；续签只替换文件，sing-box 自己重新加载、核心不重启；
// 证书文件丢了的入站被略去而核心照常运行，证书回来后 certLink 的 Apply 让它重新上线。
func TestPanelCertAgainstRealSingBox(t *testing.T) {
	ctx := context.Background()
	s := newInboundStack(t, realSingBox(t))
	if err := s.mgr.Start(ctx); err != nil {
		t.Fatalf("start core: %v", err)
	}
	dir := t.TempDir()
	crt, key := filepath.Join(dir, "a.example.com.crt"), filepath.Join(dir, "a.example.com.key")
	writeCert(t, crt, key, 1)
	c, err := store.NewCerts(s.db).Create(ctx, cert.Cert{Domain: "a.example.com", Challenge: cert.ChallengeHTTP01, Status: cert.StatusIssued, CertFile: crt, KeyFile: key, CreatedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.svc.Create(ctx, inbound.Inbound{Name: "other", Protocol: inbound.VLESS})
	if err != nil {
		t.Fatal(err)
	}
	in, err := s.svc.Create(ctx, inbound.Inbound{Name: "panel", Protocol: inbound.Trojan, TLS: inbound.TLS{Mode: inbound.TLSCert, CertID: c.ID}})
	if err != nil {
		t.Fatalf("Create with a panel certificate: %v", err)
	}
	waitUntil(t, func() bool { return servedSerial(in.Port) == 1 })

	pid := s.mgr.Status(ctx).PID
	writeCert(t, crt, key, 2) // 续签
	waitUntil(t, func() bool { return servedSerial(in.Port) == 2 })
	if got := s.mgr.Status(ctx).PID; got != pid {
		t.Errorf("core restarted on renewal (pid %d → %d); sing-box should reload the files itself", pid, got)
	}

	link := newCertLink(s.db, s.mgr, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := os.Remove(crt); err != nil {
		t.Fatal(err)
	}
	if _, err := link.apply(ctx, map[int64]bool{c.ID: true}); err != nil {
		t.Fatalf("apply with the certificate file gone: %v", err)
	}
	waitClosed(t, fmt.Sprintf("127.0.0.1:%d", in.Port))
	dialEventually(t, fmt.Sprintf("127.0.0.1:%d", other.Port))

	writeCert(t, crt, key, 3) // 重新签发
	if _, err := link.apply(ctx, map[int64]bool{c.ID: true}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { return servedSerial(in.Port) == 3 })
}
