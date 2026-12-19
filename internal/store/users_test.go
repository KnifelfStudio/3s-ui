package store

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/user"
)

func sampleUser(name string) user.User {
	exp := time.Unix(1_800_000_000, 0).UTC()
	return user.User{
		Name: name, Enabled: true, QuotaBytes: 5 << 30, ExpiresAt: &exp, ResetDay: 15,
		SubToken: "tok-" + name, CreatedAt: time.Unix(1_700_000_000, 0).UTC(),
	}
}

func TestUsersRoundTrip(t *testing.T) {
	ctx := context.Background()
	repo := NewUsers(newTestDB(t))

	want := sampleUser("alice")
	created, err := repo.Create(ctx, want)
	if err != nil {
		t.Fatal(err)
	}
	if created.ID == 0 {
		t.Fatal("Create did not assign an ID")
	}
	want.ID, want.InboundIDs = created.ID, []int64{}

	got, err := repo.Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Get =\n%+v\nwant\n%+v", got, want)
	}

	// 永不过期（NULL）要读回 nil，而不是 1970 年。
	noExp := sampleUser("bob")
	noExp.ExpiresAt = nil
	b, err := repo.Create(ctx, noExp)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.Get(ctx, b.ID); got.ExpiresAt != nil {
		t.Errorf("ExpiresAt = %v, want nil", got.ExpiresAt)
	}
}

func TestUsersNotFound(t *testing.T) {
	ctx := context.Background()
	repo := NewUsers(newTestDB(t))
	if _, err := repo.Get(ctx, 9); !errors.Is(err, user.ErrNotFound) {
		t.Errorf("Get = %v, want ErrNotFound", err)
	}
	if err := repo.Update(ctx, user.User{ID: 9, Name: "x"}); !errors.Is(err, user.ErrNotFound) {
		t.Errorf("Update = %v, want ErrNotFound", err)
	}
	if err := repo.Delete(ctx, 9); !errors.Is(err, user.ErrNotFound) {
		t.Errorf("Delete = %v, want ErrNotFound", err)
	}
}

func TestUsersUniqueNameAndToken(t *testing.T) {
	ctx := context.Background()
	repo := NewUsers(newTestDB(t))
	if _, err := repo.Create(ctx, sampleUser("a")); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Create(ctx, sampleUser("a")); err == nil {
		t.Error("a duplicate name was accepted")
	}
	other := sampleUser("b")
	other.SubToken = "tok-a"
	if _, err := repo.Create(ctx, other); err == nil {
		t.Error("a duplicate subscription token was accepted")
	}
}

// 订阅端点按令牌找用户；重置后旧令牌立即查不到，新令牌同样受唯一约束。
func TestUsersSubToken(t *testing.T) {
	ctx := context.Background()
	repo := NewUsers(newTestDB(t))
	a, _ := repo.Create(ctx, sampleUser("a"))
	if _, err := repo.Create(ctx, sampleUser("b")); err != nil {
		t.Fatal(err)
	}

	got, err := repo.ByToken(ctx, "tok-a")
	if err != nil || got.ID != a.ID || got.Name != "a" || !got.Enabled {
		t.Fatalf("ByToken = %+v, %v", got, err)
	}
	if _, err := repo.ByToken(ctx, "tok-nobody"); !errors.Is(err, user.ErrNotFound) {
		t.Errorf("ByToken(unknown) = %v, want ErrNotFound", err)
	}

	if err := repo.SetSubToken(ctx, a.ID, "tok-a2"); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.ByToken(ctx, "tok-a"); !errors.Is(err, user.ErrNotFound) {
		t.Errorf("the old token still works: %v", err)
	}
	if got, err := repo.ByToken(ctx, "tok-a2"); err != nil || got.ID != a.ID {
		t.Errorf("ByToken(new) = %+v, %v", got, err)
	}
	if err := repo.SetSubToken(ctx, a.ID, "tok-b"); err == nil {
		t.Error("a duplicate subscription token was accepted")
	}
	if err := repo.SetSubToken(ctx, 99, "tok-x"); !errors.Is(err, user.ErrNotFound) {
		t.Errorf("SetSubToken(unknown) = %v, want ErrNotFound", err)
	}
}

func TestUsersUpdateKeepsTokenAndCreatedAt(t *testing.T) {
	ctx := context.Background()
	repo := NewUsers(newTestDB(t))
	u, _ := repo.Create(ctx, sampleUser("a"))

	u.Name, u.Enabled, u.QuotaBytes, u.ExpiresAt, u.ResetDay = "a2", false, 0, nil, 0
	u.SubToken, u.CreatedAt = "hijacked", time.Unix(1, 0)
	if err := repo.Update(ctx, u); err != nil {
		t.Fatal(err)
	}
	got, _ := repo.Get(ctx, u.ID)
	if got.Name != "a2" || got.Enabled || got.QuotaBytes != 0 || got.ExpiresAt != nil || got.ResetDay != 0 {
		t.Errorf("Update did not apply: %+v", got)
	}
	if got.SubToken != "tok-a" || !got.CreatedAt.Equal(time.Unix(1_700_000_000, 0)) {
		t.Errorf("Update changed the token or creation time: %+v", got)
	}
}

func TestUsersListWithBindings(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	inbounds, users := NewInbounds(db), NewUsers(db)
	var ids []int64
	for i, name := range []string{"i1", "i2", "i3"} {
		in, err := inbounds.Create(ctx, sampleInbound(name, 20000+i))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, in.ID)
	}
	a, _ := users.Create(ctx, sampleUser("a"))
	b, _ := users.Create(ctx, sampleUser("b"))
	for _, c := range []struct{ u, i int64 }{{a.ID, ids[2]}, {a.ID, ids[0]}, {b.ID, ids[1]}} {
		if err := users.Bind(ctx, c.u, c.i, user.Credential{UUID: "u"}); err != nil {
			t.Fatal(err)
		}
	}

	got, err := users.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "a" || got[1].Name != "b" {
		t.Fatalf("List = %+v", got)
	}
	if !reflect.DeepEqual(got[0].InboundIDs, []int64{ids[0], ids[2]}) || !reflect.DeepEqual(got[1].InboundIDs, []int64{ids[1]}) {
		t.Errorf("bindings: a=%v b=%v, want sorted ids", got[0].InboundIDs, got[1].InboundIDs)
	}
	one, _ := users.Get(ctx, a.ID)
	if !reflect.DeepEqual(one.InboundIDs, []int64{ids[0], ids[2]}) {
		t.Errorf("Get bindings = %v", one.InboundIDs)
	}

	// 没有绑定的用户也是空切片，序列化成 []。
	c, _ := users.Create(ctx, sampleUser("c"))
	if got, _ := users.Get(ctx, c.ID); got.InboundIDs == nil || len(got.InboundIDs) != 0 {
		t.Errorf("InboundIDs = %#v, want empty non-nil", got.InboundIDs)
	}
}

func TestUsersBindRules(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	users := NewUsers(db)
	in, _ := NewInbounds(db).Create(ctx, sampleInbound("i", 20000))
	u, _ := users.Create(ctx, sampleUser("a"))

	if err := users.Bind(ctx, u.ID, in.ID, user.Credential{UUID: "x"}); err != nil {
		t.Fatal(err)
	}
	if err := users.Bind(ctx, u.ID, in.ID, user.Credential{UUID: "y"}); err == nil {
		t.Error("re-binding silently replaced the credential")
	}
	if err := users.Bind(ctx, u.ID, 999, user.Credential{}); err == nil {
		t.Error("binding to a missing inbound was accepted")
	}
	if err := users.Bind(ctx, 999, in.ID, user.Credential{}); err == nil {
		t.Error("binding a missing user was accepted")
	}
	if err := users.Unbind(ctx, u.ID, in.ID); err != nil {
		t.Fatal(err)
	}
	if err := users.Unbind(ctx, u.ID, in.ID); err != nil {
		t.Errorf("Unbind of a missing binding = %v, want nil", err)
	}
}

func TestUsersCascade(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	inbounds, users := NewInbounds(db), NewUsers(db)
	i1, _ := inbounds.Create(ctx, sampleInbound("i1", 20000))
	i2, _ := inbounds.Create(ctx, sampleInbound("i2", 20001))
	a, _ := users.Create(ctx, sampleUser("a"))
	b, _ := users.Create(ctx, sampleUser("b"))
	for _, p := range [][2]int64{{a.ID, i1.ID}, {a.ID, i2.ID}, {b.ID, i1.ID}} {
		if err := users.Bind(ctx, p[0], p[1], user.Credential{UUID: "u"}); err != nil {
			t.Fatal(err)
		}
	}

	if err := inbounds.Delete(ctx, i1.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := users.Get(ctx, a.ID); !reflect.DeepEqual(got.InboundIDs, []int64{i2.ID}) {
		t.Errorf("after inbound delete a = %v, want [%d]", got.InboundIDs, i2.ID)
	}
	if got, _ := users.Get(ctx, b.ID); len(got.InboundIDs) != 0 {
		t.Errorf("after inbound delete b = %v, want none", got.InboundIDs)
	}

	if err := users.Delete(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	bindings, err := users.ActiveBindings(ctx)
	if err != nil || len(bindings) != 0 {
		t.Errorf("after user delete ActiveBindings = %v, %v, want none", bindings, err)
	}
}

func TestUsersActiveBindings(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	inbounds, users := NewInbounds(db), NewUsers(db)
	i1, _ := inbounds.Create(ctx, sampleInbound("i1", 20000))
	i2, _ := inbounds.Create(ctx, sampleInbound("i2", 20001))
	a, _ := users.Create(ctx, sampleUser("a"))
	b, _ := users.Create(ctx, sampleUser("b"))
	off := sampleUser("off")
	off.Enabled = false
	c, _ := users.Create(ctx, off)
	// 故意乱序写入：结果必须按 (入站, 用户) 排，生成的配置才逐字节稳定。
	for _, p := range []struct {
		u, i int64
		c    user.Credential
	}{
		{b.ID, i2.ID, user.Credential{UUID: "b2"}},
		{c.ID, i1.ID, user.Credential{UUID: "off"}},
		{b.ID, i1.ID, user.Credential{UUID: "b1", Password: "pw"}},
		{a.ID, i2.ID, user.Credential{UUID: "a2"}},
		{a.ID, i1.ID, user.Credential{UUID: "a1"}},
	} {
		if err := users.Bind(ctx, p.u, p.i, p.c); err != nil {
			t.Fatal(err)
		}
	}

	got, err := users.ActiveBindings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []user.Binding{
		{UserID: a.ID, UserName: a.Name, InboundID: i1.ID, Credential: user.Credential{UUID: "a1"}},
		{UserID: b.ID, UserName: b.Name, InboundID: i1.ID, Credential: user.Credential{UUID: "b1", Password: "pw"}},
		{UserID: a.ID, UserName: a.Name, InboundID: i2.ID, Credential: user.Credential{UUID: "a2"}},
		{UserID: b.ID, UserName: b.Name, InboundID: i2.ID, Credential: user.Credential{UUID: "b2"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ActiveBindings =\n%+v\nwant\n%+v", got, want)
	}
}

// Bindings 与 ActiveBindings 同序，但包含停用与被暂停的用户：分享链接要能发给暂时不可用的人。
func TestUsersBindingsIncludeInactive(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	users := NewUsers(db)
	in, _ := NewInbounds(db).Create(ctx, sampleInbound("i", 20000))
	off := sampleUser("off")
	off.Enabled = false
	a, _ := users.Create(ctx, sampleUser("a"))
	b, _ := users.Create(ctx, off)
	c, _ := users.Create(ctx, sampleUser("c"))
	if err := users.SetSuspended(ctx, c.ID, user.SuspendedQuota); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{c.ID, b.ID, a.ID} {
		if err := users.Bind(ctx, id, in.ID, user.Credential{Password: "pw"}); err != nil {
			t.Fatal(err)
		}
	}
	all, err := users.Bindings(ctx)
	if err != nil || len(all) != 3 || all[0].UserID != a.ID || all[1].UserID != b.ID || all[2].UserID != c.ID {
		t.Errorf("Bindings = %+v, %v; want users a, b, c in id order", all, err)
	}
	if active, _ := users.ActiveBindings(ctx); len(active) != 1 || active[0].UserID != a.ID {
		t.Errorf("ActiveBindings = %+v, want only a", active)
	}
}

// 被配额判定暂停的用户不进配置；恢复后回来。管理员的启用开关与暂停状态互不影响。
func TestUsersSuspendedAreNotActive(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	users := NewUsers(db)
	in, _ := NewInbounds(db).Create(ctx, sampleInbound("i", 20000))
	a, _ := users.Create(ctx, sampleUser("a"))
	b, _ := users.Create(ctx, sampleUser("b"))
	for _, id := range []int64{a.ID, b.ID} {
		if err := users.Bind(ctx, id, in.ID, user.Credential{UUID: "u"}); err != nil {
			t.Fatal(err)
		}
	}
	ids := func() []int64 {
		bs, err := users.ActiveBindings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var out []int64
		for _, x := range bs {
			out = append(out, x.UserID)
		}
		return out
	}

	if err := users.SetSuspended(ctx, a.ID, user.SuspendedQuota); err != nil {
		t.Fatal(err)
	}
	if got := ids(); !reflect.DeepEqual(got, []int64{b.ID}) {
		t.Errorf("with a suspended: active = %v, want [%d]", got, b.ID)
	}
	if got, _ := users.Get(ctx, a.ID); got.Suspended != user.SuspendedQuota {
		t.Errorf("Get.Suspended = %q", got.Suspended)
	}
	// 编辑用户不碰暂停状态（它由判定写入，不是表单字段）。
	edited, _ := users.Get(ctx, a.ID)
	edited.QuotaBytes = 1
	if err := users.Update(ctx, edited); err != nil {
		t.Fatal(err)
	}
	if got, _ := users.Get(ctx, a.ID); got.Suspended != user.SuspendedQuota {
		t.Errorf("Update cleared Suspended: %q", got.Suspended)
	}
	if err := users.SetSuspended(ctx, a.ID, user.NotSuspended); err != nil {
		t.Fatal(err)
	}
	if got := ids(); !reflect.DeepEqual(got, []int64{a.ID, b.ID}) {
		t.Errorf("after restoring a: active = %v", got)
	}
	if err := users.SetSuspended(ctx, 9999, user.SuspendedExpired); !errors.Is(err, user.ErrNotFound) {
		t.Errorf("SetSuspended on a missing user = %v, want ErrNotFound", err)
	}
	if err := users.SetSuspended(ctx, a.ID, "bogus"); err == nil {
		t.Error("the database accepted an unknown suspension reason")
	}
}
