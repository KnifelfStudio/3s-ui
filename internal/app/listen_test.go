package app

import (
	"bufio"
	"bytes"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/pires/go-proxyproto"
)

// serveRemoteAddr 在 ln 上起一个把 r.RemoteAddr 原样回显的 HTTP 服务，测试结束时关闭。
func serveRemoteAddr(t *testing.T, ln net.Listener) {
	t.Helper()
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, r.RemoteAddr)
		}),
		ReadHeaderTimeout: 2 * time.Second,
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
}

// roundTrip 在原始 TCP 连接上先发 preamble（可为空），再发一个 HTTP 请求，返回响应体。
// 连接被服务端拒绝（没读到响应）时返回 ok=false。
func roundTrip(t *testing.T, addr string, preamble []byte) (body string, ok bool) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))

	if _, err := conn.Write(append(preamble, "GET / HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n"...)); err != nil {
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

func v2Header(t *testing.T, src, dst string) []byte {
	t.Helper()
	s, d := net.TCPAddrFromAddrPort(netip.MustParseAddrPort(src)), net.TCPAddrFromAddrPort(netip.MustParseAddrPort(dst))
	var buf bytes.Buffer
	if _, err := proxyproto.HeaderProxyFromAddrs(2, s, d).WriteTo(&buf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestListenProxyProtocol(t *testing.T) {
	tests := []struct {
		name      string
		enabled   bool
		preamble  func(t *testing.T) []byte
		wantBody  string // 为空且 wantOK 为 true 表示只检查来源不是回环
		wantOK    bool
		wantLocal bool // 期望 RemoteAddr 是本机回环（即没有被替换）
	}{
		{
			name:     "v1 header replaces the remote address",
			enabled:  true,
			preamble: func(*testing.T) []byte { return []byte("PROXY TCP4 203.0.113.7 127.0.0.1 51234 80\r\n") },
			wantBody: "203.0.113.7:51234", wantOK: true,
		},
		{
			name:     "v2 header replaces the remote address",
			enabled:  true,
			preamble: func(t *testing.T) []byte { return v2Header(t, "203.0.113.8:40000", "127.0.0.1:80") },
			wantBody: "203.0.113.8:40000", wantOK: true,
		},
		{
			name:     "v1 header with an IPv6 source",
			enabled:  true,
			preamble: func(*testing.T) []byte { return []byte("PROXY TCP6 2001:db8::1 ::1 51234 80\r\n") },
			wantBody: "[2001:db8::1]:51234", wantOK: true,
		},
		{
			// 开启后没有 PROXY 头的连接必须被拒绝，而不是退回用 RemoteAddr：
			// 否则任何人直连面板端口都能绕过真实 IP 判断。
			name:     "no header is rejected when enabled",
			enabled:  true,
			preamble: func(*testing.T) []byte { return nil },
			wantOK:   false,
		},
		{
			name:     "garbage header is rejected when enabled",
			enabled:  true,
			preamble: func(*testing.T) []byte { return []byte("PROXY NONSENSE\r\n") },
			wantOK:   false,
		},
		{
			name:     "disabled: plain connection uses the socket address",
			enabled:  false,
			preamble: func(*testing.T) []byte { return nil },
			wantOK:   true, wantLocal: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ln, err := listen("127.0.0.1:0", tt.enabled)
			if err != nil {
				t.Fatalf("listen: %v", err)
			}
			serveRemoteAddr(t, ln)

			body, ok := roundTrip(t, ln.Addr().String(), tt.preamble(t))
			if ok != tt.wantOK {
				t.Fatalf("got a successful response = %v (body %q), want %v", ok, body, tt.wantOK)
			}
			if tt.wantBody != "" && body != tt.wantBody {
				t.Errorf("RemoteAddr = %q, want %q", body, tt.wantBody)
			}
			if tt.wantLocal && !strings.HasPrefix(body, "127.0.0.1:") {
				t.Errorf("RemoteAddr = %q, want the loopback socket address", body)
			}
		})
	}
}

func TestListenBadAddress(t *testing.T) {
	if _, err := listen("not-an-address", true); err == nil {
		t.Fatal("listen accepted a bad address")
	}
}
