package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

// liveUsers 读取正在生效的 config.json，返回每个入站（按 sing-box 标签）下的用户条目。
func liveUsers(t *testing.T, s *inboundStack) map[string][]map[string]any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(s.cfg.DataDir, "core", "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Inbounds []struct {
			Tag   string           `json:"tag"`
			Users []map[string]any `json:"users"`
		} `json:"inbounds"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	out := map[string][]map[string]any{}
	for _, ib := range doc.Inbounds {
		out[ib.Tag] = ib.Users
	}
	return out
}

// 没装核心也能管理用户：改库照常成功，只是没有东西可应用。
func TestUsersWithoutCore(t *testing.T) {
	ctx := context.Background()
	s := newInboundStack(t, "")
	in, err := s.svc.Create(ctx, inbound.Inbound{Name: "main", Protocol: inbound.VLESS})
	if err != nil {
		t.Fatal(err)
	}
	users, err := newUserService(s.db, s.mgr, nil)
	if err != nil {
		t.Fatal(err)
	}
	u, err := users.Create(ctx, user.Input{Name: "alice", InboundIDs: []int64{in.ID}})
	if err != nil {
		t.Fatalf("Create without a core binary: %v", err)
	}
	if err := users.Delete(ctx, u.ID); err != nil {
		t.Errorf("Delete: %v", err)
	}
}

// 验收：新增、停用、再启用、删除用户后，正在运行的 sing-box 配置里的用户列表随之变化；
// 删除入站也会带走它下面的绑定。
func TestUserLifecycleAgainstRealSingBox(t *testing.T) {
	ctx := context.Background()
	s := newInboundStack(t, realSingBox(t))
	if err := s.mgr.Start(ctx); err != nil {
		t.Fatalf("start core: %v", err)
	}
	users, err := newUserService(s.db, s.mgr, nil)
	if err != nil {
		t.Fatal(err)
	}
	vless, err := s.svc.Create(ctx, inbound.Inbound{Name: "v", Protocol: inbound.VLESS})
	if err != nil {
		t.Fatal(err)
	}
	vmess, err := s.svc.Create(ctx, inbound.Inbound{Name: "m", Protocol: inbound.VMess})
	if err != nil {
		t.Fatal(err)
	}
	vt, mt := "in-"+tagID(vless.ID), "in-"+tagID(vmess.ID)
	if got := liveUsers(t, s); len(got[vt]) != 0 || len(got[mt]) != 0 {
		t.Fatalf("before any user: %v", got)
	}

	a, err := users.Create(ctx, user.Input{Name: "a", InboundIDs: []int64{vless.ID, vmess.ID}})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	b, err := users.Create(ctx, user.Input{Name: "b", InboundIDs: []int64{vless.ID}})
	if err != nil {
		t.Fatal(err)
	}
	got := liveUsers(t, s)
	if len(got[vt]) != 2 || len(got[mt]) != 1 {
		t.Fatalf("after create: %v", got)
	}
	if got[vt][0]["name"] != a.Name || got[vt][0]["flow"] != "xtls-rprx-vision" || got[vt][0]["uuid"] == "" {
		t.Errorf("a's VLESS entry = %v", got[vt][0])
	}

	if _, err := users.SetEnabled(ctx, a.ID, false); err != nil {
		t.Fatal(err)
	}
	if got := liveUsers(t, s); len(got[vt]) != 1 || len(got[mt]) != 0 || got[vt][0]["name"] != b.Name {
		t.Fatalf("after disabling a: %v", got)
	}
	if _, err := users.SetEnabled(ctx, a.ID, true); err != nil {
		t.Fatal(err)
	}
	if got := liveUsers(t, s); len(got[vt]) != 2 || len(got[mt]) != 1 {
		t.Fatalf("after re-enabling a: %v", got)
	}

	// 去掉 a 在 VMess 上的绑定。
	if _, err := users.Update(ctx, a.ID, user.Input{Name: "a", InboundIDs: []int64{vless.ID}}); err != nil {
		t.Fatal(err)
	}
	if got := liveUsers(t, s); len(got[vt]) != 2 || len(got[mt]) != 0 {
		t.Fatalf("after unbinding a from vmess: %v", got)
	}

	if err := users.Delete(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	if got := liveUsers(t, s); len(got[vt]) != 1 || got[vt][0]["name"] != a.Name {
		t.Fatalf("after deleting b: %v", got)
	}

	// 删除入站：它下面的绑定随之消失，用户本身还在。
	if err := s.svc.Delete(ctx, vless.ID); err != nil {
		t.Fatal(err)
	}
	if u, err := users.Get(ctx, a.ID); err != nil || len(u.InboundIDs) != 0 {
		t.Errorf("after deleting the inbound a = %+v, %v; want no bindings", u, err)
	}
}

func tagID(id int64) string { return strconv.FormatInt(id, 10) }
