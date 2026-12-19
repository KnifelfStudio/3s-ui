package inbound_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/cert"
	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/store"
)

// txRunner 用真实的 SQLite 事务实现 inbound.TxRunner，apply 由测试替换。
// 用真实存储是为了验证"应用失败则整体回滚"确实回滚了数据库，而不是只测假对象。
type txRunner struct {
	db      *store.DB
	applied int
	applyFn func(context.Context) error // 返回错误模拟 sing-box 拒绝配置
}

func (r *txRunner) InTx(ctx context.Context, fn func(inbound.Store, func(context.Context) error) error) error {
	return r.db.WithTx(ctx, func(q store.Querier) error {
		return fn(store.NewInbounds(q), func(ctx context.Context) error {
			r.applied++
			if r.applyFn != nil {
				return r.applyFn(ctx)
			}
			return nil
		})
	})
}

type fixture struct {
	svc *inbound.Service
	tx  *txRunner
	db  *store.DB
}

func newFixture(t *testing.T, mutate ...func(*inbound.Config)) *fixture {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Init(ctx); err != nil {
		t.Fatal(err)
	}
	tx := &txRunner{db: db}
	cfg := inbound.Config{
		Store:     store.NewInbounds(db),
		Tx:        tx,
		Reserved:  []int{28080},
		PortFree:  func(int) bool { return true },
		CheckFile: func(string) error { return nil },
		Now:       func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 999, time.UTC) },
	}
	for _, m := range mutate {
		m(&cfg)
	}
	svc, err := inbound.NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{svc: svc, tx: tx, db: db}
}

func (f *fixture) count(t *testing.T) int {
	t.Helper()
	all, err := f.svc.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return len(all)
}

func TestCreateWithOnlyAName(t *testing.T) {
	f := newFixture(t)
	got, err := f.svc.Create(context.Background(), inbound.Inbound{Name: "main", Protocol: inbound.VLESS})
	if err != nil {
		t.Fatal(err)
	}
	if got.ID == 0 || !got.Enabled {
		t.Errorf("got %+v, want an enabled inbound with an ID", got)
	}
	if got.Port < 10000 || got.Port > 32767 {
		t.Errorf("auto port = %d, want a high port below the ephemeral range", got.Port)
	}
	if got.TLS.Mode != inbound.TLSReality || got.TLS.Reality.PrivateKey == "" {
		t.Errorf("TLS = %+v, want Reality with generated keys", got.TLS)
	}
	if !got.CreatedAt.Equal(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)) {
		t.Errorf("created_at = %v, want the clock truncated to seconds", got.CreatedAt)
	}
	if f.tx.applied != 1 {
		t.Errorf("apply called %d times, want 1", f.tx.applied)
	}
	stored, err := f.svc.Get(context.Background(), got.ID)
	if err != nil || stored.Name != "main" {
		t.Errorf("Get = %+v, %v", stored, err)
	}
}

func TestCreateIgnoresCallerControlledFields(t *testing.T) {
	f := newFixture(t)
	got, err := f.svc.Create(context.Background(), inbound.Inbound{
		ID: 77, Name: "x", Protocol: inbound.VMess, Port: 23456, Enabled: false, CreatedAt: time.Unix(1, 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.ID == 77 || !got.Enabled || got.CreatedAt.Year() != 2026 {
		t.Errorf("caller-controlled fields leaked through: %+v", got)
	}
}

func TestCreateConflicts(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.Create(ctx, inbound.Inbound{Name: "a", Protocol: inbound.VMess, Port: 23456}); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		in   inbound.Inbound
		want string
	}{
		{"same name", inbound.Inbound{Name: "a", Protocol: inbound.VMess, Port: 23457}, "named"},
		{"same port", inbound.Inbound{Name: "b", Protocol: inbound.VMess, Port: 23456}, "already used"},
		{"panel port", inbound.Inbound{Name: "c", Protocol: inbound.VMess, Port: 28080}, "panel"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := f.tx.applied
			_, err := f.svc.Create(ctx, tt.in)
			var ce *inbound.ConflictError
			if !errors.As(err, &ce) || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want a ConflictError mentioning %q", err, tt.want)
			}
			if f.tx.applied != before {
				t.Error("a rejected create must not reach sing-box")
			}
		})
	}
	if n := f.count(t); n != 1 {
		t.Errorf("%d inbounds stored, want 1", n)
	}
}

// 端口跳跃的转发会截走范围内的 UDP 端口，所以范围不能盖住别人的端口，别人的范围也不能盖住自己的端口。
func TestPortHoppingRangesCannotHijackOtherPorts(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	hy := func(name string, port int, ranges string) inbound.Inbound {
		return inbound.Inbound{Name: name, Protocol: inbound.Hysteria2, Port: port,
			TLS: inbound.TLS{Mode: inbound.TLSCert, CertificatePath: "/c", KeyPath: "/k"}, Options: inbound.Options{PortRange: ranges}}
	}
	if _, err := f.svc.Create(ctx, hy("a", 23456, "30000-31000")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Create(ctx, hy("own", 33000, "33000-33100")); err != nil {
		t.Fatalf("an inbound's own port inside its own range is fine: %v", err)
	}
	// TCP 入站与面板自己的端口不受 UDP 转发影响，范围可以盖住它们。
	if _, err := f.svc.Create(ctx, inbound.Inbound{Name: "tcp", Protocol: inbound.VMess, Port: 35000}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Create(ctx, hy("over-tcp", 24100, "28000-28100,34000-36000")); err != nil {
		t.Fatalf("a range may cover TCP ports and the panel's own (28080): %v", err)
	}
	tests := []struct {
		name string
		in   inbound.Inbound
		want string
	}{
		{"range covers another UDP inbound's port", hy("b", 24000, "23000-23500"), "covers UDP port 23456"},
		{"range overlaps one that covers TCP ports", hy("c", 24001, "35500-35600"), "overlaps"},
		{"range overlaps another range", hy("d", 24002, "40000-40100,30500-30600"), "overlaps"},
		{"UDP port inside another inbound's range", hy("e", 30500, ""), "inside the port hopping range"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := f.svc.Create(ctx, tt.in)
			var ce *inbound.ConflictError
			if !errors.As(err, &ce) || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want a ConflictError mentioning %q", err, tt.want)
			}
		})
	}
}

func TestCreateRejectsInvalidInput(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Create(context.Background(), inbound.Inbound{Name: "t", Protocol: inbound.Trojan})
	var ie *inbound.InputError
	if !errors.As(err, &ie) {
		t.Fatalf("err = %v, want *InputError (trojan needs a certificate)", err)
	}
	if f.tx.applied != 0 {
		t.Error("invalid input reached sing-box")
	}
}

// sing-box 拒绝或没能跑起来时，数据库里不能留下这个入站。
func TestApplyFailureRollsBackEveryWrite(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	kept, err := f.svc.Create(ctx, inbound.Inbound{Name: "kept", Protocol: inbound.VMess, Port: 23456})
	if err != nil {
		t.Fatal(err)
	}
	boom := errors.New("sing-box rejected it")
	f.tx.applyFn = func(context.Context) error { return boom }

	if _, err := f.svc.Create(ctx, inbound.Inbound{Name: "new", Protocol: inbound.VMess, Port: 23457}); !errors.Is(err, boom) {
		t.Errorf("Create err = %v, want the apply error", err)
	}
	edit := kept
	edit.Name = "renamed"
	if _, err := f.svc.Update(ctx, kept.ID, edit); !errors.Is(err, boom) {
		t.Errorf("Update err = %v", err)
	}
	if _, err := f.svc.SetEnabled(ctx, kept.ID, false); !errors.Is(err, boom) {
		t.Errorf("SetEnabled err = %v", err)
	}
	if err := f.svc.Delete(ctx, kept.ID); !errors.Is(err, boom) {
		t.Errorf("Delete err = %v", err)
	}

	f.tx.applyFn = nil
	all, _ := f.svc.List(ctx)
	if len(all) != 1 || all[0].Name != "kept" || !all[0].Enabled {
		t.Errorf("database changed despite failed applies: %+v", all)
	}
}

func TestUpdate(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	created, _ := f.svc.Create(ctx, inbound.Inbound{Name: "main", Protocol: inbound.VLESS, Port: 23456})
	if _, err := f.svc.SetEnabled(ctx, created.ID, false); err != nil {
		t.Fatal(err)
	}

	edit := created
	edit.Name = "renamed"
	edit.Port = 24000
	edit.Protocol = inbound.Trojan // 协议不能改
	edit.Enabled = true            // 启用状态不随 Update 改变
	got, err := f.svc.Update(ctx, created.ID, edit)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "renamed" || got.Port != 24000 {
		t.Errorf("update not applied: %+v", got)
	}
	if got.Protocol != inbound.VLESS || got.Enabled {
		t.Errorf("protocol/enabled changed by Update: %+v", got)
	}
	// 原样交回读到的对象：Reality 密钥保持不变。
	if got.TLS.Reality.PrivateKey != created.TLS.Reality.PrivateKey {
		t.Error("Reality key changed on an unrelated edit")
	}
}

// 节点地址随 Update 整体替换：填上、改掉、清空（回到沿用全局）都生效。
func TestUpdateReplacesNodeAddress(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	created, err := f.svc.Create(ctx, inbound.Inbound{Name: "main", Protocol: inbound.VLESS, Port: 23456, NodeAddress: "a.example.com"})
	if err != nil || created.NodeAddress != "a.example.com" {
		t.Fatalf("create = %+v, %v", created, err)
	}
	for _, want := range []string{"b.example.com", ""} {
		edit := created
		edit.NodeAddress = want
		got, err := f.svc.Update(ctx, created.ID, edit)
		if err != nil || got.NodeAddress != want {
			t.Fatalf("update to %q = %+v, %v", want, got, err)
		}
	}
}

func TestUpdateKeepsPortWhenZeroAndRegeneratesBlankKey(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	created, _ := f.svc.Create(ctx, inbound.Inbound{Name: "main", Protocol: inbound.VLESS, Port: 23456})

	edit := created
	edit.Port = 0
	r := *created.TLS.Reality
	r.PrivateKey = "" // 前端的"重新生成"
	edit.TLS.Reality = &r
	got, err := f.svc.Update(ctx, created.ID, edit)
	if err != nil {
		t.Fatal(err)
	}
	if got.Port != 23456 {
		t.Errorf("port = %d, want the old port kept", got.Port)
	}
	if got.TLS.Reality.PrivateKey == "" || got.TLS.Reality.PrivateKey == created.TLS.Reality.PrivateKey {
		t.Error("blank private key should be regenerated")
	}
}

func TestUpdateConflictsExcludeSelf(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, _ := f.svc.Create(ctx, inbound.Inbound{Name: "a", Protocol: inbound.VMess, Port: 23456})
	b, _ := f.svc.Create(ctx, inbound.Inbound{Name: "b", Protocol: inbound.VMess, Port: 23457})

	// 保持自己的名称和端口不算冲突。
	if _, err := f.svc.Update(ctx, a.ID, a); err != nil {
		t.Errorf("updating an inbound with its own name and port: %v", err)
	}
	clash := b
	clash.Port = 23456
	var ce *inbound.ConflictError
	if _, err := f.svc.Update(ctx, b.ID, clash); !errors.As(err, &ce) {
		t.Errorf("err = %v, want ConflictError", err)
	}
}

func TestNotFound(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.Get(ctx, 9); !errors.Is(err, inbound.ErrNotFound) {
		t.Errorf("Get: %v", err)
	}
	if _, err := f.svc.Update(ctx, 9, inbound.Inbound{Name: "x", Port: 1234}); !errors.Is(err, inbound.ErrNotFound) {
		t.Errorf("Update: %v", err)
	}
	if _, err := f.svc.SetEnabled(ctx, 9, true); !errors.Is(err, inbound.ErrNotFound) {
		t.Errorf("SetEnabled: %v", err)
	}
	if err := f.svc.Delete(ctx, 9); !errors.Is(err, inbound.ErrNotFound) {
		t.Errorf("Delete: %v", err)
	}
	if f.tx.applied != 0 {
		t.Error("operations on a missing inbound reached sing-box")
	}
}

func TestSetEnabledAndDelete(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	created, _ := f.svc.Create(ctx, inbound.Inbound{Name: "a", Protocol: inbound.VMess, Port: 23456})

	got, err := f.svc.SetEnabled(ctx, created.ID, false)
	if err != nil || got.Enabled {
		t.Fatalf("SetEnabled(false) = %+v, %v", got, err)
	}
	// 停用的入站仍占着端口。
	if _, err := f.svc.Create(ctx, inbound.Inbound{Name: "b", Protocol: inbound.VMess, Port: 23456}); err == nil {
		t.Error("a disabled inbound must keep its port reserved")
	}
	if err := f.svc.Delete(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	if f.count(t) != 0 {
		t.Error("inbound still listed after delete")
	}
	// 删除之后端口可以再用。
	if _, err := f.svc.Create(ctx, inbound.Inbound{Name: "b", Protocol: inbound.VMess, Port: 23456}); err != nil {
		t.Errorf("port not released by delete: %v", err)
	}
}

func TestAutoPortAvoidsTakenReservedAndBusyPorts(t *testing.T) {
	// 范围只有 4 个端口：10 是面板的，11 已被入站占用，12 本机忙，只剩 13 可选。
	busy := map[int]bool{12: true}
	f := newFixture(t, func(c *inbound.Config) {
		c.PortRange = [2]int{10, 13}
		c.Reserved = []int{10}
		c.PortFree = func(p int) bool { return !busy[p] }
	})
	ctx := context.Background()
	if _, err := f.svc.Create(ctx, inbound.Inbound{Name: "taken", Protocol: inbound.VMess, Port: 11}); err != nil {
		t.Fatal(err)
	}
	got, err := f.svc.Create(ctx, inbound.Inbound{Name: "auto", Protocol: inbound.VMess})
	if err != nil {
		t.Fatal(err)
	}
	if got.Port != 13 {
		t.Errorf("auto port = %d, want 13 (the only free one)", got.Port)
	}
	// 现在一个都不剩，要报错而不是死循环或返回被占用的端口。
	if _, err := f.svc.Create(ctx, inbound.Inbound{Name: "none-left", Protocol: inbound.VMess}); err == nil {
		t.Error("expected an error when no port is free")
	}
}

// UDP 入站自动选端口时要避开别人的端口跳跃范围；TCP 入站不受转发影响，可以落在范围里。
func TestAutoPortAvoidsHoppingRangesForUDP(t *testing.T) {
	f := newFixture(t, func(c *inbound.Config) {
		c.PortRange = [2]int{10, 13}
		c.Reserved = nil
	})
	ctx := context.Background()
	hy := inbound.Inbound{Name: "hy", Protocol: inbound.Hysteria2, Port: 9,
		TLS: inbound.TLS{Mode: inbound.TLSCert, CertificatePath: "/c", KeyPath: "/k"}, Options: inbound.Options{PortRange: "10-12"}}
	if _, err := f.svc.Create(ctx, hy); err != nil {
		t.Fatal(err)
	}
	for range 20 { // 随机挑选：多试几次，只有 13 不在范围里
		got, err := f.svc.Create(ctx, inbound.Inbound{Name: "tuic", Protocol: inbound.TUIC,
			TLS: inbound.TLS{Mode: inbound.TLSCert, CertificatePath: "/c", KeyPath: "/k"}})
		if err != nil {
			t.Fatal(err)
		}
		if got.Port != 13 {
			t.Fatalf("auto port = %d, want 13 (10-12 is another inbound's hopping range)", got.Port)
		}
		if err := f.svc.Delete(ctx, got.ID); err != nil {
			t.Fatal(err)
		}
	}
}

// Naive 带 QUIC，同样监听 UDP：别人的端口跳跃范围不能盖住它的端口。
func TestNaivePortInsideHoppingRangeIsRejected(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tls := inbound.TLS{Mode: inbound.TLSCert, CertificatePath: "/c", KeyPath: "/k"}
	if _, err := f.svc.Create(ctx, inbound.Inbound{Name: "hy", Protocol: inbound.Hysteria2, Port: 23456, TLS: tls, Options: inbound.Options{PortRange: "30000-31000"}}); err != nil {
		t.Fatal(err)
	}
	_, err := f.svc.Create(ctx, inbound.Inbound{Name: "naive", Protocol: inbound.Naive, Port: 30500, TLS: tls})
	var ce *inbound.ConflictError
	if !errors.As(err, &ce) || !strings.Contains(err.Error(), "inside the port hopping range") {
		t.Fatalf("err = %v, want a ConflictError about the hopping range", err)
	}
}

func TestNewServiceRequiresDependencies(t *testing.T) {
	if _, err := inbound.NewService(inbound.Config{}); err == nil {
		t.Error("NewService accepted an empty config")
	}
}

// 证书和私钥文件必须在创建/编辑时就是可读的：否则（尤其是没装核心、没有 sing-box check 兜底时）
// 一个写错的路径会存进库里，之后让每一次应用配置都失败。
func TestCertificateFilesMustBeReadable(t *testing.T) {
	dir := t.TempDir()
	cert, key := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	for _, p := range []string{cert, key} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	missing := filepath.Join(dir, "nope.pem")

	f := newFixture(t, func(c *inbound.Config) { c.CheckFile = nil }) // 用默认的真实检查
	ctx := context.Background()
	mk := func(name, c, k string) inbound.Inbound {
		return inbound.Inbound{Name: name, Protocol: inbound.Trojan, Port: 23456 + len(name),
			TLS: inbound.TLS{Mode: inbound.TLSCert, CertificatePath: c, KeyPath: k}}
	}

	tests := []struct {
		name    string
		in      inbound.Inbound
		wantErr string
	}{
		{"ok", mk("ok", cert, key), ""},
		{"missing certificate", mk("c", missing, key), "certificate"},
		{"missing key", mk("kk", cert, missing), "key"},
		{"a directory is not a file", mk("dir", dir, key), "certificate"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := f.tx.applied
			_, err := f.svc.Create(ctx, tt.in)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("Create: %v", err)
				}
				return
			}
			var ie *inbound.InputError
			if !errors.As(err, &ie) || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want an InputError mentioning %q", err, tt.wantErr)
			}
			if f.tx.applied != before {
				t.Error("a rejected create must not reach sing-box")
			}
		})
	}

	// 编辑同样检查；而停用、删除不检查——文件丢了的入站必须还能被停用或删除，否则没法收拾。
	ok, err := f.svc.Get(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	broken := ok
	broken.TLS.CertificatePath = missing
	if _, err := f.svc.Update(ctx, ok.ID, broken); err == nil {
		t.Error("Update accepted a missing certificate file")
	}
	if err := os.Remove(cert); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SetEnabled(ctx, ok.ID, false); err != nil {
		t.Errorf("disabling an inbound whose certificate vanished: %v", err)
	}
	if err := f.svc.Delete(ctx, ok.ID); err != nil {
		t.Errorf("deleting an inbound whose certificate vanished: %v", err)
	}
}

// 绑定面板证书：只允许已签发的（没有文件的证书写进配置会让 sing-box 起不来，整个写入随 Apply 回滚），
// 文件同样要现在可读；停用与删除照旧不查。
func TestPanelCertificateMustBeIssued(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	crt, key := filepath.Join(dir, "a.crt"), filepath.Join(dir, "a.key")
	for _, p := range []string{crt, key} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f := newFixture(t, func(c *inbound.Config) { c.CheckFile = nil }) // 用默认的真实检查
	certs := store.NewCerts(f.db)
	add := func(c cert.Cert) int64 {
		t.Helper()
		c.Challenge, c.CreatedAt = cert.ChallengeHTTP01, time.Unix(1, 0)
		created, err := certs.Create(ctx, c)
		if err != nil {
			t.Fatal(err)
		}
		return created.ID
	}
	issued := add(cert.Cert{Domain: "a.example.com", Status: cert.StatusIssued, CertFile: crt, KeyFile: key})
	pending := add(cert.Cert{Domain: "b.example.com", Status: cert.StatusPending})
	failed := add(cert.Cert{Domain: "c.example.com", Status: cert.StatusFailed})
	gone := add(cert.Cert{Domain: "d.example.com", Status: cert.StatusIssued, CertFile: filepath.Join(dir, "gone.crt"), KeyFile: key})

	mk := func(name string, id int64) inbound.Inbound {
		return inbound.Inbound{Name: name, Protocol: inbound.Trojan, Port: 20000 + len(name), TLS: inbound.TLS{Mode: inbound.TLSCert, CertID: id}}
	}
	tests := []struct {
		name    string
		id      int64
		wantErr string
	}{
		{"issued", issued, ""},
		{"missing record", 999, "does not exist"},
		{"pending", pending, "not been issued"},
		{"failed", failed, "not been issued"},
		{"issued but the file is gone", gone, "not usable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := f.tx.applied
			got, err := f.svc.Create(ctx, mk(tt.name, tt.id))
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("Create: %v", err)
				}
				// 只存引用，不存路径：续签或换 CA 后的路径由 Builder 每次查出。
				if got.TLS.CertID != tt.id || got.TLS.CertificatePath != "" || got.TLS.KeyPath != "" {
					t.Errorf("TLS = %+v", got.TLS)
				}
				return
			}
			var ie *inbound.InputError
			if !errors.As(err, &ie) || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want an InputError mentioning %q", err, tt.wantErr)
			}
			if f.tx.applied != before {
				t.Error("a rejected create must not reach sing-box")
			}
		})
	}

	// 证书事后失效（这里改回 pending）：编辑被拒，停用与删除照常。
	in, err := f.svc.Get(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := certs.UpdateState(ctx, cert.Cert{ID: issued, Status: cert.StatusPending}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Update(ctx, in.ID, in); err == nil {
		t.Error("Update accepted a certificate that is no longer issued")
	}
	if _, err := f.svc.SetEnabled(ctx, in.ID, false); err != nil {
		t.Errorf("disabling: %v", err)
	}
	if err := f.svc.Delete(ctx, in.ID); err != nil {
		t.Errorf("deleting: %v", err)
	}
}

// 改了面板端口、还没重启时，新端口不在启动时的 Reserved 里，但入站同样不能占它：否则重启后面板起不来。
// PendingPorts 每次写入前现查，手动指定、改端口与自动分配都要避开它。
func TestPendingPanelPortIsReserved(t *testing.T) {
	pending := []int{}
	f := newFixture(t, func(c *inbound.Config) {
		c.PortRange = [2]int{10, 11}
		c.PendingPorts = func(context.Context) ([]int, error) { return pending, nil }
	})
	ctx := context.Background()
	other, err := f.svc.Create(ctx, inbound.Inbound{Name: "other", Protocol: inbound.VMess, Port: 23456})
	if err != nil {
		t.Fatal(err)
	}
	pending = []int{29090, 10} // 管理员刚把面板端口改成了它们（这里给两个，顺便测自动分配）

	_, err = f.svc.Create(ctx, inbound.Inbound{Name: "a", Protocol: inbound.VMess, Port: 29090})
	var ce *inbound.ConflictError
	if !errors.As(err, &ce) || !strings.Contains(err.Error(), "panel") {
		t.Fatalf("create on the pending panel port: err = %v, want a ConflictError mentioning the panel", err)
	}
	other.Port = 29090
	if _, err := f.svc.Update(ctx, other.ID, other); !errors.As(err, &ce) {
		t.Fatalf("move onto the pending panel port: err = %v, want a ConflictError", err)
	}
	got, err := f.svc.Create(ctx, inbound.Inbound{Name: "auto", Protocol: inbound.VMess})
	if err != nil {
		t.Fatal(err)
	}
	if got.Port != 11 {
		t.Errorf("auto port = %d, want 11 (10 is the pending panel port)", got.Port)
	}
}

func TestPendingPortsErrorStopsTheWrite(t *testing.T) {
	boom := errors.New("settings unreadable")
	f := newFixture(t, func(c *inbound.Config) {
		c.PendingPorts = func(context.Context) ([]int, error) { return nil, boom }
	})
	if _, err := f.svc.Create(context.Background(), inbound.Inbound{Name: "a", Protocol: inbound.VMess, Port: 23456}); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want it to wrap %v", err, boom)
	}
	if f.tx.applied != 0 {
		t.Error("nothing may reach sing-box when the reserved ports are unknown")
	}
}
