package diag

import (
	"context"
	"crypto/x509"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"testing"
)

func TestParseTrace(t *testing.T) {
	if a, ok := parseTrace([]byte("fl=1\nip=203.0.113.7\nts=2\n")); !ok || a != netip.MustParseAddr("203.0.113.7") {
		t.Errorf("parseTrace = %v, %v", a, ok)
	}
	if _, ok := parseTrace([]byte("fl=1\nts=2\n")); ok {
		t.Error("parsed an address out of a trace without ip=")
	}
}

func TestLocalAddrs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ip=203.0.113.7\n")
	}))
	n := HostNet{TraceURL: srv.URL}
	got, complete := n.LocalAddrs(context.Background())
	if !complete || !slices.Contains(got, netip.MustParseAddr("203.0.113.7")) {
		t.Errorf("LocalAddrs = %v, %v", got, complete)
	}
	srv.Close()
	if _, complete := n.LocalAddrs(context.Background()); complete {
		t.Error("complete although the public address could not be looked up")
	}
}

func TestHandshake(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.NotFoundHandler())
	srv.Config.ErrorLog = log.New(io.Discard, "", 0) // 下面故意握手失败一次
	srv.StartTLS()
	defer srv.Close()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	n := HostNet{RootCAs: pool}
	addr := srv.Listener.Addr().String()
	if err := n.Handshake(context.Background(), addr, "example.com"); err != nil {
		t.Errorf("Handshake = %v", err)
	}
	if err := n.Handshake(context.Background(), addr, "wrong.test"); err == nil {
		t.Error("accepted a certificate for another name")
	}
}
