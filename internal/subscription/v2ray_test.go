package subscription

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/share"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

// v2ray：每个节点一行分享链接，与 share.Build 逐字相同，整体 base64；Snell 跳过；没有节点时是空的。
func TestV2Ray(t *testing.T) {
	node := func(name string, p inbound.Protocol) share.Node {
		return share.Node{
			Inbound: inbound.Inbound{Name: name, Protocol: p, Port: 443},
			Host:    "n.example.com",
			Account: share.Account{Credential: user.Credential{Password: "pw", UUID: "11111111-1111-1111-1111-111111111111"}},
		}
	}
	nodes := []share.Node{node("hy2", inbound.Hysteria2), node("vless", inbound.VLESS)}
	for _, n := range nodes {
		if r := (v2ray{}).Unsupported(n); r != "" {
			t.Errorf("%s unsupported: %s", n.Inbound.Name, r)
		}
	}
	if (v2ray{}).Unsupported(node("snell", inbound.Snell)) == "" {
		t.Error("snell should be skipped")
	}

	body, err := v2ray{}.Render(Profile{Nodes: nodes})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.StdEncoding.DecodeString(string(body))
	if err != nil {
		t.Fatalf("body is not base64: %v", err)
	}
	lines := strings.Split(string(raw), "\n")
	if len(lines) != len(nodes) {
		t.Fatalf("lines = %q", lines)
	}
	for i, n := range nodes {
		if want, _ := share.Build(n); lines[i] != want {
			t.Errorf("line %d = %q, want %q", i, lines[i], want)
		}
	}

	if body, err := (v2ray{}).Render(Profile{}); err != nil || len(body) != 0 {
		t.Errorf("empty profile = %q, %v", body, err)
	}
}
