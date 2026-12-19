package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/route"
	"github.com/KnifelfStudio/cantabox/internal/secret"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

// 按用户分流（5.5）对真实核心：规则里的用户条件写成 auth_user；用户被停用（不在入站里）后规则照旧引用他，
// 配置仍然通过 check、核心照常运行；被规则引用的用户删不掉。
func TestUserRuleAgainstRealSingBox(t *testing.T) {
	ctx := context.Background()
	s := newInboundStack(t, realSingBox(t))
	if err := s.mgr.Start(ctx); err != nil {
		t.Fatalf("start core: %v", err)
	}
	users, err := newUserService(s.db, s.mgr, nil)
	if err != nil {
		t.Fatal(err)
	}
	box, err := secret.New(bytes.Repeat([]byte{9}, secret.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	outs, rules, _, err := newRouteServices(s.db, s.mgr, box, "", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	in, err := s.svc.Create(ctx, inbound.Inbound{Name: "m", Protocol: inbound.VMess})
	if err != nil {
		t.Fatal(err)
	}
	a, err := users.Create(ctx, user.Input{Name: "a", InboundIDs: []int64{in.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := users.Create(ctx, user.Input{Name: "b", InboundIDs: []int64{in.ID}}); err != nil {
		t.Fatal(err)
	}
	if _, err := outs.Create(ctx, route.Outbound{Tag: "up", Type: route.SOCKS, Options: route.Options{Server: "127.0.0.1", Port: 1}}); err != nil {
		t.Fatal(err)
	}
	if _, err := rules.Create(ctx, route.Rule{Action: route.ActionRoute, Outbound: "up", Match: route.Match{Users: []int64{a.ID}}}); err != nil {
		t.Fatalf("create a rule for user a: %v", err)
	}
	an := a.Name
	tag := "in-" + tagID(in.ID)
	check := func(step string, wantInbound int) {
		t.Helper()
		if st := s.mgr.Status(ctx); st.State != "running" {
			t.Fatalf("%s: core %s (%s)", step, st.State, st.LastError)
		}
		if got := len(liveUsers(t, s)[tag]); got != wantInbound {
			t.Errorf("%s: %d users in the inbound, want %d", step, got, wantInbound)
		}
		if got := liveRouteRules(t, s); !reflect.DeepEqual(got, []any{map[string]any{"auth_user": []any{an}, "action": "route", "outbound": "up"}}) {
			t.Errorf("%s: route rules = %v", step, got)
		}
	}
	check("rule created", 2)

	if _, err := users.SetEnabled(ctx, a.ID, false); err != nil {
		t.Fatalf("disable a: %v", err)
	}
	check("a disabled", 1)

	var conflict *user.ConflictError
	if err := users.Delete(ctx, a.ID); !errors.As(err, &conflict) {
		t.Errorf("delete a user a rule uses = %v, want ConflictError", err)
	}
}

// liveRouteRules 读取正在生效的 config.json 的 route.rules。
func liveRouteRules(t *testing.T, s *inboundStack) []any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(s.cfg.DataDir, "core", "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Route struct {
			Rules []any `json:"rules"`
		} `json:"route"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Route.Rules
}
