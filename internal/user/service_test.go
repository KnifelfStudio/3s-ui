package user_test

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/route"
	"github.com/KnifelfStudio/cantabox/internal/store"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

// txRunner 用真实的 store 事务，apply 换成可控的替身：记录调用次数，并可注入失败来验证回滚。
type txRunner struct {
	db       *store.DB
	applies  int
	applyErr error
}

func (r *txRunner) InTx(ctx context.Context, fn func(user.Tx, func(context.Context) error) error) error {
	return r.db.WithTx(ctx, func(q store.Querier) error {
		return fn(user.Tx{Users: store.NewUsers(q), Inbounds: store.NewInbounds(q), Usage: store.NewUsage(q)}, func(context.Context) error {
			r.applies++
			return r.applyErr
		})
	})
}

type fixture struct {
	svc      *user.Service
	tx       *txRunner
	db       *store.DB
	users    *store.Users
	now      time.Time                  // 服务看到的"现在"，测试里可以拨动
	inbounds map[inbound.Protocol]int64 // 每种协议一个入站
	changes  []user.SuspensionChange    // Enforce 报给告警的暂停变化
}

func newFixture(t *testing.T) *fixture {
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
	f := &fixture{tx: &txRunner{db: db}, db: db, users: store.NewUsers(db), inbounds: map[inbound.Protocol]int64{}, now: time.Unix(1_750_000_000, 0)}
	for i, p := range inbound.Protocols() {
		in, err := store.NewInbounds(db).Create(ctx, inbound.Inbound{
			Name: string(p), Protocol: p, Port: 20000 + i, Enabled: true,
			TLS: inbound.TLS{Mode: inbound.TLSNone}, CreatedAt: time.Unix(1_700_000_000, 0),
		})
		if err != nil {
			t.Fatal(err)
		}
		f.inbounds[p] = in.ID
	}
	f.svc, err = user.NewService(user.Config{
		Store: f.users, Usage: store.NewUsage(db), Tx: f.tx, Loc: time.UTC, Now: func() time.Time { return f.now },
		OnSuspend: func(c []user.SuspensionChange) { f.changes = append(f.changes, c...) },
	})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) ids(ps ...inbound.Protocol) []int64 {
	var out []int64
	for _, p := range ps {
		out = append(out, f.inbounds[p])
	}
	return out
}

func TestNewServiceValidatesConfig(t *testing.T) {
	if _, err := user.NewService(user.Config{}); err == nil {
		t.Error("NewService accepted an empty Config")
	}
}

func TestCreateGeneratesCredentialsPerProtocol(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	exp := time.Unix(1_800_000_000, 123).UTC()
	u, err := f.svc.Create(ctx, user.Input{
		Name: "  alice  ", QuotaBytes: 10 << 30, ExpiresAt: &exp, ResetDay: 1,
		InboundIDs: f.ids(inbound.Protocols()...),
	})
	if err != nil {
		t.Fatal(err)
	}
	if u.Name != "alice" || !u.Enabled || u.SubToken == "" || u.QuotaBytes != 10<<30 || u.ResetDay != 1 {
		t.Errorf("created = %+v", u)
	}
	if u.ExpiresAt == nil || u.ExpiresAt.Nanosecond() != 0 {
		t.Errorf("ExpiresAt = %v, want truncated to seconds", u.ExpiresAt)
	}
	if f.tx.applies != 1 {
		t.Errorf("applies = %d, want 1", f.tx.applies)
	}

	// 返回值与再读出来的一致，每个入站都有一份符合协议形状的凭据。
	got, err := f.svc.Get(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, u) {
		t.Errorf("Get =\n%+v\nwant\n%+v", got, u)
	}
	bindings, err := f.users.ActiveBindings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(bindings) != len(inbound.Protocols()) {
		t.Fatalf("bindings = %d, want one per protocol", len(bindings))
	}
	byInbound := map[int64]user.Binding{}
	for _, b := range bindings {
		byInbound[b.InboundID] = b
	}
	for _, p := range inbound.Protocols() {
		want, err := user.NewCredential(p)
		if err != nil {
			t.Fatal(err)
		}
		b := byInbound[f.inbounds[p]]
		if (b.UUID != "") != (want.UUID != "") || (b.Password != "") != (want.Password != "") {
			t.Errorf("%s credential = %+v, want the same shape as %+v", p, b.Credential, want)
		}
	}
}

func TestCreateWithoutInbounds(t *testing.T) {
	f := newFixture(t)
	u, err := f.svc.Create(context.Background(), user.Input{Name: "solo"})
	if err != nil {
		t.Fatal(err)
	}
	if u.InboundIDs == nil || len(u.InboundIDs) != 0 {
		t.Errorf("InboundIDs = %#v, want empty non-nil", u.InboundIDs)
	}
}

func TestCreateValidation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.Create(ctx, user.Input{Name: "dup"}); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		in   user.Input
		want string // "conflict" 或 InputError 的片段
	}{
		{"empty name", user.Input{Name: "  "}, "name"},
		{"long name", user.Input{Name: strings.Repeat("长", 65)}, "name"},
		// 名称是 sing-box 里的用户名，流量计数器用 ">>>" 分段、连接日志用 "[名称]" 包着，见 normalize。
		{"stats separator in name", user.Input{Name: "a>>>b"}, "name"},
		{"colon in name breaks Naive basic auth", user.Input{Name: "a:b"}, "name"},
		{"log bracket in name", user.Input{Name: "a]b"}, "name"},
		{"control character in name", user.Input{Name: "a\tb"}, "name"},
		{"negative quota", user.Input{Name: "x", QuotaBytes: -1}, "quota"},
		{"reset day too big", user.Input{Name: "x", ResetDay: 32}, "reset day"},
		{"negative reset day", user.Input{Name: "x", ResetDay: -1}, "reset day"},
		{"unknown inbound", user.Input{Name: "x", InboundIDs: []int64{9999}}, "inbound 9999"},
		{"duplicate name", user.Input{Name: " dup "}, "conflict"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			before := f.tx.applies
			_, err := f.svc.Create(ctx, tc.in)
			var ie *user.InputError
			var ce *user.ConflictError
			switch {
			case tc.want == "conflict":
				if !errors.As(err, &ce) {
					t.Fatalf("err = %v, want *ConflictError", err)
				}
			case !errors.As(err, &ie) || !strings.Contains(ie.Msg, tc.want):
				t.Fatalf("err = %v, want *InputError mentioning %q", err, tc.want)
			}
			if f.tx.applies != before {
				t.Error("a rejected request still applied the config")
			}
		})
	}
	// 空格、单个 ">"、"[" 都可以。
	if _, err := f.svc.Create(ctx, user.Input{Name: "张 三 > [1"}); err != nil {
		t.Errorf("name with spaces and brackets: %v", err)
	}
	// 64 个字（不是字节）刚好合法。
	if _, err := f.svc.Create(ctx, user.Input{Name: strings.Repeat("长", 64)}); err != nil {
		t.Errorf("64-rune name: %v", err)
	}
}

func TestCreateDeduplicatesInbounds(t *testing.T) {
	f := newFixture(t)
	id := f.inbounds[inbound.VLESS]
	u, err := f.svc.Create(context.Background(), user.Input{Name: "a", InboundIDs: []int64{id, id}})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(u.InboundIDs, []int64{id}) {
		t.Errorf("InboundIDs = %v, want [%d]", u.InboundIDs, id)
	}
}

// 应用失败（sing-box 拒绝或起不来）时整个写入回滚：库里不留用户，也不留凭据。
func TestApplyFailureRollsBack(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	boom := errors.New("sing-box says no")
	f.tx.applyErr = boom

	if _, err := f.svc.Create(ctx, user.Input{Name: "a", InboundIDs: f.ids(inbound.VLESS)}); !errors.Is(err, boom) {
		t.Fatalf("Create = %v, want the apply error", err)
	}
	if all, _ := f.svc.List(ctx); len(all) != 0 {
		t.Fatalf("a failed Create left %v behind", all)
	}

	f.tx.applyErr = nil
	u, err := f.svc.Create(ctx, user.Input{Name: "a", InboundIDs: f.ids(inbound.VLESS)})
	if err != nil {
		t.Fatal(err)
	}
	before, _ := f.users.ActiveBindings(ctx)

	f.tx.applyErr = boom
	if _, err := f.svc.Update(ctx, u.ID, user.Input{Name: "renamed", InboundIDs: f.ids(inbound.Trojan)}); !errors.Is(err, boom) {
		t.Fatalf("Update = %v", err)
	}
	if _, err := f.svc.SetEnabled(ctx, u.ID, false); !errors.Is(err, boom) {
		t.Fatalf("SetEnabled = %v", err)
	}
	if err := f.svc.Delete(ctx, u.ID); !errors.Is(err, boom) {
		t.Fatalf("Delete = %v", err)
	}
	f.tx.applyErr = nil
	got, err := f.svc.Get(ctx, u.ID)
	if err != nil || !reflect.DeepEqual(got, u) {
		t.Errorf("after failed writes user = %+v, %v; want unchanged %+v", got, err, u)
	}
	if after, _ := f.users.ActiveBindings(ctx); !reflect.DeepEqual(after, before) {
		t.Errorf("bindings changed: %v -> %v", before, after)
	}
}

func TestUpdateKeepsExistingCredentials(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u, err := f.svc.Create(ctx, user.Input{Name: "a", InboundIDs: f.ids(inbound.VLESS, inbound.Trojan)})
	if err != nil {
		t.Fatal(err)
	}
	before := bindingsByInbound(t, f)

	// 保留 VLESS、去掉 Trojan、新增 TUIC，同时改名和配额。
	exp := time.Unix(1_900_000_000, 0).UTC()
	got, err := f.svc.Update(ctx, u.ID, user.Input{
		Name: "b", QuotaBytes: 1, ExpiresAt: &exp, ResetDay: 31,
		InboundIDs: f.ids(inbound.TUIC, inbound.VLESS),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "b" || got.QuotaBytes != 1 || got.ResetDay != 31 || !got.Enabled || got.SubToken != u.SubToken || !got.CreatedAt.Equal(u.CreatedAt) {
		t.Errorf("updated = %+v", got)
	}
	after := bindingsByInbound(t, f)
	vless := f.inbounds[inbound.VLESS]
	if after[vless] != before[vless] {
		t.Errorf("a kept binding's credential changed: %+v -> %+v", before[vless], after[vless])
	}
	if _, ok := after[f.inbounds[inbound.Trojan]]; ok {
		t.Error("the removed binding is still there")
	}
	if c := after[f.inbounds[inbound.TUIC]]; c.UUID == "" || c.Password == "" {
		t.Errorf("the new TUIC binding has no credential: %+v", c)
	}
	if f.tx.applies != 2 {
		t.Errorf("applies = %d, want 2 (create + update)", f.tx.applies)
	}
}

func bindingsByInbound(t *testing.T, f *fixture) map[int64]user.Credential {
	t.Helper()
	bs, err := f.users.ActiveBindings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := map[int64]user.Credential{}
	for _, b := range bs {
		out[b.InboundID] = b.Credential
	}
	return out
}

func TestUpdateRules(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, _ := f.svc.Create(ctx, user.Input{Name: "a"})
	if _, err := f.svc.Create(ctx, user.Input{Name: "b"}); err != nil {
		t.Fatal(err)
	}

	// 沿用自己的名字不算冲突；撞上别人的名字才算。
	if _, err := f.svc.Update(ctx, a.ID, user.Input{Name: "a", QuotaBytes: 5}); err != nil {
		t.Errorf("keeping its own name: %v", err)
	}
	var ce *user.ConflictError
	if _, err := f.svc.Update(ctx, a.ID, user.Input{Name: "b"}); !errors.As(err, &ce) {
		t.Errorf("renaming onto another user = %v, want *ConflictError", err)
	}
	var ie *user.InputError
	if _, err := f.svc.Update(ctx, a.ID, user.Input{Name: "a", InboundIDs: []int64{9999}}); !errors.As(err, &ie) {
		t.Errorf("unknown inbound = %v, want *InputError", err)
	}
	if _, err := f.svc.Update(ctx, 9999, user.Input{Name: "x"}); !errors.Is(err, user.ErrNotFound) {
		t.Errorf("missing user = %v, want ErrNotFound", err)
	}
}

func TestSetEnabledKeepsBindings(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u, _ := f.svc.Create(ctx, user.Input{Name: "a", InboundIDs: f.ids(inbound.VLESS)})
	before := bindingsByInbound(t, f)

	off, err := f.svc.SetEnabled(ctx, u.ID, false)
	if err != nil || off.Enabled {
		t.Fatalf("SetEnabled(false) = %+v, %v", off, err)
	}
	if got := bindingsByInbound(t, f); len(got) != 0 {
		t.Errorf("a disabled user still has active bindings: %v", got)
	}
	on, err := f.svc.SetEnabled(ctx, u.ID, true)
	if err != nil || !on.Enabled || !reflect.DeepEqual(on.InboundIDs, u.InboundIDs) {
		t.Fatalf("SetEnabled(true) = %+v, %v", on, err)
	}
	if got := bindingsByInbound(t, f); !reflect.DeepEqual(got, before) {
		t.Errorf("re-enabling changed credentials: %v -> %v", before, got)
	}
	if _, err := f.svc.SetEnabled(ctx, 9999, true); !errors.Is(err, user.ErrNotFound) {
		t.Errorf("missing user = %v, want ErrNotFound", err)
	}
}

func TestDeleteRemovesCredentials(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u, _ := f.svc.Create(ctx, user.Input{Name: "a", InboundIDs: f.ids(inbound.VLESS)})
	if err := f.svc.Delete(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Get(ctx, u.ID); !errors.Is(err, user.ErrNotFound) {
		t.Errorf("Get after Delete = %v", err)
	}
	if got := bindingsByInbound(t, f); len(got) != 0 {
		t.Errorf("credentials left behind: %v", got)
	}
	if err := f.svc.Delete(ctx, u.ID); !errors.Is(err, user.ErrNotFound) {
		t.Errorf("second Delete = %v, want ErrNotFound", err)
	}
}

// 被路由规则（含停用的）的用户条件引用的用户删不掉，信息里列出规则，也不应用配置；停用照样可以，规则删掉之后就能删（5.5）。
func TestDeleteRefusedWhileRouteRulesUseTheUser(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, _ := f.svc.Create(ctx, user.Input{Name: "a", InboundIDs: f.ids(inbound.VLESS)})
	b, _ := f.svc.Create(ctx, user.Input{Name: "b", InboundIDs: f.ids(inbound.VLESS)})
	rules := store.NewRouteRules(f.db)
	vip, err := rules.Create(ctx, route.Rule{Name: "vip", Enabled: true, Action: route.ActionRoute, Outbound: "direct", Match: route.Match{Users: []int64{b.ID, a.ID}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rules.Create(ctx, route.Rule{Action: route.ActionReject, Match: route.Match{Users: []int64{b.ID}, Port: []string{"25"}}}); err != nil {
		t.Fatal(err)
	}
	applies := f.tx.applies
	var conflict *user.ConflictError
	if err := f.svc.Delete(ctx, a.ID); !errors.As(err, &conflict) || !strings.Contains(err.Error(), `user "a" is used by route rule 1 ("vip")`) {
		t.Errorf("delete a user a rule uses = %v", err)
	}
	if err := f.svc.Delete(ctx, b.ID); !errors.As(err, &conflict) || !strings.Contains(err.Error(), `route rule 1 ("vip"), route rule 2`) {
		t.Errorf("delete a user a disabled rule uses = %v", err)
	}
	if f.tx.applies != applies {
		t.Error("a refused delete applied the config")
	}
	if _, err := f.svc.SetEnabled(ctx, a.ID, false); err != nil {
		t.Errorf("disable a user a rule uses = %v", err)
	}
	if err := rules.Delete(ctx, vip.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Delete(ctx, a.ID); err != nil {
		t.Errorf("delete after the rule is gone = %v", err)
	}
}
