package route_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/route"
	"github.com/KnifelfStudio/cantabox/internal/secret"
	"github.com/KnifelfStudio/cantabox/internal/store"
)

// testBox 是测试用的主密钥（与 app 里的 secret.key 是同一种 Box）。
func testBox(t *testing.T) *secret.Box {
	t.Helper()
	box, err := secret.New([]byte(strings.Repeat("k", secret.KeySize)))
	if err != nil {
		t.Fatal(err)
	}
	return box
}

// txRunner 用真实的 SQLite 事务实现 route.TxRunner，apply 由测试替换：验证"应用失败则整体回滚"确实回滚了数据库。
type txRunner struct {
	db       *store.DB
	applied  int
	applyErr error // 非空模拟 sing-box 拒绝配置
}

func (r *txRunner) InTx(ctx context.Context, fn func(route.Store, func(context.Context) error) error) error {
	return r.db.WithTx(ctx, func(q store.Querier) error {
		return fn(store.NewOutbounds(q), func(context.Context) error {
			r.applied++
			return r.applyErr
		})
	})
}

func newService(t *testing.T) (*route.Service, *txRunner) {
	t.Helper()
	return newServiceWith(t, nil)
}

// newServiceWith 同 newService，warp 是一键注册用的注册客户端（测试里是假的）。
func newServiceWith(t *testing.T, warp route.WarpRegistrar) (*route.Service, *txRunner) {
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
	svc, err := route.NewService(route.Config{Store: store.NewOutbounds(db), Tx: tx, Secrets: testBox(t), Warp: warp,
		Now: func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 999, time.UTC) }})
	if err != nil {
		t.Fatal(err)
	}
	return svc, tx
}

func mustCreate(t *testing.T, svc *route.Service, o route.Outbound) route.Outbound {
	t.Helper()
	created, err := svc.Create(context.Background(), o)
	if err != nil {
		t.Fatalf("create %s: %v", o.Tag, err)
	}
	return created
}

func proxy(tag, detour string) route.Outbound {
	return route.Outbound{Tag: tag, Type: route.SOCKS, Options: route.Options{Server: "a.com", Port: 1080, Detour: detour}}
}

func tags(t *testing.T, svc *route.Service) string {
	t.Helper()
	all, err := svc.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, o := range all {
		out = append(out, o.Tag)
	}
	return strings.Join(out, ",")
}

func TestServiceCRUD(t *testing.T) {
	ctx := context.Background()
	svc, tx := newService(t)
	up := mustCreate(t, svc, proxy("up", ""))
	if up.ID == 0 || !up.CreatedAt.Equal(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)) || tx.applied != 1 {
		t.Errorf("created = %+v, applied %d", up, tx.applied)
	}
	chain := mustCreate(t, svc, proxy("chain", "up"))
	g := mustCreate(t, svc, route.Outbound{Tag: "g", Type: route.URLTest, Options: route.Options{Members: []string{"chain", "direct"}}})
	if got, err := svc.Get(ctx, g.ID); err != nil || got.Options.Interval != 180 {
		t.Errorf("get = %+v, %v", got, err)
	}

	// 改类型可以：引用按 tag，类型无关。
	chain.Type, chain.Options = route.HTTP, route.Options{Server: "b.com", Port: 8080, Detour: "up"}
	updated, err := svc.Update(ctx, chain.ID, chain)
	if err != nil || updated.Type != route.HTTP || !updated.CreatedAt.Equal(chain.CreatedAt) {
		t.Fatalf("update = %+v, %v", updated, err)
	}

	var conflict *route.ConflictError
	if _, err := svc.Create(ctx, proxy("up", "")); !errors.As(err, &conflict) {
		t.Errorf("duplicate tag = %v, want ConflictError", err)
	}
	// 被 detour 与分组成员引用的出站删不掉，信息里列出全部引用者。
	err = svc.Delete(ctx, up.ID)
	if !errors.As(err, &conflict) || !strings.Contains(err.Error(), `outbound "chain" (detour)`) {
		t.Errorf("delete referenced = %v", err)
	}
	err = svc.Delete(ctx, chain.ID)
	if !errors.As(err, &conflict) || !strings.Contains(err.Error(), `group "g" (member)`) {
		t.Errorf("delete member = %v", err)
	}
	// 被引用的出站也不能改 tag；没人引用的可以。
	up.Tag = "renamed"
	if _, err := svc.Update(ctx, up.ID, up); !errors.As(err, &conflict) {
		t.Errorf("rename referenced = %v", err)
	}
	g.Tag = "auto"
	if _, err := svc.Update(ctx, g.ID, g); err != nil {
		t.Errorf("rename unreferenced = %v", err)
	}
	// 编辑造成环被拒绝：up 以 chain 为前置，而 chain 以 up 为前置。
	up.Tag, up.Options.Detour = "up", "chain"
	var in *route.InputError
	if _, err := svc.Update(ctx, up.ID, up); !errors.As(err, &in) || !strings.Contains(err.Error(), "loop") {
		t.Errorf("update into a loop = %v", err)
	}

	for _, id := range []int64{g.ID, chain.ID, up.ID} {
		if err := svc.Delete(ctx, id); err != nil {
			t.Fatalf("delete %d: %v", id, err)
		}
	}
	if got := tags(t, svc); got != "" {
		t.Errorf("left after deletes: %q", got)
	}
	for name, err := range map[string]error{
		"get":    func() error { _, err := svc.Get(ctx, 99); return err }(),
		"update": func() error { _, err := svc.Update(ctx, 99, proxy("x", "")); return err }(),
		"delete": svc.Delete(ctx, 99),
	} {
		if !errors.Is(err, route.ErrNotFound) {
			t.Errorf("%s missing = %v, want ErrNotFound", name, err)
		}
	}
}

// sing-box 拒绝（或起不来）时，写入随事务回滚。
func TestServiceRollsBackWhenApplyFails(t *testing.T) {
	ctx := context.Background()
	svc, tx := newService(t)
	up := mustCreate(t, svc, proxy("up", ""))
	tx.applyErr = errors.New("rejected")

	if _, err := svc.Create(ctx, proxy("new", "")); err == nil {
		t.Error("create succeeded")
	}
	changed := up
	changed.Options.Port = 9
	if _, err := svc.Update(ctx, up.ID, changed); err == nil {
		t.Error("update succeeded")
	}
	if err := svc.Delete(ctx, up.ID); err == nil {
		t.Error("delete succeeded")
	}
	got, err := svc.Get(ctx, up.ID)
	if err != nil || got.Options.Port != 1080 || tags(t, svc) != "up" {
		t.Errorf("after failed writes: %+v, %v, tags %q", got, err, tags(t, svc))
	}
}
