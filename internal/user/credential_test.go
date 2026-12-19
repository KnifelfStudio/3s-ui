package user

import (
	"regexp"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/inbound"
)

var uuidV4 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestNewCredential(t *testing.T) {
	tests := []struct {
		protocol     inbound.Protocol
		wantUUID     bool
		wantPassword bool
	}{
		{inbound.VLESS, true, false},
		{inbound.VMess, true, false},
		{inbound.Trojan, false, true},
		{inbound.Hysteria2, false, true},
		{inbound.TUIC, true, true},
		{inbound.AnyTLS, false, true},
		{inbound.Naive, false, true},
		{inbound.Snell, false, true},
	}
	for _, tt := range tests {
		t.Run(string(tt.protocol), func(t *testing.T) {
			c, err := NewCredential(tt.protocol)
			if err != nil {
				t.Fatal(err)
			}
			if tt.wantUUID != (c.UUID != "") || tt.wantPassword != (c.Password != "") {
				t.Fatalf("credential = %+v, want uuid=%v password=%v", c, tt.wantUUID, tt.wantPassword)
			}
			if c.UUID != "" && !uuidV4.MatchString(c.UUID) {
				t.Errorf("uuid %q is not a version 4 UUID", c.UUID)
			}
			// 密码会出现在分享链接的用户信息部分，只能含 URL 安全字符，且要有足够的熵（16 字节）。
			if c.Password != "" && !regexp.MustCompile(`^[A-Za-z0-9_-]{22}$`).MatchString(c.Password) {
				t.Errorf("password %q is not 22 URL-safe characters", c.Password)
			}
		})
	}
}

// 新增协议时漏了凭据规则，要在这里发现，而不是在用户绑定该协议的入站时。
func TestEveryProtocolHasACredentialKind(t *testing.T) {
	for _, p := range inbound.Protocols() {
		if _, err := NewCredential(p); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
}

func TestNewCredentialUnknownProtocol(t *testing.T) {
	if _, err := NewCredential("shadowsocks"); err == nil {
		t.Error("NewCredential accepted an unknown protocol")
	}
}

func TestCredentialsAreUnique(t *testing.T) {
	seen := map[string]bool{}
	for range 200 {
		c, err := NewCredential(inbound.TUIC)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range []string{c.UUID, c.Password} {
			if seen[v] {
				t.Fatalf("duplicate credential value %q", v)
			}
			seen[v] = true
		}
	}
}
