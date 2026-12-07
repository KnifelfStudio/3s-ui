package panelhttps

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

const panelDomain = "panel.example.com"

// fakeStore 是内存里的 Store：certs 里放着的就是"已签发且覆盖基础域名"的那张。
type fakeStore struct {
	mu   sync.Mutex
	cert *Cert
}

func (f *fakeStore) CertFor(_ context.Context, host string) (Cert, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cert == nil || host != panelDomain {
		return Cert{}, false, nil
	}
	return *f.cert, true, nil
}

// writeCert 像 certmagic 那样写一对自签证书：同目录写临时文件再改名，先私钥后证书。
func writeCert(t *testing.T, crt, key string, serial int64) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: panelDomain}, DNSNames: []string{panelDomain},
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
	replaceFile(t, key, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))
	replaceFile(t, crt, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func replaceFile(t *testing.T, path string, data []byte) {
	t.Helper()
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tmp.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := tmp.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		t.Fatal(err)
	}
}

type fixture struct {
	store    *fakeStore
	svc      *Service
	addr     string
	crt, key string
	domain   string // 设置里的基础域名，测试里可以改
	mu       sync.Mutex
}

// newFixture 在本机一个空闲端口上起一个同时说明文与 TLS 的服务，handler 回显路径。证书文件已写好（序列号 1），但 store 里还没有它。
func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	fx := &fixture{store: &fakeStore{}, crt: filepath.Join(dir, "a.crt"), key: filepath.Join(dir, "a.key"), domain: panelDomain}
	writeCert(t, fx.crt, fx.key, 1)
	svc, err := NewService(Config{
		Store: fx.store, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Domain: func(context.Context) (string, error) {
			fx.mu.Lock()
			defer fx.mu.Unlock()
			return fx.domain, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	fx.svc = svc
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	fx.addr = ln.Addr().String()
	srv := &http.Server{Handler: svc.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "panel "+r.URL.Path)
	}))}
	go func() { _ = srv.Serve(svc.Listener(ln)) }()
	t.Cleanup(func() { _ = srv.Close() })
	return fx
}

func (fx *fixture) useCert() {
	fx.store.cert = &Cert{Domain: panelDomain, CertFile: fx.crt, KeyFile: fx.key}
}

func (fx *fixture) setDomain(d string) {
	fx.mu.Lock()
	fx.domain = d
	fx.mu.Unlock()
}

// served 返回此刻新握手出示的证书序列号；握手失败为 -1。
func (fx *fixture) served() int64 {
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: time.Second}, "tcp", fx.addr, &tls.Config{InsecureSkipVerify: true, ServerName: panelDomain}) // 只看出示的是哪张
	if err != nil {
		return -1
	}
	defer conn.Close()
	return conn.ConnectionState().PeerCertificates[0].SerialNumber.Int64()
}

// noRedirect 的客户端不跟随重定向，让测试看到它。
var noRedirect = &http.Client{
	Timeout:       2 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	Transport:     &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true, ServerName: panelDomain}},
}

func (fx *fixture) get(t *testing.T, scheme, host, path string, header http.Header) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest("GET", scheme+"://"+fx.addr+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = host
	for k, v := range header {
		req.Header[k] = v
	}
	resp, err := noRedirect.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, string(body)
}

// 同一个端口上明文与 TLS 都由同一个 handler 应答；有证书之前 TLS 握手失败而明文照常可用，
// 签发之后不用重启就能握手，续签换文件之后新连接拿到新证书。
func TestSamePortServesPlainAndTLS(t *testing.T) {
	fx := newFixture(t)
	if got := fx.served(); got != -1 {
		t.Fatalf("handshake succeeded without a certificate (serial %d)", got)
	}
	if _, body := fx.get(t, "http", fx.addr, "/x", nil); body != "panel /x" {
		t.Errorf("plain body = %q", body)
	}

	fx.useCert()
	if got := fx.served(); got != 1 {
		t.Fatalf("serial = %d, want 1", got)
	}
	if _, body := fx.get(t, "https", fx.addr, "/x/y", nil); body != "panel /x/y" {
		t.Errorf("TLS body = %q", body)
	}
	writeCert(t, fx.crt, fx.key, 2) // 续签：certmagic 原子替换两个文件
	if got := fx.served(); got != 2 {
		t.Errorf("after renewal serial = %d, want 2", got)
	}
	// 最低 TLS 1.2。
	if conn, err := tls.Dial("tcp", fx.addr, &tls.Config{InsecureSkipVerify: true, MaxVersion: tls.VersionTLS11}); err == nil {
		conn.Close()
		t.Error("TLS 1.1 handshake succeeded")
	}
}

// SNI 不是基础域名的握手（别的域名、IP、没有 SNI）一律失败，不出示证书让浏览器点"继续访问"。
func TestHandshakeRejectsOtherSNI(t *testing.T) {
	fx := newFixture(t)
	fx.useCert()
	for name, sni := range map[string]string{"other domain": "evil.example.com", "no SNI": "", "parent domain": "example.com"} {
		conn, err := tls.DialWithDialer(&net.Dialer{Timeout: time.Second}, "tcp", fx.addr, &tls.Config{InsecureSkipVerify: true, ServerName: sni})
		if err == nil {
			conn.Close()
			t.Errorf("%s: handshake succeeded", name)
		}
	}
	if got := fx.served(); got != 1 {
		t.Errorf("base domain serial = %d, want 1", got)
	}
}

// 有证书时用基础域名访问的明文请求被临时重定向到 HTTPS；用 IP、经代理终止了 TLS 的、没有证书的都不动。
func TestPlainRequestsRedirect(t *testing.T) {
	fx := newFixture(t)
	hostPort := panelDomain + ":9527"

	if resp, body := fx.get(t, "http", hostPort, "/p/", nil); resp.StatusCode != 200 || body != "panel /p/" {
		t.Errorf("without a certificate: %d %q, want served plain", resp.StatusCode, body)
	}
	fx.useCert()
	resp, _ := fx.get(t, "http", hostPort, "/p/a?b=1", nil)
	if resp.StatusCode != http.StatusTemporaryRedirect || resp.Header.Get("Location") != "https://"+hostPort+"/p/a?b=1" {
		t.Errorf("redirect = %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if resp, _ := fx.get(t, "http", "PANEL.example.com", "/", nil); resp.StatusCode != http.StatusTemporaryRedirect {
		t.Errorf("host match is case-sensitive: %d", resp.StatusCode)
	}
	for name, tc := range map[string]struct {
		host   string
		header http.Header
	}{
		"IP host":               {host: fx.addr},
		"other name":            {host: "other.example.com"},
		"proxy already did TLS": {host: panelDomain, header: http.Header{"X-Forwarded-Proto": {"https"}}},
	} {
		if resp, body := fx.get(t, "http", tc.host, "/p/", tc.header); resp.StatusCode != 200 || body != "panel /p/" {
			t.Errorf("%s: %d %q, want served plain", name, resp.StatusCode, body)
		}
	}
	fx.setDomain("")
	if resp, _ := fx.get(t, "http", hostPort, "/", nil); resp.StatusCode != 200 {
		t.Errorf("without a domain: %d", resp.StatusCode)
	}
}

// 状态：没域名、没证书、在用、文件读不出（不配对、坏了、被删）时沿用上一份并在状态里报出，好了自动恢复。
func TestStatus(t *testing.T) {
	ctx := context.Background()
	fx := newFixture(t)
	status := func() Status {
		t.Helper()
		st, err := fx.svc.Status(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}

	fx.setDomain("")
	if st := status(); st != (Status{State: StateOff}) {
		t.Errorf("no domain: %+v", st)
	}
	fx.setDomain(panelDomain)
	if st := status(); st != (Status{State: StateNoCert}) {
		t.Errorf("no certificate: %+v", st)
	}
	fx.useCert()
	if st := status(); st != (Status{State: StateOn, CertDomain: panelDomain}) {
		t.Errorf("on: %+v", st)
	}

	keyOnly := filepath.Join(t.TempDir(), "other.key")
	writeCert(t, filepath.Join(filepath.Dir(keyOnly), "other.crt"), keyOnly, 9)
	other, err := os.ReadFile(keyOnly)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		damage func()
	}{
		{"private key no longer matches", func() { replaceFile(t, fx.key, other) }},
		{"certificate is garbage", func() { replaceFile(t, fx.crt, []byte("not a certificate")) }},
		{"files are gone", func() { _ = os.Remove(fx.crt); _ = os.Remove(fx.key) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeCert(t, fx.crt, fx.key, 3)
			if got := fx.served(); got != 3 {
				t.Fatalf("serial = %d, want 3", got)
			}
			tc.damage()
			if got := fx.served(); got != 3 {
				t.Errorf("with broken files serial = %d, want the previous 3", got)
			}
			if st := status(); st.State != StateOn || st.Error == "" {
				t.Errorf("status = %+v, want on with the reload error", st)
			}
			writeCert(t, fx.crt, fx.key, 4)
			if got := fx.served(); got != 4 {
				t.Errorf("after repair serial = %d, want 4", got)
			}
			if st := status(); st.Error != "" {
				t.Errorf("status after repair = %+v", st)
			}
		})
	}
}

// 找到了证书但从没读出来过（文件不存在）：握手失败，状态是 error，明文不受影响、也不重定向。
func TestCertificateNeverReadable(t *testing.T) {
	fx := newFixture(t)
	fx.store.cert = &Cert{Domain: panelDomain, CertFile: filepath.Join(t.TempDir(), "gone.crt"), KeyFile: filepath.Join(t.TempDir(), "gone.key")}
	if got := fx.served(); got != -1 {
		t.Errorf("handshake succeeded (serial %d)", got)
	}
	if st, err := fx.svc.Status(context.Background()); err != nil || st.State != StateError || st.Error == "" {
		t.Errorf("status = %+v, %v", st, err)
	}
	if resp, body := fx.get(t, "http", panelDomain, "/p/", nil); resp.StatusCode != 200 || body != "panel /p/" {
		t.Errorf("plain: %d %q", resp.StatusCode, body)
	}
}
