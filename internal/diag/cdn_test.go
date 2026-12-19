package diag

import (
	"net/netip"
	"slices"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/inbound"
)

func TestCDNFindings(t *testing.T) {
	ws := inbound.Transport{Type: inbound.TransportWS}
	tcp := inbound.Transport{Type: inbound.TransportTCP}
	grpc := inbound.Transport{Type: inbound.TransportGRPC}
	hu := inbound.Transport{Type: inbound.TransportHTTPUpgrade}
	crt := inbound.TLS{Mode: inbound.TLSCert}
	none := inbound.TLS{Mode: inbound.TLSNone}
	reality := inbound.TLS{Mode: inbound.TLSReality}
	for _, tt := range []struct {
		name  string
		proto inbound.Protocol
		port  int
		tls   inbound.TLS
		tr    inbound.Transport
		want  []string
	}{
		{"ws tls on 8443", inbound.VLESS, 8443, crt, ws, []string{"cdn_ok", "cdn_ssl_mode"}},
		{"httpupgrade tls on 8443", inbound.VLESS, 8443, crt, hu, []string{"cdn_ok", "cdn_ssl_mode"}},
		{"httpupgrade random port", inbound.VLESS, 31842, crt, hu, []string{"cdn_port"}},
		{"random port", inbound.VLESS, 31842, crt, ws, []string{"cdn_port"}},
		{"plain ws on 8080", inbound.VMess, 8080, none, ws, []string{"cdn_ok"}},
		{"plain ws on https port", inbound.VMess, 8443, none, ws, []string{"cdn_port"}},
		{"hysteria2", inbound.Hysteria2, 8443, crt, inbound.Transport{}, []string{"cdn_protocol"}},
		{"reality", inbound.VLESS, 8443, reality, tcp, []string{"cdn_reality"}},
		{"grpc", inbound.Trojan, 8443, crt, grpc, []string{"cdn_grpc"}},
		{"bare tcp", inbound.Trojan, 8443, crt, tcp, []string{"cdn_transport"}},
	} {
		got := codes(cdnFindings(inbound.Inbound{Protocol: tt.proto, Port: tt.port, TLS: tt.tls, Transport: tt.tr}))
		if !slices.Equal(got, tt.want) {
			t.Errorf("%s: %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestIsCloudflare(t *testing.T) {
	for ip, want := range map[string]bool{"104.16.1.1": true, "172.67.0.1": true, "2606:4700::1111": true, "8.8.8.8": false, "::ffff:104.16.1.1": true} {
		if got := isCloudflare(netip.MustParseAddr(ip)); got != want {
			t.Errorf("isCloudflare(%s) = %v", ip, got)
		}
	}
}

func codes(fs []Finding) (out []string) {
	for _, f := range fs {
		out = append(out, f.Code)
	}
	return
}
