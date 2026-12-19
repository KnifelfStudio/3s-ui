package user_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/store"
	"github.com/KnifelfStudio/cantabox/internal/traffic"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

const gb = int64(1 << 30)

func (f *fixture) record(t *testing.T, id, bytes int64, at time.Time) {
	t.Helper()
	d := []traffic.Delta{{UserID: id, Counter: traffic.Counter{Down: bytes}}}
	if err := store.NewTraffic(f.db).Record(context.Background(), "2025-06-01", at, d); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) active(t *testing.T) []int64 {
	t.Helper()
	bs, err := f.users.ActiveBindings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var out []int64
	for _, b := range bs {
		out = append(out, b.UserID)
	}
	return out
}

func (f *fixture) mustCreate(t *testing.T, in user.Input) user.User {
	t.Helper()
	u, err := f.svc.Create(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// 超额暂停、调高配额恢复；没有变化的一轮不 Apply。
func TestEnforceSuspendsOverQuotaAndRestores(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	u := f.mustCreate(t, user.Input{Name: "a", QuotaBytes: gb, InboundIDs: f.ids(inbound.VMess)})
	other := f.mustCreate(t, user.Input{Name: "b", InboundIDs: f.ids(inbound.VMess)})
	applies := f.tx.applies

	if err := f.svc.Enforce(ctx); err != nil || f.tx.applies != applies {
		t.Fatalf("a round with nothing to do: err %v, applies %d -> %d", err, applies, f.tx.applies)
	}

	f.record(t, u.ID, 2*gb, f.now)
	if err := f.svc.Enforce(ctx); err != nil {
		t.Fatal(err)
	}
	if f.tx.applies != applies+1 {
		t.Errorf("applies = %d, want exactly one more (%d)", f.tx.applies, applies+1)
	}
	if got := f.active(t); len(got) != 1 || got[0] != other.ID {
		t.Errorf("active after suspension = %v, want only user %d", got, other.ID)
	}
	got, _ := f.svc.Get(ctx, u.ID)
	if got.State != user.StateExhausted || got.Suspended != user.SuspendedQuota || got.Used != 2*gb {
		t.Errorf("Get = state %q suspended %q used %d", got.State, got.Suspended, got.Used)
	}
	// 绑定和凭据还在：恢复时原样回来。
	if len(got.InboundIDs) != 1 {
		t.Errorf("suspension dropped the bindings: %v", got.InboundIDs)
	}

	// 已经暂停的再判定一轮：什么都不做。
	if err := f.svc.Enforce(ctx); err != nil || f.tx.applies != applies+1 {
		t.Errorf("second round: err %v, applies %d, want no new apply", err, f.tx.applies)
	}

	// 告警只收到 Enforce 的那一次变化，第二轮没有变化不报。
	if want := (user.SuspensionChange{UserID: u.ID, Name: "a", From: user.NotSuspended, To: user.SuspendedQuota}); len(f.changes) != 1 || f.changes[0] != want {
		t.Errorf("suspension changes = %+v, want [%+v]", f.changes, want)
	}

	// 调高配额：编辑本身就在同一个事务里恢复，不用等下一轮定时判定；这是管理员自己做的，不报。
	if _, err := f.svc.Update(ctx, u.ID, user.Input{Name: "a", QuotaBytes: 10 * gb, InboundIDs: f.ids(inbound.VMess)}); err != nil {
		t.Fatal(err)
	}
	if len(f.changes) != 1 {
		t.Errorf("an admin edit was reported: %+v", f.changes)
	}
	if got := f.active(t); len(got) != 2 {
		t.Errorf("after raising the quota active = %v, want both users", got)
	}
	if got, _ := f.svc.Get(ctx, u.ID); got.State != user.StateActive || got.Suspended != user.NotSuspended {
		t.Errorf("after raising the quota: state %q suspended %q", got.State, got.Suspended)
	}
}

// 到期：时间到了暂停，续期恢复；创建时就已过期的用户当场是暂停的。
func TestEnforceExpiry(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	exp := f.now.Add(time.Hour)
	u := f.mustCreate(t, user.Input{Name: "a", ExpiresAt: &exp, InboundIDs: f.ids(inbound.VMess)})
	if got := f.active(t); len(got) != 1 {
		t.Fatalf("before expiry active = %v", got)
	}
	if u.State != user.StateExpiring {
		t.Errorf("an hour before expiry: state %q, want expiring", u.State)
	}

	f.now = f.now.Add(2 * time.Hour)
	if err := f.svc.Enforce(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.active(t); len(got) != 0 {
		t.Errorf("after expiry active = %v", got)
	}
	if got, _ := f.svc.Get(ctx, u.ID); got.State != user.StateExpired {
		t.Errorf("state = %q, want expired", got.State)
	}

	renewed := f.now.Add(24 * time.Hour * 30)
	if _, err := f.svc.Update(ctx, u.ID, user.Input{Name: "a", ExpiresAt: &renewed, InboundIDs: f.ids(inbound.VMess)}); err != nil {
		t.Fatal(err)
	}
	if got := f.active(t); len(got) != 1 {
		t.Errorf("after renewing active = %v", got)
	}

	past := f.now.Add(-time.Minute)
	b := f.mustCreate(t, user.Input{Name: "b", ExpiresAt: &past, InboundIDs: f.ids(inbound.VMess)})
	if b.State != user.StateExpired || len(f.active(t)) != 1 {
		t.Errorf("created already expired: state %q, active %v", b.State, f.active(t))
	}
}

// 重置日：跨过边界清零并解除超额暂停，一次 Apply；按天的历史不受影响。
func TestEnforceResetsAtResetDay(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	// fixture 的"现在"是 2025-06-15 15:06:40 UTC。
	u := f.mustCreate(t, user.Input{Name: "a", QuotaBytes: gb, ResetDay: 20, InboundIDs: f.ids(inbound.VMess)})
	f.record(t, u.ID, 2*gb, f.now)
	if err := f.svc.Enforce(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.active(t); len(got) != 0 {
		t.Fatalf("over quota but active: %v", got)
	}
	applies := f.tx.applies

	// 19 号：还没到重置日。
	f.now = time.Date(2025, 6, 19, 23, 59, 0, 0, time.UTC)
	if err := f.svc.Enforce(ctx); err != nil || f.tx.applies != applies {
		t.Fatalf("before the reset day: err %v, applies %d -> %d", err, applies, f.tx.applies)
	}
	// 20 号 0 点：清零、恢复，只 Apply 一次。
	f.now = time.Date(2025, 6, 20, 0, 0, 0, 0, time.UTC)
	if err := f.svc.Enforce(ctx); err != nil {
		t.Fatal(err)
	}
	if f.tx.applies != applies+1 {
		t.Errorf("applies = %d, want %d", f.tx.applies, applies+1)
	}
	got, _ := f.svc.Get(ctx, u.ID)
	if got.Used != 0 || got.State != user.StateActive || len(f.active(t)) != 1 {
		t.Errorf("after reset: used %d state %q active %v", got.Used, got.State, f.active(t))
	}
	if daily, _ := store.NewTraffic(f.db).Daily(ctx, u.ID); len(daily) != 1 || daily[0].Down != 2*gb {
		t.Errorf("daily history = %+v, want it untouched", daily)
	}
	// 新周期里重新累计。
	f.record(t, u.ID, gb/2, f.now.Add(time.Hour))
	if got, _ := f.svc.Get(ctx, u.ID); got.Used != gb/2 {
		t.Errorf("used in the new period = %d", got.Used)
	}
	// 同一周期里不会再次清零。
	f.now = f.now.Add(48 * time.Hour)
	if err := f.svc.Enforce(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.svc.Get(ctx, u.ID); got.Used != gb/2 {
		t.Errorf("a second reset in the same period: used %d", got.Used)
	}
}

// 管理员停用与自动暂停互不影响：重置后仍是停用，启用后立刻按判定结果生效。
func TestAdminDisableIsIndependentOfSuspension(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	u := f.mustCreate(t, user.Input{Name: "a", QuotaBytes: gb, ResetDay: 20, InboundIDs: f.ids(inbound.VMess)})
	f.record(t, u.ID, 2*gb, f.now)
	if _, err := f.svc.SetEnabled(ctx, u.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Enforce(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.svc.Get(ctx, u.ID); got.State != user.StateDisabled || got.Suspended != user.SuspendedQuota {
		t.Fatalf("disabled+over quota: state %q suspended %q", got.State, got.Suspended)
	}
	// 超额的用户被管理员启用：仍然暂停，不会因为点了启用就绕过配额。
	if _, err := f.svc.SetEnabled(ctx, u.ID, true); err != nil {
		t.Fatal(err)
	}
	if got := f.active(t); len(got) != 0 {
		t.Errorf("an exhausted user became active by being enabled: %v", got)
	}
	// 重置日过后恢复。
	f.now = time.Date(2025, 6, 20, 0, 0, 1, 0, time.UTC)
	if err := f.svc.Enforce(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.active(t); len(got) != 1 {
		t.Errorf("after the reset active = %v", got)
	}
}

// Apply 失败（核心拒绝）：暂停状态随事务回滚，下一轮重试。
func TestEnforceApplyFailureRollsBack(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	u := f.mustCreate(t, user.Input{Name: "a", QuotaBytes: gb, InboundIDs: f.ids(inbound.VMess)})
	f.record(t, u.ID, 2*gb, f.now)

	f.tx.applyErr = errors.New("sing-box rejected the config")
	if err := f.svc.Enforce(ctx); err == nil {
		t.Fatal("Enforce swallowed the apply error")
	}
	if len(f.changes) != 0 {
		t.Errorf("a rolled-back change was reported: %+v", f.changes)
	}
	if got, _ := f.users.Get(ctx, u.ID); got.Suspended != user.NotSuspended {
		t.Errorf("suspension was kept although Apply failed: %q", got.Suspended)
	}
	f.tx.applyErr = nil
	if err := f.svc.Enforce(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.active(t); len(got) != 0 {
		t.Errorf("retry did not suspend: %v", got)
	}
	if len(f.changes) != 1 || f.changes[0].To != user.SuspendedQuota {
		t.Errorf("changes after the retry = %+v", f.changes)
	}
}

// 重置不改配置，不该跟着失败的 Apply 一起回滚：核心出问题期间，该清零的周期照样清零；
// 恢复用户（要改配置）则等 Apply 能成功的那一轮。
func TestEnforceKeepsResetWhenApplyFails(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	u := f.mustCreate(t, user.Input{Name: "a", QuotaBytes: gb, ResetDay: 20, InboundIDs: f.ids(inbound.VMess)})
	f.record(t, u.ID, 2*gb, f.now)
	if err := f.svc.Enforce(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.active(t); len(got) != 0 {
		t.Fatalf("over quota but active: %v", got)
	}

	f.now = time.Date(2025, 6, 20, 0, 0, 0, 0, time.UTC)
	f.tx.applyErr = errors.New("sing-box rejected the config")
	if err := f.svc.Enforce(ctx); err == nil {
		t.Fatal("Enforce swallowed the apply error")
	}
	periods, _ := store.NewUsage(f.db).Periods(ctx)
	if periods[u.ID].Used != 0 || !periods[u.ID].Since.Equal(f.now) {
		t.Errorf("the reset was rolled back with the failed Apply: %+v", periods[u.ID])
	}
	if got, _ := f.users.Get(ctx, u.ID); got.Suspended != user.SuspendedQuota {
		t.Errorf("suspension changed although Apply failed: %q", got.Suspended)
	}

	f.tx.applyErr = nil
	if err := f.svc.Enforce(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.active(t); len(got) != 1 {
		t.Errorf("retry did not restore the user: %v", got)
	}
}

func TestListReportsUsageAndState(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	a := f.mustCreate(t, user.Input{Name: "a", QuotaBytes: 10 * gb})
	f.mustCreate(t, user.Input{Name: "b"})
	f.record(t, a.ID, 3*gb, f.now)
	list, err := f.svc.List(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("List = %v, %v", list, err)
	}
	if list[0].Used != 3*gb || list[0].State != user.StateActive || list[1].Used != 0 {
		t.Errorf("List = %+v", list)
	}
}
