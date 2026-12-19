package user_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

const (
	secret    = "Sup3r-secret.pw"
	otherPass = "another_pass.42"
	uuidA     = "0b8f3a52-6c1d-4f0e-9a77-3d2f5c1e8b90"
	uuidB     = "11111111-2222-4333-8444-555555555555"
)

func TestCreateWithDefaultPassword(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u, err := f.svc.Create(ctx, user.Input{Name: "a", DefaultPassword: secret, InboundIDs: f.ids(inbound.Protocols()...)})
	if err != nil {
		t.Fatal(err)
	}
	got := bindingsByInbound(t, f)
	for _, p := range inbound.Protocols() {
		c := got[f.inbounds[p]]
		switch p {
		case inbound.VLESS, inbound.VMess:
			// 只有 UUID 的协议不受默认密码影响。
			if c.Password != "" || c.UUID == "" {
				t.Errorf("%s credential = %+v, want a random uuid only", p, c)
			}
		default:
			if c.Password != secret {
				t.Errorf("%s password = %q, want the default password", p, c.Password)
			}
		}
	}
	if c := got[f.inbounds[inbound.TUIC]]; c.UUID == "" {
		t.Errorf("TUIC credential = %+v, want a random uuid next to the default password", c)
	}
	if u.ID == 0 {
		t.Error("no user returned")
	}
}

func TestCreateWithPerInboundCredentials(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	_, err := f.svc.Create(ctx, user.Input{
		Name: "a", DefaultPassword: secret, InboundIDs: f.ids(inbound.VLESS, inbound.Trojan, inbound.TUIC, inbound.AnyTLS),
		Credentials: []user.CredentialInput{
			{InboundID: f.inbounds[inbound.VLESS], UUID: strings.ToUpper(uuidA)}, // 大写写法规范成小写
			{InboundID: f.inbounds[inbound.Trojan], Password: otherPass},
			{InboundID: f.inbounds[inbound.TUIC], UUID: uuidB, Password: otherPass},
			{InboundID: f.inbounds[inbound.AnyTLS]}, // 空的覆盖被忽略
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	got := bindingsByInbound(t, f)
	want := map[inbound.Protocol]user.Credential{
		inbound.VLESS:  {UUID: uuidA},
		inbound.Trojan: {Password: otherPass}, // 手填盖过默认密码
		inbound.TUIC:   {UUID: uuidB, Password: otherPass},
		inbound.AnyTLS: {Password: secret},
	}
	for p, c := range want {
		if got[f.inbounds[p]] != c {
			t.Errorf("%s credential = %+v, want %+v", p, got[f.inbounds[p]], c)
		}
	}
}

func TestCredentialInputValidation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	trojan, vless := f.inbounds[inbound.Trojan], f.inbounds[inbound.VLESS]
	tests := []struct {
		name string
		in   user.Input
		want string
	}{
		{"short default password", user.Input{DefaultPassword: "short"}, "default password"},
		{"default password with a space", user.Input{DefaultPassword: "has a space1"}, "default password"},
		{"default password with a quote", user.Input{DefaultPassword: `quote"quote1`}, "default password"},
		{"too long password", user.Input{InboundIDs: []int64{trojan}, Credentials: []user.CredentialInput{{InboundID: trojan, Password: strings.Repeat("a", 65)}}}, "password must be"},
		{"bad uuid", user.Input{InboundIDs: []int64{vless}, Credentials: []user.CredentialInput{{InboundID: vless, UUID: "not-a-uuid"}}}, "uuid must look like"},
		{"inbound not selected", user.Input{InboundIDs: []int64{trojan}, Credentials: []user.CredentialInput{{InboundID: vless, UUID: uuidA}}}, "not among the selected"},
		{"two entries for one inbound", user.Input{InboundIDs: []int64{trojan}, Credentials: []user.CredentialInput{{InboundID: trojan, Password: secret}, {InboundID: trojan, Password: otherPass}}}, "more than one"},
		{"uuid on a password protocol", user.Input{InboundIDs: []int64{trojan}, Credentials: []user.CredentialInput{{InboundID: trojan, UUID: uuidA}}}, "has no uuid"},
		{"password on a uuid protocol", user.Input{InboundIDs: []int64{vless}, Credentials: []user.CredentialInput{{InboundID: vless, Password: secret}}}, "has no password"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tc.in.Name = "x"
			before := f.tx.applies
			_, err := f.svc.Create(ctx, tc.in)
			var ie *user.InputError
			if !errors.As(err, &ie) || !strings.Contains(ie.Msg, tc.want) {
				t.Fatalf("err = %v, want *InputError mentioning %q", err, tc.want)
			}
			// 错误信息不带手填的值。
			if strings.Contains(ie.Msg, secret) || strings.Contains(ie.Msg, uuidA) {
				t.Errorf("error %q repeats a supplied credential", ie.Msg)
			}
			if f.tx.applies != before {
				t.Error("a rejected request still applied the config")
			}
		})
	}
}

func TestCredentialConflictsBetweenUsers(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.Create(ctx, user.Input{Name: "a", DefaultPassword: secret, InboundIDs: f.ids(inbound.Trojan, inbound.Naive, inbound.TUIC, inbound.VLESS),
		Credentials: []user.CredentialInput{
			{InboundID: f.inbounds[inbound.TUIC], UUID: uuidA},
			{InboundID: f.inbounds[inbound.VLESS], UUID: uuidA},
		}}); err != nil {
		t.Fatal(err)
	}
	applies := f.tx.applies

	// 以密码认人的协议：同样的密码冲突。
	_, err := f.svc.Create(ctx, user.Input{Name: "b", DefaultPassword: secret, InboundIDs: f.ids(inbound.Trojan)})
	var ce *user.ConflictError
	if !errors.As(err, &ce) || !strings.Contains(ce.Msg, "password") || strings.Contains(ce.Msg, secret) {
		t.Fatalf("same Trojan password: err = %v, want a ConflictError about the password without repeating it", err)
	}
	// UUID 冲突，VLESS 与 TUIC 都是。
	for _, p := range []inbound.Protocol{inbound.VLESS, inbound.TUIC} {
		_, err = f.svc.Create(ctx, user.Input{Name: "b", InboundIDs: f.ids(p), Credentials: []user.CredentialInput{{InboundID: f.inbounds[p], UUID: uuidA}}})
		if !errors.As(err, &ce) || !strings.Contains(ce.Msg, "UUID") {
			t.Fatalf("same %s uuid: err = %v, want a ConflictError about the UUID", p, err)
		}
	}
	// 冲突整体回滚：用户没有建出来，也没有 Apply。
	if f.tx.applies != applies {
		t.Error("a rejected request still applied the config")
	}
	if users, _ := f.svc.List(ctx); len(users) != 1 {
		t.Errorf("users = %d, want only the first one", len(users))
	}

	// Naive 靠用户名认人、TUIC 的密码不是认人的依据：同样的密码不冲突。
	if _, err := f.svc.Create(ctx, user.Input{Name: "c", DefaultPassword: secret, InboundIDs: f.ids(inbound.Naive, inbound.TUIC)}); err != nil {
		t.Errorf("same Naive/TUIC password: %v", err)
	}
}

func TestUpdateCredentials(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u, err := f.svc.Create(ctx, user.Input{Name: "a", InboundIDs: f.ids(inbound.VLESS, inbound.Trojan, inbound.TUIC)})
	if err != nil {
		t.Fatal(err)
	}
	before := bindingsByInbound(t, f)
	tuic, trojan, vless := f.inbounds[inbound.TUIC], f.inbounds[inbound.Trojan], f.inbounds[inbound.VLESS]

	// 替换 Trojan 的密码、只换 TUIC 的 UUID（它的密码保持）；VLESS 没有手填，保持；
	// 默认密码只给这次新绑定的 AnyTLS，已有的 Trojan 不受它影响。
	_, err = f.svc.Update(ctx, u.ID, user.Input{
		Name: "a", DefaultPassword: secret, InboundIDs: f.ids(inbound.VLESS, inbound.Trojan, inbound.TUIC, inbound.AnyTLS),
		Credentials: []user.CredentialInput{
			{InboundID: trojan, Password: otherPass},
			{InboundID: tuic, UUID: uuidB},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	after := bindingsByInbound(t, f)
	if after[vless] != before[vless] {
		t.Errorf("VLESS credential changed without being asked: %+v -> %+v", before[vless], after[vless])
	}
	if after[trojan] != (user.Credential{Password: otherPass}) {
		t.Errorf("Trojan credential = %+v, want the typed password", after[trojan])
	}
	if want := (user.Credential{UUID: uuidB, Password: before[tuic].Password}); after[tuic] != want {
		t.Errorf("TUIC credential = %+v, want %+v (uuid replaced, password kept)", after[tuic], want)
	}
	if after[f.inbounds[inbound.AnyTLS]].Password != secret {
		t.Errorf("new AnyTLS password = %q, want the default password", after[f.inbounds[inbound.AnyTLS]].Password)
	}

	// 不带手填的编辑不动任何凭据，哪怕带着默认密码。
	again := bindingsByInbound(t, f)
	if _, err := f.svc.Update(ctx, u.ID, user.Input{Name: "a2", DefaultPassword: otherPass, InboundIDs: f.ids(inbound.VLESS, inbound.Trojan, inbound.TUIC, inbound.AnyTLS)}); err != nil {
		t.Fatal(err)
	}
	for id, c := range bindingsByInbound(t, f) {
		if c != again[id] {
			t.Errorf("inbound %d credential changed by an edit that typed nothing: %+v -> %+v", id, again[id], c)
		}
	}
}

func TestUpdateCredentialConflictRollsBack(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.Create(ctx, user.Input{Name: "a", DefaultPassword: secret, InboundIDs: f.ids(inbound.Trojan)}); err != nil {
		t.Fatal(err)
	}
	b, err := f.svc.Create(ctx, user.Input{Name: "b", InboundIDs: f.ids(inbound.Trojan, inbound.VLESS)})
	if err != nil {
		t.Fatal(err)
	}
	before := bindingsByInbound(t, f)
	applies := f.tx.applies

	_, err = f.svc.Update(ctx, b.ID, user.Input{
		Name: "renamed", InboundIDs: f.ids(inbound.Trojan, inbound.VLESS),
		Credentials: []user.CredentialInput{
			{InboundID: f.inbounds[inbound.VLESS], UUID: uuidA},       // 合法
			{InboundID: f.inbounds[inbound.Trojan], Password: secret}, // 与 a 撞上
		},
	})
	var ce *user.ConflictError
	if !errors.As(err, &ce) {
		t.Fatalf("err = %v, want *ConflictError", err)
	}
	if f.tx.applies != applies {
		t.Error("a rejected request still applied the config")
	}
	if got, _ := f.svc.Get(ctx, b.ID); got.Name != "b" {
		t.Errorf("name = %q, want the rejected edit not to apply", got.Name)
	}
	after := bindingsByInbound(t, f)
	for id, c := range before {
		if after[id] != c {
			t.Errorf("inbound %d credential changed by a rejected edit: %+v -> %+v", id, c, after[id])
		}
	}
}
