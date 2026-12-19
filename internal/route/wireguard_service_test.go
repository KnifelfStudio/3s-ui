package route_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/KnifelfStudio/cantabox/internal/route"
	"github.com/KnifelfStudio/cantabox/internal/secret"
	"github.com/KnifelfStudio/cantabox/internal/store"
)

const (
	wgPrivateKey = "CIx8DPBbVxHJx5TFsQikiK1uQTRQKCn/M2yGXrZjB3I="
	wgPublicKey  = "LusiDhPVXTGWcXdfcFL4WznZxhdjmNeS/YPAeDT2Lno="
	wgPeerKey    = "bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wPfgyo="
	otherKey     = "eCtXsJZ27+4PbhDkHnB923tkUn2Gj59wZw5wFA75MnU="
)

func wgOutbound(tag, key string) route.Outbound {
	return route.Outbound{Tag: tag, Type: route.WireGuard, Options: route.Options{
		Server: "engage.cloudflareclient.com", Port: 2408, Address: []string{"172.16.0.2/32"}, PrivateKey: key, PeerPublicKey: wgPeerKey}}
}

// rawRow 是库里这一行的原样内容：私钥不能以任何形式出现在 options 里。
func rawRow(t *testing.T, db *store.DB, id int64) (options, sealed string) {
	t.Helper()
	if err := db.QueryRowContext(context.Background(), "SELECT options, sealed_key FROM outbounds WHERE id = ?", id).Scan(&options, &sealed); err != nil {
		t.Fatal(err)
	}
	return options, sealed
}

func TestWireGuardKeyIsSealed(t *testing.T) {
	ctx := context.Background()
	svc, tx := newService(t)
	box := testBox(t)

	created := mustCreate(t, svc, wgOutbound("warp", wgPrivateKey))
	// 响应里没有私钥，只有由它算出的公钥（即"已设置"）。
	if created.Options.PrivateKey != "" || created.Options.PublicKey != wgPublicKey || created.SealedKey == "" {
		t.Fatalf("created = %+v", created)
	}
	if b, _ := json.Marshal(created); strings.Contains(string(b), wgPrivateKey) || strings.Contains(string(b), created.SealedKey) {
		t.Errorf("JSON of the outbound carries the key: %s", b)
	}
	options, sealed := rawRow(t, tx.db, created.ID)
	if strings.Contains(options, wgPrivateKey) || strings.Contains(options, "private_key") || sealed == "" || strings.Contains(sealed, wgPrivateKey) {
		t.Errorf("row = %s / %s", options, sealed)
	}
	got, err := svc.Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if key, err := route.OpenPrivateKey(box, got); err != nil || key != wgPrivateKey {
		t.Errorf("OpenPrivateKey = %q, %v", key, err)
	}

	// 编辑时私钥留空即保持原值（改了 MTU，密文与公钥不变）。
	edit := wgOutbound("warp", "")
	edit.Options.MTU = 1420
	updated, err := svc.Update(ctx, created.ID, edit)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Options.PublicKey != wgPublicKey || updated.Options.MTU != 1420 {
		t.Errorf("updated = %+v", updated.Options)
	}
	if _, s := rawRow(t, tx.db, created.ID); s != sealed {
		t.Error("an empty private key replaced the stored one")
	}
	// 填了新私钥就换掉。
	updated, err = svc.Update(ctx, created.ID, wgOutbound("warp", otherKey))
	if err != nil {
		t.Fatal(err)
	}
	got, _ = svc.Get(ctx, created.ID)
	if key, _ := route.OpenPrivateKey(box, got); key != otherKey || updated.Options.PublicKey == wgPublicKey || updated.Options.PrivateKey != "" {
		t.Errorf("after replacing the key: %q %+v", key, updated.Options)
	}

	// 别的主密钥、没有主密钥都打不开。
	otherBox, _ := secret.New([]byte(strings.Repeat("x", secret.KeySize)))
	if _, err := route.OpenPrivateKey(otherBox, got); err == nil {
		t.Error("opened with another secret key")
	}
	if _, err := route.OpenPrivateKey(nil, got); err == nil {
		t.Error("opened without a secret box")
	}

	// 换成别的类型后密文清掉；从别的类型换成 WireGuard 必须给私钥。
	if _, err := svc.Update(ctx, created.ID, route.Outbound{Tag: "warp", Type: route.Direct}); err != nil {
		t.Fatal(err)
	}
	if _, s := rawRow(t, tx.db, created.ID); s != "" {
		t.Errorf("sealed key kept after the type changed: %q", s)
	}
	if _, err := svc.Update(ctx, created.ID, wgOutbound("warp", "")); !isInput(err, "private_key is required") {
		t.Errorf("switch to wireguard without a key = %v", err)
	}
	if _, err := svc.Create(ctx, wgOutbound("wg2", "")); !isInput(err, "private_key is required") {
		t.Errorf("create without a key = %v", err)
	}
}

func isInput(err error, frag string) bool {
	var ie *route.InputError
	return errors.As(err, &ie) && strings.Contains(ie.Msg, frag)
}

// WireGuard 出站就是普通的出站：分组、路由规则、兜底都能引用它，被引用时同样删不掉、改不了名。
func TestWireGuardIsReferencedLikeAnyOutbound(t *testing.T) {
	ctx := context.Background()
	outs, rules, _, _ := newRouteServices(t)
	w := mustCreate(t, outs, wgOutbound("warp", wgPrivateKey))
	mustCreate(t, outs, route.Outbound{Tag: "pick", Type: route.Selector, Options: route.Options{Members: []string{"warp", "direct"}}})
	if _, err := rules.Create(ctx, route.Rule{Name: "ai", Match: route.Match{DomainSuffix: []string{"openai.com"}}, Action: route.ActionRoute, Outbound: "warp"}); err != nil {
		t.Fatal(err)
	}
	if _, err := rules.UpdateSettings(ctx, route.Settings{Final: "warp"}); err != nil {
		t.Fatal(err)
	}
	var ce *route.ConflictError
	err := outs.Delete(ctx, w.ID)
	if !errors.As(err, &ce) || !strings.Contains(ce.Msg, `group "pick"`) || !strings.Contains(ce.Msg, `route rule 1`) || !strings.Contains(ce.Msg, "final") {
		t.Errorf("delete referenced = %v", err)
	}
	if _, err := outs.Update(ctx, w.ID, wgOutbound("warp2", "")); !errors.As(err, &ce) {
		t.Errorf("rename referenced = %v", err)
	}
}

type fakeWarp struct {
	calls []string // 收到的公钥
	reg   route.WarpRegistration
	err   error
}

func (f *fakeWarp) Register(_ context.Context, publicKey string) (route.WarpRegistration, error) {
	f.calls = append(f.calls, publicKey)
	return f.reg, f.err
}

var goodReg = route.WarpRegistration{Server: "engage.cloudflareclient.com", Port: 2408, Address: []string{"172.16.0.2/32", "2606:4700:110:8a36::2/128"},
	PeerPublicKey: wgPeerKey, Reserved: "1,2,3"}

func TestRegisterWarp(t *testing.T) {
	ctx := context.Background()
	fw := &fakeWarp{reg: goodReg}
	svc, tx := newServiceWith(t, fw)

	o, err := svc.RegisterWarp(ctx, " warp ", true)
	if err != nil {
		t.Fatal(err)
	}
	// 只有公钥发了出去，而且就是存下的私钥对应的那一把。
	if len(fw.calls) != 1 || fw.calls[0] != o.Options.PublicKey || o.Options.PrivateKey != "" {
		t.Fatalf("calls = %v, outbound = %+v", fw.calls, o.Options)
	}
	if o.Tag != "warp" || o.Type != route.WireGuard || o.Options.Server != goodReg.Server || o.Options.Reserved != "1,2,3" || len(o.Options.Address) != 2 || o.Options.MTU != 1280 {
		t.Errorf("outbound = %+v", o)
	}
	got, _ := svc.Get(ctx, o.ID)
	key, err := route.OpenPrivateKey(testBox(t), got)
	if err != nil || key == "" || strings.Contains(fw.calls[0], key) {
		t.Errorf("stored key = %q, %v", key, err)
	}
	if tx.applied != 1 {
		t.Errorf("applied %d times", tx.applied)
	}

	// 联网之前能查的先查：没同意条款、tag 不合格或重复都不去注册。
	for name, tt := range map[string]struct {
		tag   string
		terms bool
		check func(error) bool
	}{
		"terms not accepted": {"w2", false, func(err error) bool { return isInput(err, "terms") }},
		"bad tag":            {"W 2", true, func(err error) bool { return isInput(err, "tag must be") }},
		"reserved tag":       {"direct", true, func(err error) bool { return isInput(err, "reserved") }},
		"duplicate tag": {"warp", true, func(err error) bool {
			var ce *route.ConflictError
			return errors.As(err, &ce)
		}},
	} {
		if _, err := svc.RegisterWarp(ctx, tt.tag, tt.terms); !tt.check(err) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if len(fw.calls) != 1 {
		t.Errorf("registered %d times, want only the first", len(fw.calls))
	}

	// 注册客户端的错误原样交出去；它给的值过不了校验算"格式变了"。都不留下出站。
	fw.err = &route.WarpError{Kind: route.WarpRejected, Msg: "429 Too Many Requests"}
	var we *route.WarpError
	if _, err := svc.RegisterWarp(ctx, "w3", true); !errors.As(err, &we) || we.Kind != route.WarpRejected {
		t.Errorf("rejected = %v", err)
	}
	fw.err, fw.reg.PeerPublicKey = nil, "not-a-key"
	if _, err := svc.RegisterWarp(ctx, "w3", true); !errors.As(err, &we) || we.Kind != route.WarpBadResponse || !strings.Contains(we.Msg, "peer_public_key") {
		t.Errorf("bad response = %v", err)
	}
	if list, _ := svc.List(ctx); len(list) != 1 {
		t.Errorf("failed registrations left outbounds: %+v", list)
	}

	// 没有注册客户端时一键注册不可用（手动建 WireGuard 出站照常）。
	plain, _ := newService(t)
	if _, err := plain.RegisterWarp(ctx, "warp", true); err == nil {
		t.Error("RegisterWarp without a registrar succeeded")
	}
}
