package httpapi

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/cert"
	"github.com/KnifelfStudio/cantabox/internal/store"
)

// testActivePort 是 harness 里面板这次启动监听的端口；busyPort 是设置服务的端口检查认为已被占用的端口。
const (
	testActivePort = 9527
	busyPort       = 8443
)

// addCert 在库里登记一张证书；issued 时在临时目录写一对自签证书文件（序列号 serial）。
func (hn *harness) addCert(t *testing.T, domain string, issued bool, serial int64) int64 {
	t.Helper()
	c := cert.Cert{Domain: domain, Challenge: cert.ChallengeDNS01, Status: cert.StatusPending, CreatedAt: time.Unix(1, 0)}
	if issued {
		dir := t.TempDir()
		c.Status, c.CertFile, c.KeyFile = cert.StatusIssued, filepath.Join(dir, "c.crt"), filepath.Join(dir, "c.key")
		priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		tmpl := &x509.Certificate{SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: domain}, DNSNames: []string{domain}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
		if err != nil {
			t.Fatal(err)
		}
		keyDER, err := x509.MarshalECPrivateKey(priv)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(c.KeyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(c.CertFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	created, err := store.NewCerts(hn.db).Create(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	return created.ID
}

// 面板 HTTPS 的状态跟着基础域名与证书走，不用重启：没设域名是 off；设了域名没证书是 no_cert；证书签发后是 on；
// 证书被删（不再拦着：面板按域名现找）退回 no_cert。
func TestSettingsReportHTTPSState(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	save := func(domain string) settingsResponse {
		t.Helper()
		rec := hn.putSettings(cookie, settingsRequest{PanelPath: "p", Domain: domain})
		if rec.Code != http.StatusOK {
			t.Fatalf("PUT domain %q = %d %s", domain, rec.Code, rec.Body)
		}
		return decodeBody[settingsResponse](t, rec)
	}
	if got := save("panel.example.com"); got.HTTPS != (httpsResponse{State: "no_cert"}) {
		t.Fatalf("domain without a certificate: %+v", got.HTTPS)
	}
	hn.addCert(t, "panel.example.com", false, 0) // 还没签发的不算
	if got := hn.getSettings(t, cookie); got.HTTPS.State != "no_cert" {
		t.Errorf("a pending certificate: %+v", got.HTTPS)
	}
	issued := hn.addCert(t, "*.example.com", true, 1)
	if got := hn.getSettings(t, cookie); got.HTTPS != (httpsResponse{State: "on", CertDomain: "*.example.com"}) {
		t.Errorf("a wildcard certificate covering the domain: %+v", got.HTTPS)
	}
	if got := save("other.net"); got.HTTPS.State != "no_cert" {
		t.Errorf("another domain: %+v", got.HTTPS)
	}
	if got := save(""); got.HTTPS.State != "off" {
		t.Errorf("no domain: %+v", got.HTTPS)
	}
	save("panel.example.com")
	if rec := hn.do("DELETE", apiPath+"/certs/"+strconv.FormatInt(issued, 10), "{}", withCookie(cookie)); rec.Code != http.StatusNoContent {
		t.Errorf("deleting the certificate the panel uses = %d %s, want 204", rec.Code, rec.Body)
	}
	if got := hn.getSettings(t, cookie); got.HTTPS.State != "no_cert" {
		t.Errorf("after deleting the certificate: %+v", got.HTTPS)
	}
}

// 「重启面板」只认登录会话，先回 202 再重启。
func TestRestartPanel(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	if rec := hn.do("POST", apiPath+"/panel/restart", "{}", withCookie(cookie)); rec.Code != http.StatusAccepted || *hn.restarts != 1 {
		t.Errorf("restart = %d %s, restarts %d", rec.Code, rec.Body, *hn.restarts)
	}
}

// 面板端口上的 TLS 与明文用的是同一个 handler：面板路径、其余 404、订阅端点的例外与明文上完全一致；经 HTTPS 登录的 cookie 带 Secure。
func TestPanelPortServesTLSWithTheSameHandler(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	hn.addCert(t, "panel.example.com", true, 7)
	if rec := hn.putSettings(cookie, settingsRequest{PanelPath: "p", Domain: "panel.example.com"}); rec.Code != http.StatusOK {
		t.Fatalf("set the domain = %d %s", rec.Code, rec.Body)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: hn.panelHTTPS.Handler(hn.h)}
	go func() { _ = srv.Serve(hn.panelHTTPS.Listener(ln)) }()
	t.Cleanup(func() { _ = srv.Close() })

	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true, ServerName: "panel.example.com"}}} // 自签证书；SNI 必须是基础域名
	base := "https://" + ln.Addr().String()
	var session *http.Cookie
	get := func(path string) (int, string, *http.Response) {
		t.Helper()
		req, _ := http.NewRequest("GET", base+path, nil)
		if session != nil {
			req.AddCookie(session) // 不用 cookiejar：harness 的假时钟让 cookie 的 Expires 落在过去，jar 会丢掉它
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b), resp
	}
	if code, body, resp := get("/testpanel/"); code != http.StatusOK || !strings.Contains(body, "app") || resp.TLS.PeerCertificates[0].SerialNumber.Int64() != 7 {
		t.Errorf("panel over HTTPS = %d %q", code, body)
	}
	otherCode, otherBody, _ := get("/elsewhere")
	if otherCode != http.StatusNotFound {
		t.Errorf("unknown path = %d", otherCode)
	}
	if code, body, _ := get("/sub/bad-token"); code != otherCode || body != otherBody {
		t.Errorf("invalid subscription token = %d %q, want the same 404 as an unknown path", code, body)
	}
	if code, body, _ := get("/sub/good"); code != http.StatusOK || body != "node-1\n" {
		t.Errorf("subscription over HTTPS = %d %q", code, body)
	}

	loginBody, _ := json.Marshal(map[string]string{"username": hn.creds.Username, "password": hn.creds.Password})
	resp, err := client.Post(base+apiPath+"/auth/login", "application/json", strings.NewReader(string(loginBody)))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	for _, c := range resp.Cookies() {
		if c.Name == secureSessionCookieName {
			session = c
		}
	}
	if resp.StatusCode != http.StatusOK || session == nil || !session.Secure {
		t.Fatalf("login over HTTPS = %d, session cookie %v; want a Secure %s", resp.StatusCode, session, secureSessionCookieName)
	}
	if code, body, _ := get(apiPath + "/settings"); code != http.StatusOK {
		t.Errorf("API over HTTPS with the session = %d %s", code, body)
	}
}
