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

	"github.com/KnifelfStudio/cantabox/internal/cert"
	"github.com/KnifelfStudio/cantabox/internal/settings"
	"github.com/KnifelfStudio/cantabox/internal/store"
)

// 面板在前置代理之后、要求 PROXY protocol 时，面板端口上不论明文还是 TLS，都先剥 PROXY 头再嗅探与握手，
// RemoteAddr 是头里的来源；没带头的连接被拒绝。
func TestPanelPortBehindProxyProtocol(t *testing.T) {
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, proxy := range []bool{true, false} {
		t.Run(fmt.Sprintf("proxy_protocol=%v", proxy), func(t *testing.T) {
			db, kv, _ := testStack(t, log)
			dir := t.TempDir()
			crt, key := filepath.Join(dir, "p.crt"), filepath.Join(dir, "p.key")
			writeCert(t, crt, key, 5)
			if _, err := store.NewCerts(db).Create(ctx, cert.Cert{Domain: "a.example.com", Challenge: cert.ChallengeDNS01, Status: cert.StatusIssued, CertFile: crt, KeyFile: key, CreatedAt: time.Unix(1, 0)}); err != nil {
				t.Fatal(err)
			}
			if err := kv.Set(ctx, settings.KeyDomain, "a.example.com"); err != nil {
				t.Fatal(err)
			}
			svc, err := newPanelHTTPS(db, log)
			if err != nil {
				t.Fatal(err)
			}
			port := freeTCPPort(t)
			addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
			ln, err := listen(addr, proxy)
			if err != nil {
				t.Fatal(err)
			}
			srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, r.RemoteAddr) })}
			go func() { _ = srv.Serve(svc.Listener(ln)) }()
			t.Cleanup(func() { _ = srv.Close() })

			for _, secure := range []bool{true, false} {
				body, ok := panelRoundTrip(t, addr, []byte("PROXY TCP4 203.0.113.7 127.0.0.1 51234 443\r\n"), secure)
				if proxy && (!ok || body != "203.0.113.7:51234") {
					t.Errorf("tls=%v with a PROXY header: %q %v, want the header's source", secure, body, ok)
				}
				if !proxy && ok {
					t.Errorf("tls=%v: a PROXY header was accepted with the setting off: %q", secure, body)
				}
				body, ok = panelRoundTrip(t, addr, nil, secure)
				if proxy && ok {
					t.Errorf("tls=%v: a connection without a PROXY header was served: %q", secure, body)
				}
				if !proxy && (!ok || !strings.HasPrefix(body, "127.0.0.1:")) {
					t.Errorf("tls=%v without PROXY protocol: %q %v", secure, body, ok)
				}
			}
		})
	}
}

// roundTrip 在原始 TCP 连接上先发 preamble（可为空），再（secure 时先做 TLS 握手）发一个 HTTP 请求，返回响应体；握手或请求失败时 ok=false。
func panelRoundTrip(t *testing.T, addr string, preamble []byte, secure bool) (body string, ok bool) {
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
	conn := net.Conn(raw)
	if secure {
		tc := tls.Client(raw, &tls.Config{InsecureSkipVerify: true, ServerName: "a.example.com"}) // 自签证书，只看链路
		if err := tc.Handshake(); err != nil {
			return "", false
		}
		conn = tc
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
