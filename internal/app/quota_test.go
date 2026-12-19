package app

import (
	"context"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/store"
	"github.com/KnifelfStudio/cantabox/internal/traffic"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

// 验收：超额或到期的用户被暂停，正在运行的 sing-box 配置随之更新（核心只重启一次）；
// 调高配额、续期、到了重置日后自动恢复。每一步都读正在生效的 config.json。
func TestQuotaEnforcementAgainstRealSingBox(t *testing.T) {
	ctx := context.Background()
	s := newInboundStack(t, realSingBox(t))
	if err := s.mgr.Start(ctx); err != nil {
		t.Fatalf("start core: %v", err)
	}
	users, err := newUserService(s.db, s.mgr, nil)
	if err != nil {
		t.Fatal(err)
	}
	in, err := s.svc.Create(ctx, inbound.Inbound{Name: "m", Protocol: inbound.VMess})
	if err != nil {
		t.Fatal(err)
	}
	tag := "in-" + tagID(in.ID)
	names := func() map[string]bool {
		t.Helper()
		out := map[string]bool{}
		for _, u := range liveUsers(t, s)[tag] {
			out[u["name"].(string)] = true
		}
		return out
	}
	record := func(id, bytes int64, at time.Time) {
		t.Helper()
		d := []traffic.Delta{{UserID: id, Counter: traffic.Counter{Down: bytes}}}
		if err := store.NewTraffic(s.db).Record(ctx, at.Format(time.DateOnly), at, d); err != nil {
			t.Fatal(err)
		}
	}

	a, err := users.Create(ctx, user.Input{Name: "a", QuotaBytes: 1000, InboundIDs: []int64{in.ID}})
	if err != nil {
		t.Fatal(err)
	}
	b, err := users.Create(ctx, user.Input{Name: "b", InboundIDs: []int64{in.ID}})
	if err != nil {
		t.Fatal(err)
	}
	an, bn := a.Name, b.Name
	if got := names(); !got[an] || !got[bn] {
		t.Fatalf("before any traffic: %v", got)
	}

	// 超额：只有 a 被拿掉，核心重启一次后继续运行。
	pid := s.mgr.Status(ctx).PID
	record(a.ID, 2000, time.Now())
	if err := users.Enforce(ctx); err != nil {
		t.Fatalf("Enforce: %v", err)
	}
	if got := names(); got[an] || !got[bn] {
		t.Fatalf("after exceeding the quota: %v, want only b", got)
	}
	if st := s.mgr.Status(ctx); st.PID == pid || st.State != "running" {
		t.Errorf("core after enforcement: pid %d (was %d), state %s", st.PID, pid, st.State)
	}
	// 再判定一轮：什么都没变，不该再重启核心。
	pid = s.mgr.Status(ctx).PID
	if err := users.Enforce(ctx); err != nil || s.mgr.Status(ctx).PID != pid {
		t.Errorf("an idle round restarted the core (err %v)", err)
	}

	// 调高配额：编辑的同一个事务里恢复。
	if _, err := users.Update(ctx, a.ID, user.Input{Name: "a", QuotaBytes: 1 << 30, InboundIDs: []int64{in.ID}}); err != nil {
		t.Fatal(err)
	}
	if got := names(); !got[an] || !got[bn] {
		t.Fatalf("after raising the quota: %v", got)
	}

	// 到期：过去的到期时间当场暂停；续期后恢复。
	past := time.Now().Add(-time.Hour)
	if _, err := users.Update(ctx, a.ID, user.Input{Name: "a", ExpiresAt: &past, InboundIDs: []int64{in.ID}}); err != nil {
		t.Fatal(err)
	}
	if got := names(); got[an] || !got[bn] {
		t.Fatalf("after expiry: %v, want only b", got)
	}
	if got, _ := users.Get(ctx, a.ID); got.State != user.StateExpired {
		t.Errorf("state = %q, want expired", got.State)
	}
	future := time.Now().Add(30 * 24 * time.Hour)
	if _, err := users.Update(ctx, a.ID, user.Input{Name: "a", ExpiresAt: &future, QuotaBytes: 1000, InboundIDs: []int64{in.ID}}); err != nil {
		t.Fatal(err)
	}
	// 配额 1000 而本周期已用 2000：续期后仍然超额。
	if got := names(); got[an] {
		t.Fatalf("renewed but still over quota yet active: %v", got)
	}

	// 重置日：累计起点在 40 天前，重置日设为每月 1 号，本月 1 号已过 → 清零并恢复。
	// 这条记录的起点是首次入账的时间，所以先清掉旧行重新记一份起点在过去的。
	if _, err := s.db.ExecContext(ctx, "DELETE FROM traffic_totals WHERE user_id = ?", a.ID); err != nil {
		t.Fatal(err)
	}
	record(a.ID, 2000, time.Now().AddDate(0, 0, -40))
	if err := users.Enforce(ctx); err != nil {
		t.Fatal(err)
	}
	if got := names(); got[an] {
		t.Fatalf("exhausted again, still active: %v", got)
	}
	if _, err := users.Update(ctx, a.ID, user.Input{Name: "a", QuotaBytes: 1000, ResetDay: 1, InboundIDs: []int64{in.ID}}); err != nil {
		t.Fatal(err)
	}
	if got := names(); !got[an] || !got[bn] {
		t.Fatalf("after the reset day passed: %v, want both", got)
	}
	if got, _ := users.Get(ctx, a.ID); got.Used != 0 || got.State != user.StateActive {
		t.Errorf("after reset: used %d state %q", got.Used, got.State)
	}
}
