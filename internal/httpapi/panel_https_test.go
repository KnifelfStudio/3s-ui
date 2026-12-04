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
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/knifelf/3s-ui/internal/cert"
	"github.com/knifelf/3s-ui/internal/panelhttps"
	"github.com/knifelf/3s-ui/internal/store"
)

// testPanelHTTPSTx 与 app 里的 panelHTTPSTx 一样，把设置写入与监听的变化放进一个数据库事务。
type testPanelHTTPSTx struct{ db *store.DB }

func (t testPanelHTTPSTx) InTx(ctx context.Context, fn func(panelhttps.Store) error) error {
	return t.db.WithTx(ctx, func(q store.Querier) error { return fn(store.NewPanelHTTPS(q)) })
}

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

func (hn *harness) putPanelHTTPS(cookie *http.Cookie, req panelHTTPSRequest, opts ...reqOpt) *httptest.ResponseRecorder {
	body, _ := json.Marshal(req)
	return hn.do("PUT", apiPath+"/panel-https", string(body), append([]reqOpt{withCookie(cookie)}, opts...)...)
}

func (hn *harness) getPanelHTTPS(t *testing.T, cookie *http.Cookie) panelHTTPSResponse {
	t.Helper()
	rec := hn.do("GET", apiPath+"/panel-https", "", withCookie(cookie))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /panel-https = %d %s", rec.Code, rec.Body)
	}
	return decodeBody[panelHTTPSResponse](t, rec)
}

// testHTTPPort 是 harness 里面板 HTTP 监听的端口（面板 HTTPS 不能用它）。
const testHTTPPort = 9527

// 证书与端口的问题 400、端口此刻监听不了 409；保存只落库（重启后生效），在用的证书删不掉（409，说明是面板在用）。
func TestPanelHTTPSSettings(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	if got := hn.getPanelHTTPS(t, cookie); got != (panelHTTPSResponse{Port: 443, ActivePort: 443, HTTPPort: testHTTPPort, State: "off"}) {
		t.Fatalf("fresh = %+v", got)
	}
	issued := hn.addCert(t, "panel.example.com", true, 1)
	pending := hn.addCert(t, "pending.example.com", false, 0)

	for _, tc := range []struct {
		name string
		req  panelHTTPSRequest
	}{
		{"unknown certificate", panelHTTPSRequest{CertID: 999, Port: 443}},
		{"certificate not issued", panelHTTPSRequest{CertID: pending, Port: 443}},
		{"negative id", panelHTTPSRequest{CertID: -1, Port: 443}},
		{"port missing", panelHTTPSRequest{CertID: issued}},
		{"port out of range", panelHTTPSRequest{CertID: issued, Port: 65536}},
		{"port used by the panel", panelHTTPSRequest{CertID: issued, Port: testHTTPPort}},
	} {
		rec := hn.putPanelHTTPS(cookie, tc.req)
		if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_input" {
			t.Errorf("%s: %d %s, want 400 invalid_input", tc.name, rec.Code, rec.Body)
		}
	}
	busy, err := net.Listen("tcp", hn.httpsAddr)
	if err != nil {
		t.Fatal(err)
	}
	rec := hn.putPanelHTTPS(cookie, panelHTTPSRequest{CertID: issued, Port: 8443})
	busy.Close()
	if rec.Code != http.StatusConflict {
		t.Errorf("port busy: %d %s, want 409", rec.Code, rec.Body)
	}
	if got := hn.getPanelHTTPS(t, cookie); got.CertID != 0 || got.Port != 443 {
		t.Fatalf("a refused request changed panel HTTPS: %+v", got)
	}

	rec = hn.putPanelHTTPS(cookie, panelHTTPSRequest{CertID: issued, Port: 8443})
	want := panelHTTPSResponse{CertID: issued, Port: 8443, Domain: "panel.example.com", ActivePort: 443, HTTPPort: testHTTPPort, RestartRequired: true, State: "off"}
	if rec.Code != http.StatusOK || decodeBody[panelHTTPSResponse](t, rec) != want {
		t.Fatalf("turn on = %d %s, want %+v", rec.Code, rec.Body, want)
	}
	if _, err := tls.Dial("tcp", hn.httpsAddr, &tls.Config{InsecureSkipVerify: true}); err == nil {
		t.Error("serving HTTPS before the panel restarted")
	}

	del := apiPath + "/certs/" + strconv.FormatInt(issued, 10)
	if rec := hn.do("DELETE", del, "{}", withCookie(cookie)); rec.Code != http.StatusConflict || errorCode(t, rec) != "conflict" || !strings.Contains(rec.Body.String(), "panel's own HTTPS") {
		t.Errorf("delete the panel's certificate = %d %s, want 409 conflict naming panel HTTPS", rec.Code, rec.Body)
	}
	// 关着时端口不检查也不算要重启。
	rec = hn.putPanelHTTPS(cookie, panelHTTPSRequest{CertID: 0, Port: testHTTPPort})
	if got := decodeBody[panelHTTPSResponse](t, rec); rec.Code != http.StatusOK || got.State != "off" || got.RestartRequired {
		t.Fatalf("turn off = %d %s", rec.Code, rec.Body)
	}
	if rec := hn.do("DELETE", del, "{}", withCookie(cookie)); rec.Code != http.StatusNoContent {
		t.Errorf("delete after turning panel HTTPS off = %d %s", rec.Code, rec.Body)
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

// HTTPS 监听用的是同一个 handler：面板路径、其余 404、订阅端点的例外与 HTTP 上完全一致；经 HTTPS 登录的 cookie 带 Secure。
func TestPanelHTTPSServesTheSameHandler(t *testing.T) {
	hn := newHarness(t)
	cookie := hn.mustLogin(t)
	id := hn.addCert(t, "panel.example.com", true, 7)
	if rec := hn.putPanelHTTPS(cookie, panelHTTPSRequest{CertID: id, Port: 443}); rec.Code != http.StatusOK {
		t.Fatalf("turn on = %d %s", rec.Code, rec.Body)
	}
	// 模拟重启：新进程里的服务按保存的设置开启，handler 还是同一个。
	restarted, err := panelhttps.NewService(panelhttps.Config{
		Store: store.NewPanelHTTPS(hn.db), Tx: testPanelHTTPSTx{hn.db}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Listen: func(int) (net.Listener, error) { return net.Listen("tcp", hn.httpsAddr) },
		Taken:  func(context.Context) ([]int, error) { return nil, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restarted.Close(context.Background()) })
	if err := restarted.Start(context.Background(), hn.h); err != nil {
		t.Fatal(err)
	}

	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}} // 自签证书
	base := "https://" + hn.httpsAddr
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
	if code, body, _ := get(apiPath + "/panel-https"); code != http.StatusOK {
		t.Errorf("API over HTTPS with the session = %d %s", code, body)
	}
}
