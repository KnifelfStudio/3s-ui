package core

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/route"
	"github.com/KnifelfStudio/cantabox/internal/rules"
	"github.com/KnifelfStudio/cantabox/internal/secret"
	"github.com/KnifelfStudio/cantabox/internal/store"
)

const (
	wgKey  = "CIx8DPBbVxHJx5TFsQikiK1uQTRQKCn/M2yGXrZjB3I="
	wgPeer = "bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wPfgyo="
)

func wgBox(t *testing.T, fill byte) *secret.Box {
	t.Helper()
	box, err := secret.New(bytes.Repeat([]byte{fill}, secret.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	return box
}

// createWireGuard 经真实的 route.Service 建出站（私钥要被它加密后才落库），核心是假的。
func createWireGuard(t *testing.T, db *store.DB, box *secret.Box, list ...route.Outbound) {
	t.Helper()
	svc, err := route.NewService(route.Config{Store: store.NewOutbounds(db), Tx: dbTx{db}, Secrets: box})
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range list {
		if _, err := svc.Create(context.Background(), o); err != nil {
			t.Fatalf("%s: %v", o.Tag, err)
		}
	}
}

var wgOutbounds = []route.Outbound{
	{Tag: "warp", Type: route.WireGuard, Options: route.Options{Server: "engage.cloudflareclient.com", Port: 2408,
		Address: []string{"172.16.0.2/32", "2606:4700:110:8a36::2/128"}, PrivateKey: wgKey, PeerPublicKey: wgPeer, Reserved: "AQID"}},
	{Tag: "wg-home", Type: route.WireGuard, Options: route.Options{Server: "203.0.113.7", Port: 51820,
		Address: []string{"10.8.0.2/24"}, PrivateKey: wgKey, PeerPublicKey: wgPeer, AllowedIPs: []string{"10.8.0.0/24"}, MTU: 1420}},
	{Tag: "pick", Type: route.Selector, Options: route.Options{Members: []string{"warp", "wg-home", "direct"}, Default: "warp"}},
	{Tag: "chain", Type: route.SOCKS, Options: route.Options{Server: "127.0.0.1", Port: 1080, Detour: "warp"}},
}

func buildWGDoc(t *testing.T, b Builder, db *store.DB) (out []byte, doc struct {
	Endpoints []map[string]any `json:"endpoints"`
	Outbounds []map[string]any `json:"outbounds"`
}) {
	t.Helper()
	out, err := b.Build(context.Background(), db, Features{})
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	return out, doc
}

func TestBuilderWireGuard(t *testing.T) {
	db := newBuilderDB(t)
	box := wgBox(t, 1)
	createWireGuard(t, db, box, wgOutbounds...)
	_, doc := buildWGDoc(t, NewBuilder(slog.New(slog.DiscardHandler), rules.Cache{}, box), db)

	// WireGuard 在 endpoints 里，不在 outbounds 里；私钥是解密后的明文，reserved 是三个数。
	want := []map[string]any{
		{"type": "wireguard", "tag": "warp", "address": []any{"172.16.0.2/32", "2606:4700:110:8a36::2/128"}, "private_key": wgKey, "mtu": 1280.0,
			"peers": []any{map[string]any{"address": "engage.cloudflareclient.com", "port": 2408.0, "public_key": wgPeer,
				"allowed_ips": []any{"0.0.0.0/0", "::/0"}, "reserved": []any{1.0, 2.0, 3.0}}}},
		{"type": "wireguard", "tag": "wg-home", "address": []any{"10.8.0.2/24"}, "private_key": wgKey, "mtu": 1420.0,
			"peers": []any{map[string]any{"address": "203.0.113.7", "port": 51820.0, "public_key": wgPeer, "allowed_ips": []any{"10.8.0.0/24"}}}},
	}
	if !reflect.DeepEqual(doc.Endpoints, want) {
		t.Errorf("endpoints = %v\nwant        %v", doc.Endpoints, want)
	}
	var tags []string
	for _, o := range doc.Outbounds {
		tags = append(tags, o["tag"].(string))
	}
	if !reflect.DeepEqual(tags, []string{"direct", "pick", "chain"}) {
		t.Errorf("outbounds = %v", tags)
	}
	// 分组成员与 detour 照常按 tag 引用 endpoint。
	if doc.Outbounds[1]["outbounds"].([]any)[0] != "warp" || doc.Outbounds[2]["detour"] != "warp" {
		t.Errorf("references = %v", doc.Outbounds)
	}
}

// 没有 WireGuard 出站时配置里没有 endpoints 一节，与 5.4 之前逐字节相同；建了再删掉也回到原样。
func TestBuilderWithoutWireGuardIsUnchanged(t *testing.T) {
	ctx := context.Background()
	db := newBuilderDB(t)
	seedOutbounds(t, db, allOutbounds)
	before, err := Builder{}.Build(ctx, db, Features{})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(before, []byte(`"endpoints"`)) {
		t.Fatalf("a config without WireGuard has endpoints:\n%s", before)
	}
	box := wgBox(t, 1)
	createWireGuard(t, db, box, wgOutbounds[0])
	if with, _ := (Builder{secrets: box}).Build(ctx, db, Features{}); !bytes.Contains(with, []byte(`"endpoints"`)) {
		t.Fatalf("no endpoints:\n%s", with)
	}
	list, _ := store.NewOutbounds(db).List(ctx)
	if err := store.NewOutbounds(db).Delete(ctx, list[len(list)-1].ID); err != nil {
		t.Fatal(err)
	}
	if after, _ := (Builder{}).Build(ctx, db, Features{}); !bytes.Equal(after, before) {
		t.Errorf("config changed:\n%s\nwant\n%s", after, before)
	}
}

// 私钥解不开（主密钥换了）时 endpoint 仍在、引用它的配置照常能启动，只是私钥是全零（握手不会成功）；警告只记一次，恢复时记一条。
func TestBuilderWireGuardUnusableKey(t *testing.T) {
	db := newBuilderDB(t)
	createWireGuard(t, db, wgBox(t, 1), wgOutbounds[0])
	var logs bytes.Buffer
	b := NewBuilder(slog.New(slog.NewTextHandler(&logs, nil)), rules.Cache{}, wgBox(t, 2))
	for range 2 {
		out, doc := buildWGDoc(t, b, db)
		if len(doc.Endpoints) != 1 || doc.Endpoints[0]["private_key"] != unusableKey || bytes.Contains(out, []byte(wgKey)) {
			t.Fatalf("endpoints = %v", doc.Endpoints)
		}
	}
	if n := strings.Count(logs.String(), "level=WARN"); n != 1 || !strings.Contains(logs.String(), "outbound=warp") {
		t.Errorf("logs = %s", logs.String())
	}
	b.secrets = wgBox(t, 1)
	if _, doc := buildWGDoc(t, b, db); doc.Endpoints[0]["private_key"] != wgKey || !strings.Contains(logs.String(), "has its private key again") {
		t.Errorf("after the key matches again: %v\n%s", doc.Endpoints, logs.String())
	}
	if strings.Contains(logs.String(), wgKey) {
		t.Error("the private key is in the log")
	}
}

// 真实核心要带 with_wireguard（make core 现在带上它）才认 WireGuard endpoint；没有就跳过。
func TestBuilderWireGuardPassesRealSingBoxCheck(t *testing.T) {
	bin := realSingBox(t)
	if v, _ := exec.Command(bin, "version").Output(); !strings.Contains(string(v), "with_wireguard") {
		t.Skip("the real sing-box is built without with_wireguard; rebuild it with `make core`")
	}
	db := newBuilderDB(t)
	box := wgBox(t, 1)
	createWireGuard(t, db, box, wgOutbounds...)
	seedRules(t, db, []route.Rule{on(route.Rule{Action: route.ActionRoute, Outbound: "warp", Match: route.Match{DomainSuffix: []string{"openai.com"}}})})
	if err := store.NewRouteRules(db).SetFinal(context.Background(), "pick"); err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string]Builder{"real key": NewBuilder(slog.New(slog.DiscardHandler), rules.Cache{}, box), "unusable key": {}} {
		out, err := b.Build(context.Background(), db, Features{})
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, out, 0o600); err != nil {
			t.Fatal(err)
		}
		if b, err := exec.Command(bin, "check", "-c", path, "--disable-color").CombinedOutput(); err != nil {
			t.Fatalf("%s: sing-box check rejected the config: %v\n%s\n%s", name, err, b, out)
		}
	}
}
