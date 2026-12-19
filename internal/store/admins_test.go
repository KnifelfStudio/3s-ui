package store

import (
	"context"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/auth"
)

func newAdmins(t *testing.T) *Admins {
	t.Helper()
	a := NewAdmins(newTestDB(t))
	if err := a.Save(context.Background(), auth.Admin{Username: "admin", PasswordHash: "h1"}); err != nil {
		t.Fatal(err)
	}
	return a
}

func mustGet(t *testing.T, a *Admins) auth.Admin {
	t.Helper()
	admin, ok, err := a.Get(context.Background())
	if err != nil || !ok {
		t.Fatalf("Get = %v, %v", ok, err)
	}
	return admin
}

// ClaimTOTPStep 是"比较并写入"：只有严格更大的步才成功。这是防重放的底线，逐个边界测一遍。
func TestClaimTOTPStep(t *testing.T) {
	ctx := context.Background()
	a := newAdmins(t)

	steps := []struct {
		claim int64
		want  bool
	}{
		{100, true},
		{100, false}, // 同一步：重放
		{99, false},  // 更早的步
		{101, true},
		{50, false},
		{102, true},
	}
	for _, s := range steps {
		got, err := a.ClaimTOTPStep(ctx, s.claim)
		if err != nil || got != s.want {
			t.Fatalf("ClaimTOTPStep(%d) = %v, %v; want %v", s.claim, got, err, s.want)
		}
	}
	if got := mustGet(t, a).TOTP.LastStep; got != 102 {
		t.Errorf("LastStep = %d, want 102", got)
	}
}

// 两步验证状态与用户名/密码互不干扰：Save 不覆盖 TOTP（改密码用的是读到的旧快照），SetTOTP 不动密码。
func TestTOTPStateIsIndependentOfCredentials(t *testing.T) {
	ctx := context.Background()
	a := newAdmins(t)

	if got := mustGet(t, a).TOTP; got != (auth.TOTP{}) {
		t.Fatalf("fresh admin TOTP = %+v, want the zero value", got)
	}
	on := auth.TOTP{Secret: "JBSWY3DPEHPK3PXP", Enabled: true, LastStep: 7}
	if err := a.SetTOTP(ctx, on); err != nil {
		t.Fatal(err)
	}
	stale := auth.Admin{Username: "boss", PasswordHash: "h2"} // 没带 TOTP 的快照
	if err := a.Save(ctx, stale); err != nil {
		t.Fatal(err)
	}
	got := mustGet(t, a)
	if got.TOTP != on || got.Username != "boss" || got.PasswordHash != "h2" {
		t.Errorf("after Save of a stale snapshot: %+v, want TOTP %+v preserved and the new credentials", got, on)
	}

	if err := a.SetTOTP(ctx, auth.TOTP{}); err != nil {
		t.Fatal(err)
	}
	got = mustGet(t, a)
	if got.TOTP != (auth.TOTP{}) || got.PasswordHash != "h2" {
		t.Errorf("after clearing: %+v", got)
	}
}
