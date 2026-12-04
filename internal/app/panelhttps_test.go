package app

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/knifelf/3s-ui/internal/cert"
	"github.com/knifelf/3s-ui/internal/store"
)

// 面板在前置代理之后、要求 PROXY protocol 时，HTTPS 监听先剥 PROXY 头再握手，RemoteAddr 是头里的来源；没带头的连接被拒绝。
func TestPanelHTTPSBehindProxyProtocol(t *testing.T) {
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, proxy := range []bool{true, false} {
		t.Run(fmt.Sprintf("proxy_protocol=%v", proxy), func(t *testing.T) {
			db, _, _ := testStack(t, log)
			dir := t.TempDir()
			crt, key := filepath.Join(dir, "p.crt"), filepath.Join(dir, "p.key")
			writeCert(t, crt, key, 5)
			c, err := store.NewCerts(db).Create(ctx, cert.Cert{Domain: "a.example.com", Challenge: cert.ChallengeDNS01, Status: cert.StatusIssued, CertFile: crt, KeyFile: key, CreatedAt: time.Unix(1, 0)})
			if err != nil {
				t.Fatal(err)
			}
			if err := store.NewPanelHTTPS(db).SetCertID(ctx, c.ID); err != nil {
				t.Fatal(err)
			}
			port := freeTCPPort(t)
			if err := store.NewPanelHTTPS(db).SetPort(ctx, port); err != nil {
				t.Fatal(err)
			}
			svc, err := newPanelHTTPS(db, "127.0.0.1", proxy, log)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = svc.Close(context.Background()) })
			if err := svc.Start(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, r.RemoteAddr) })); err != nil {
				t.Fatal(err)
			}
			addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))

			body, ok := tlsRoundTrip(t, addr, []byte("PROXY TCP4 203.0.113.7 127.0.0.1 51234 443\r\n"))
			if proxy && (!ok || body != "203.0.113.7:51234") {
				t.Errorf("with a PROXY header: %q %v, want the header's source", body, ok)
			}
			if !proxy && ok {
				t.Errorf("a PROXY header was accepted with the setting off: %q", body)
			}
			body, ok = tlsRoundTrip(t, addr, nil)
			if proxy && ok {
				t.Errorf("a connection without a PROXY header was served: %q", body)
			}
			if !proxy && (!ok || !strings.HasPrefix(body, "127.0.0.1:")) {
				t.Errorf("without PROXY protocol: %q %v", body, ok)
			}
		})
	}
}

// tlsRoundTrip 在原始 TCP 连接上先发 preamble（可为空），再做 TLS 握手并发一个 HTTP 请求，返回响应体；握手或请求失败时 ok=false。
func tlsRoundTrip(t *testing.T, addr string, preamble []byte) (body string, ok bool) {
	t.Helper()
	raw, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer raw.Close()
	_ = raw.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := raw.Write(preamble); err != nil {
		return "", false
	}
	conn := tls.Client(raw, &tls.Config{InsecureSkipVerify: true}) // 自签证书，只看链路
	if err := conn.Handshake(); err != nil {
		return "", false
	}
	if _, err := io.WriteString(conn, "GET / HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n"); err != nil {
		return "", false
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b), resp.StatusCode == http.StatusOK
}
