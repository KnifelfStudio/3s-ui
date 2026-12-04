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
	"errors"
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

// fakeStore 是内存里的 Store；InTx 在副本上运行，fn 成功才提交，与真实事务一样失败即回滚。
type fakeStore struct {
	mu    sync.Mutex
	id    int64
	port  int // 0 表示没设置过
	certs map[int64]Cert
}

func (f *fakeStore) Port(context.Context) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.port == 0 {
		return DefaultPort, nil
	}
	return f.port, nil
}

func (f *fakeStore) SetPort(_ context.Context, port int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.port = port
	return nil
}

func (f *fakeStore) CertID(context.Context) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.id, nil
}

func (f *fakeStore) SetCertID(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.id = id
	return nil
}

func (f *fakeStore) Cert(_ context.Context, id int64) (Cert, bool, error) {
	c, ok := f.certs[id]
	return c, ok, nil
}

func (f *fakeStore) InTx(ctx context.Context, fn func(Store) error) error {
	tx := &fakeStore{id: must(f.CertID(ctx)), port: f.port, certs: f.certs}
	if err := fn(tx); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.id, f.port = tx.id, tx.port
	return nil
}

func must[T any](v T, _ error) T { return v }

// writeCert 像 certmagic 那样写一对自签证书：同目录写临时文件再改名，先私钥后证书。
func writeCert(t *testing.T, crt, key string, serial int64) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: "panel.example.com"}, DNSNames: []string{"panel.example.com"},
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
}

// takenPort 是 Taken 报告的面板自己的端口。
const takenPort = 9527

// busyPort 是被别的程序占着的端口：在它上面监听一律失败。
const busyPort = 8444

// newFixture 准备一张已签发的证书（id 1，序列号 1）、一张没签发的（id 2）与一张文件不存在的（id 3）。
// 端口 DefaultPort 映射到本机一个固定的空闲端口 addr，busyPort 监听失败，其他端口随便一个空闲的。
func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	crt, key := filepath.Join(dir, "a.crt"), filepath.Join(dir, "a.key")
	writeCert(t, crt, key, 1)
	st := &fakeStore{certs: map[int64]Cert{
		1: {Domain: "panel.example.com", Issued: true, CertFile: crt, KeyFile: key},
		2: {Domain: "pending.example.com"},
		3: {Domain: "gone.example.com", Issued: true, CertFile: filepath.Join(dir, "gone.crt"), KeyFile: filepath.Join(dir, "gone.key")},
	}}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	svc, err := NewService(Config{
		Store: st, Tx: st, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Listen: func(port int) (net.Listener, error) {
			switch port {
			case DefaultPort:
				return net.Listen("tcp", addr)
			case busyPort:
				return nil, errors.New("address already in use")
			}
			return net.Listen("tcp", "127.0.0.1:0")
		},
		Taken: func(context.Context) ([]int, error) { return []int{takenPort}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close(context.Background()) })
	return &fixture{store: st, svc: svc, addr: addr, crt: crt, key: key}
}

func (fx *fixture) start(t *testing.T) error {
	t.Helper()
	return fx.svc.Start(context.Background(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "panel "+r.URL.Path)
	}))
}

// served 返回此刻新握手出示的证书序列号；连不上为 -1。
func served(addr string) int64 {
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: time.Second}, "tcp", addr, &tls.Config{InsecureSkipVerify: true}) // 只看出示的是哪张
	if err != nil {
		return -1
	}
	defer conn.Close()
	return conn.ConnectionState().PeerCertificates[0].SerialNumber.Int64()
}

func (fx *fixture) status(t *testing.T) Status {
	t.Helper()
	st, err := fx.svc.Get(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// 启动时按保存的证书在 HTTPS 端口上握手，请求交给同一个 handler；换文件之后新连接拿到新证书，不重启。
func TestServeAndReloadWithoutRestart(t *testing.T) {
	fx := newFixture(t)
	fx.store.id = 1
	if err := fx.start(t); err != nil {
		t.Fatal(err)
	}
	if got := served(fx.addr); got != 1 {
		t.Fatalf("serial = %d, want 1", got)
	}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	resp, err := client.Get("https://" + fx.addr + "/x/y")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "panel /x/y" {
		t.Errorf("body = %q", body)
	}

	writeCert(t, fx.crt, fx.key, 2) // 续签：certmagic 原子替换两个文件
	if got := served(fx.addr); got != 2 {
		t.Errorf("after renewal serial = %d, want 2", got)
	}
	want := Status{Settings: Settings{CertID: 1, Port: DefaultPort}, Domain: "panel.example.com", ActivePort: DefaultPort, State: StateOn}
	if st := fx.status(t); st != want {
		t.Errorf("status = %+v, want %+v", st, want)
	}
	// 最低 TLS 1.2。
	if conn, err := tls.Dial("tcp", fx.addr, &tls.Config{InsecureSkipVerify: true, MaxVersion: tls.VersionTLS11}); err == nil {
		conn.Close()
		t.Error("TLS 1.1 handshake succeeded")
	}
}

// 证书文件读不出（不配对、坏了、被删）时沿用上一份并在状态里报出，文件好了自动恢复。
func TestReloadFailureKeepsPreviousCertificate(t *testing.T) {
	fx := newFixture(t)
	fx.store.id = 1
	if err := fx.start(t); err != nil {
		t.Fatal(err)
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
			if got := served(fx.addr); got != 3 {
				t.Fatalf("serial = %d, want 3", got)
			}
			tc.damage()
			if got := served(fx.addr); got != 3 {
				t.Errorf("with broken files serial = %d, want the previous 3", got)
			}
			if st := fx.status(t); st.State != StateOn || st.Error == "" {
				t.Errorf("status = %+v, want on with the reload error", st)
			}
			writeCert(t, fx.crt, fx.key, 4)
			if got := served(fx.addr); got != 4 {
				t.Errorf("after repair serial = %d, want 4", got)
			}
			if st := fx.status(t); st.Error != "" {
				t.Errorf("status after repair = %+v", st)
			}
		})
	}
}

// 启动时选用的证书不可用、端口被占：不监听（面板只有 HTTP），原因在状态里；没选证书就什么都不做。
func TestStartWithoutHTTPS(t *testing.T) {
	for _, tc := range []struct {
		name  string
		id    int64
		busy  bool
		state State
	}{
		{name: "off", id: 0, state: StateOff},
		{name: "certificate files gone", id: 3, state: StateError},
		{name: "port busy", id: 1, busy: true, state: StateError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newFixture(t)
			fx.store.id = tc.id
			if tc.busy {
				ln, err := net.Listen("tcp", fx.addr)
				if err != nil {
					t.Fatal(err)
				}
				defer ln.Close()
			}
			err := fx.start(t)
			if (err != nil) != (tc.state == StateError) {
				t.Fatalf("Start = %v", err)
			}
			if !tc.busy {
				if got := served(fx.addr); got != -1 {
					t.Errorf("listening (serial %d)", got)
				}
			}
			if st := fx.status(t); st.State != tc.state || (tc.state == StateError) != (st.Error != "") || st.RestartRequired {
				t.Errorf("status = %+v", st)
			}
		})
	}
}

// 保存只落库，不碰监听；重启（Start）之前状态说的还是启动时的设置。
func TestUpdate(t *testing.T) {
	tests := []struct {
		name        string
		running     int64 // 启动时选用的证书
		set         Settings
		wantErr     any // nil、**InputError 或 **ConflictError
		wantRestart bool
	}{
		{name: "turn on", set: Settings{CertID: 1, Port: 8443}, wantRestart: true},
		{name: "same as running", running: 1, set: Settings{CertID: 1, Port: DefaultPort}},
		{name: "running port is not busy for itself", running: 1, set: Settings{CertID: 1, Port: DefaultPort}},
		{name: "change port", running: 1, set: Settings{CertID: 1, Port: 8443}, wantRestart: true},
		{name: "turn off", running: 1, set: Settings{Port: DefaultPort}, wantRestart: true},
		{name: "port does not matter while off", set: Settings{Port: takenPort}},
		{name: "unknown certificate", set: Settings{CertID: 9, Port: DefaultPort}, wantErr: new(*InputError)},
		{name: "certificate not issued", set: Settings{CertID: 2, Port: DefaultPort}, wantErr: new(*InputError)},
		{name: "certificate files unreadable", set: Settings{CertID: 3, Port: DefaultPort}, wantErr: new(*InputError)},
		{name: "negative id", set: Settings{CertID: -1, Port: DefaultPort}, wantErr: new(*InputError)},
		{name: "port zero", set: Settings{CertID: 1}, wantErr: new(*InputError)},
		{name: "port too large", set: Settings{CertID: 1, Port: 65536}, wantErr: new(*InputError)},
		{name: "port taken by the panel", set: Settings{CertID: 1, Port: takenPort}, wantErr: new(*InputError)},
		{name: "port busy", set: Settings{CertID: 1, Port: busyPort}, wantErr: new(*ConflictError)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			fx := newFixture(t)
			fx.store.id = tc.running
			if err := fx.start(t); err != nil {
				t.Fatal(err)
			}
			wantServed := served(fx.addr)
			st, err := fx.svc.Update(ctx, tc.set)
			switch want := tc.wantErr.(type) {
			case nil:
				if err != nil {
					t.Fatalf("Update = %v", err)
				}
				if st.Settings != tc.set || st.RestartRequired != tc.wantRestart || st.ActivePort != DefaultPort {
					t.Errorf("status = %+v", st)
				}
				if got := (Settings{CertID: fx.store.id, Port: must(fx.store.Port(ctx))}); got != tc.set {
					t.Errorf("stored %+v, want %+v", got, tc.set)
				}
			default:
				if !errors.As(err, want) {
					t.Fatalf("Update = %v, want %T", err, want)
				}
				if fx.store.id != tc.running || fx.store.port != 0 {
					t.Errorf("a refused update was stored: id %d port %d", fx.store.id, fx.store.port)
				}
			}
			if got := served(fx.addr); got != wantServed {
				t.Errorf("served serial = %d, want %d as before", got, wantServed)
			}
		})
	}
}

// 面板退出（Close）之后不再监听。
func TestClose(t *testing.T) {
	fx := newFixture(t)
	fx.store.id = 1
	if err := fx.start(t); err != nil {
		t.Fatal(err)
	}
	if err := fx.svc.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := served(fx.addr); got != -1 {
		t.Errorf("serving after Close (serial %d)", got)
	}
}
