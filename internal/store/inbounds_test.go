package store

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/inbound"
)

func sampleInbound(name string, port int) inbound.Inbound {
	return inbound.Inbound{
		Name: name, Protocol: inbound.VLESS, Port: port, Enabled: true,
		TLS: inbound.TLS{Mode: inbound.TLSReality, Reality: &inbound.Reality{
			HandshakeServer: "www.microsoft.com", HandshakePort: 443, ShortID: "0123456789abcdef", PrivateKey: "priv", PublicKey: "pub",
		}},
		Transport: inbound.Transport{Type: inbound.TransportGRPC, ServiceName: "svc"},
		// 监听、TLS 调节、伪装各自的列/字段都要能原样读回（store 不规范化，不管组合是否合理）。
		Listener: inbound.Listener{Address: "127.0.0.1", TCPFastOpen: true, MPTCP: true},
		Options: inbound.Options{
			ObfsPassword: "o", ZeroRTT: true, AuthTimeout: 5, UpMbps: 100, DownMbps: 200, IgnoreClientBandwidth: true,
			Masquerade: &inbound.Masquerade{Type: "string", StatusCode: 503, Headers: map[string]string{"X-A": "b"}, Content: "down"},
		},
		CreatedAt: time.Unix(1_700_000_000, 0).UTC(),
	}
}

func TestInboundsRoundTrip(t *testing.T) {
	ctx := context.Background()
	repo := NewInbounds(newTestDB(t))

	want := sampleInbound("main", 23456)
	created, err := repo.Create(ctx, want)
	if err != nil {
		t.Fatal(err)
	}
	if created.ID == 0 {
		t.Fatal("Create did not assign an ID")
	}
	want.ID = created.ID

	got, err := repo.Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Get =\n%+v\nwant\n%+v", got, want)
	}
	if got.Listener != want.Listener {
		t.Errorf("listener = %+v, want %+v", got.Listener, want.Listener)
	}
	if got.TLS.Reality == nil || *got.TLS.Reality != *want.TLS.Reality {
		t.Errorf("reality did not survive the round trip: %+v", got.TLS.Reality)
	}
}

func TestInboundsListOrderAndDisabled(t *testing.T) {
	ctx := context.Background()
	repo := NewInbounds(newTestDB(t))

	if got, err := repo.List(ctx); err != nil || len(got) != 0 {
		t.Fatalf("empty List = %v, %v", got, err)
	}
	for i, name := range []string{"b", "a", "c"} {
		in := sampleInbound(name, 20000+i)
		in.Enabled = name != "a"
		if _, err := repo.Create(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	got, err := repo.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, in := range got {
		names = append(names, in.Name)
	}
	if !reflect.DeepEqual(names, []string{"b", "a", "c"}) {
		t.Errorf("order = %v, want creation order", names)
	}
	if got[1].Enabled {
		t.Error("disabled flag lost")
	}
}

func TestInboundsUpdateKeepsProtocolAndCreatedAt(t *testing.T) {
	ctx := context.Background()
	repo := NewInbounds(newTestDB(t))
	created, _ := repo.Create(ctx, sampleInbound("main", 23456))

	edit := created
	edit.Name, edit.Port, edit.Enabled = "renamed", 24567, false
	edit.Protocol = inbound.Trojan         // 协议不可变
	edit.CreatedAt = time.Unix(1, 0).UTC() // 创建时间不可变
	edit.TLS = inbound.TLS{Mode: inbound.TLSNone}
	if err := repo.Update(ctx, edit); err != nil {
		t.Fatal(err)
	}
	got, _ := repo.Get(ctx, created.ID)
	if got.Name != "renamed" || got.Port != 24567 || got.Enabled || got.TLS.Mode != inbound.TLSNone {
		t.Errorf("update not applied: %+v", got)
	}
	if got.Protocol != inbound.VLESS || !got.CreatedAt.Equal(created.CreatedAt) {
		t.Errorf("protocol/created_at changed: %+v", got)
	}
}

func TestInboundsNotFound(t *testing.T) {
	ctx := context.Background()
	repo := NewInbounds(newTestDB(t))
	if _, err := repo.Get(ctx, 99); !errors.Is(err, inbound.ErrNotFound) {
		t.Errorf("Get = %v", err)
	}
	if err := repo.Update(ctx, inbound.Inbound{ID: 99, Name: "x", Port: 1234}); !errors.Is(err, inbound.ErrNotFound) {
		t.Errorf("Update = %v", err)
	}
	if err := repo.Delete(ctx, 99); !errors.Is(err, inbound.ErrNotFound) {
		t.Errorf("Delete = %v", err)
	}
}

func TestInboundsDelete(t *testing.T) {
	ctx := context.Background()
	repo := NewInbounds(newTestDB(t))
	a, _ := repo.Create(ctx, sampleInbound("a", 20001))
	if err := repo.Delete(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Get(ctx, a.ID); !errors.Is(err, inbound.ErrNotFound) {
		t.Errorf("Get after delete = %v", err)
	}
	// AUTOINCREMENT：id 不复用。
	b, _ := repo.Create(ctx, sampleInbound("b", 20002))
	if b.ID <= a.ID {
		t.Errorf("id %d reused or went backwards after deleting %d", b.ID, a.ID)
	}
}

// 唯一约束是 service 检测冲突之外的最后一道防线。
func TestInboundsUniqueConstraints(t *testing.T) {
	ctx := context.Background()
	repo := NewInbounds(newTestDB(t))
	if _, err := repo.Create(ctx, sampleInbound("a", 20001)); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Create(ctx, sampleInbound("a", 20002)); err == nil {
		t.Error("duplicate name accepted")
	}
	if _, err := repo.Create(ctx, sampleInbound("b", 20001)); err == nil {
		t.Error("duplicate port accepted")
	}
	bad := sampleInbound("c", 20003)
	bad.Protocol = "shadowsocks"
	if _, err := repo.Create(ctx, bad); err == nil {
		t.Error("unknown protocol accepted")
	}
}

// 证书 TLS 的调节项（SNI、ALPN、版本、套件）与监听地址一起存取。
func TestInboundsRoundTripTLSTuning(t *testing.T) {
	ctx := context.Background()
	repo := NewInbounds(newTestDB(t))
	want := inbound.Inbound{
		Name: "t", Protocol: inbound.Trojan, Port: 23457, Enabled: true, NodeAddress: "node.example.com",
		Listener: inbound.Listener{Address: "::1"},
		TLS: inbound.TLS{
			Mode: inbound.TLSCert, CertID: 0, CertificatePath: "/c.pem", KeyPath: "/k.pem",
			ServerName: "front.example.com", ALPN: []string{"h2", "http/1.1"}, MinVersion: "1.2", MaxVersion: "1.3",
			CipherSuites: []string{"TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256"},
		},
		Transport: inbound.Transport{Type: inbound.TransportTCP},
		CreatedAt: time.Unix(1_700_000_000, 0).UTC(),
	}
	created, err := repo.Create(ctx, want)
	if err != nil {
		t.Fatal(err)
	}
	want.ID = created.ID
	got, err := repo.Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Get =\n%+v\nwant\n%+v", got, want)
	}
}
