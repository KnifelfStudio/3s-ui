package core

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/store"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

// 每种协议的用户条目长什么样（字段名各协议不同），以及 VLESS 何时带 flow。
func TestRenderInboundUsers(t *testing.T) {
	cert := inbound.TLS{Mode: inbound.TLSCert, CertificatePath: "/c.pem", KeyPath: "/k.pem"}
	reality := inbound.TLS{Mode: inbound.TLSReality, Reality: &inbound.Reality{HandshakeServer: "a.example", HandshakePort: 443, ShortID: "ab", PrivateKey: "k"}}
	none := inbound.TLS{Mode: inbound.TLSNone}
	tcp, ws, grpc := inbound.Transport{Type: inbound.TransportTCP}, inbound.Transport{Type: inbound.TransportWS}, inbound.Transport{Type: inbound.TransportGRPC}
	cred := user.Credential{UUID: "11111111-2222-4333-8444-555555555555", Password: "pw"}
	const uid = "11111111-2222-4333-8444-555555555555"

	tests := []struct {
		name string
		in   inbound.Inbound
		want map[string]any
	}{
		{"vless reality tcp uses vision", inbound.Inbound{Protocol: inbound.VLESS, TLS: reality, Transport: tcp}, map[string]any{"name": "张 三", "uuid": uid, "flow": "xtls-rprx-vision"}},
		{"vless tls tcp uses vision", inbound.Inbound{Protocol: inbound.VLESS, TLS: cert, Transport: tcp}, map[string]any{"name": "张 三", "uuid": uid, "flow": "xtls-rprx-vision"}},
		{"vless tls ws has no flow", inbound.Inbound{Protocol: inbound.VLESS, TLS: cert, Transport: ws}, map[string]any{"name": "张 三", "uuid": uid}},
		{"vless reality grpc has no flow", inbound.Inbound{Protocol: inbound.VLESS, TLS: reality, Transport: grpc}, map[string]any{"name": "张 三", "uuid": uid}},
		{"vless without tls has no flow", inbound.Inbound{Protocol: inbound.VLESS, TLS: none, Transport: tcp}, map[string]any{"name": "张 三", "uuid": uid}},
		{"vmess", inbound.Inbound{Protocol: inbound.VMess, TLS: none}, map[string]any{"name": "张 三", "uuid": uid, "alterId": 0}},
		{"trojan", inbound.Inbound{Protocol: inbound.Trojan, TLS: cert}, map[string]any{"name": "张 三", "password": "pw"}},
		{"hysteria2", inbound.Inbound{Protocol: inbound.Hysteria2, TLS: cert}, map[string]any{"name": "张 三", "password": "pw"}},
		{"tuic", inbound.Inbound{Protocol: inbound.TUIC, TLS: cert}, map[string]any{"name": "张 三", "uuid": uid, "password": "pw"}},
		{"anytls", inbound.Inbound{Protocol: inbound.AnyTLS, TLS: cert}, map[string]any{"name": "张 三", "password": "pw"}},
		{"snell uses the password as userkey", inbound.Inbound{Protocol: inbound.Snell}, map[string]any{"name": "张 三", "userkey": "pw"}},
		{"naive calls the name username", inbound.Inbound{Protocol: inbound.Naive, TLS: cert}, map[string]any{"username": "张 三", "password": "pw"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.in.ID, tt.in.Port = 3, 20000
			obj, ok := renderInbound(tt.in, []user.Binding{{UserID: 5, UserName: "张 三", InboundID: 3, Credential: cred}})
			if !ok {
				t.Fatal("renderInbound: unknown protocol")
			}
			users, _ := obj["users"].([]any)
			if len(users) != 1 {
				t.Fatalf("users = %v, want exactly one", users)
			}
			// 经 JSON 往返：alterId 之类的数字在配置里就是 JSON 数字。
			var got map[string]any
			_ = json.Unmarshal([]byte(mustJSON(users[0])), &got)
			var want map[string]any
			_ = json.Unmarshal([]byte(mustJSON(tt.want)), &want)
			if !reflect.DeepEqual(got, want) {
				t.Errorf("user = %s, want %s", mustJSON(users[0]), mustJSON(tt.want))
			}
		})
	}
}

// 新增协议时漏了用户条目的渲染函数，要在这里发现，而不是在第一个用户绑定到它时 panic。
func TestEveryProtocolRendersUsers(t *testing.T) {
	for _, p := range inbound.Protocols() {
		if inboundKinds[p].user == nil {
			t.Errorf("protocol %q has no user renderer", p)
		}
	}
}

type builtUser struct {
	Name     string `json:"name"`
	Username string `json:"username"`
}

// usersByTag 返回配置里每个入站标签下的用户名称。
func usersByTag(t *testing.T, cfg []byte) map[string][]string {
	t.Helper()
	var doc struct {
		Inbounds []struct {
			Tag   string      `json:"tag"`
			Users []builtUser `json:"users"`
		} `json:"inbounds"`
	}
	if err := json.Unmarshal(cfg, &doc); err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	for _, ib := range doc.Inbounds {
		names := []string{}
		for _, u := range ib.Users {
			names = append(names, u.Name+u.Username)
		}
		out[ib.Tag] = names
	}
	return out
}

// 新增、停用、再启用、删除用户之后，生成的配置里用户列表随之变化（验收标准）。
func TestBuilderFollowsUsers(t *testing.T) {
	ctx := context.Background()
	db := newBuilderDB(t)
	inbounds, users := store.NewInbounds(db), store.NewUsers(db)
	mk := func(name string, p inbound.Protocol, port int) inbound.Inbound {
		in := inbound.Inbound{Name: name, Protocol: p, Port: port}
		if p == inbound.Naive {
			in.TLS = inbound.TLS{Mode: inbound.TLSCert, CertificatePath: "/c.pem", KeyPath: "/k.pem"}
		}
		in = normalized(t, in)
		in.ID = 0
		c, err := inbounds.Create(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	vless, naive := mk("v", inbound.VLESS, 20001), mk("n", inbound.Naive, 20002)
	addUser := func(name string, ids ...inbound.Inbound) user.User {
		u, err := users.Create(ctx, user.User{Name: name, Enabled: true, SubToken: "tok-" + name, CreatedAt: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		for _, in := range ids {
			c, _ := user.NewCredential(in.Protocol)
			if err := users.Bind(ctx, u.ID, in.ID, c); err != nil {
				t.Fatal(err)
			}
		}
		return u
	}
	build := func() map[string][]string {
		t.Helper()
		b, err := Builder{}.Build(ctx, db, Features{})
		if err != nil {
			t.Fatal(err)
		}
		return usersByTag(t, b)
	}
	vt, nt := inboundTag(vless.ID), inboundTag(naive.ID)

	// 没有用户：VLESS 在，users 为空；Naive 没有用户就不输出。
	if got := build(); !reflect.DeepEqual(got, map[string][]string{vt: {}}) {
		t.Fatalf("no users: %v", got)
	}

	a := addUser("a", vless, naive)
	b := addUser("b", vless)
	// 用户按 id 排在各自入站里；Naive 有了用户才出现。
	want := map[string][]string{vt: {"a", "b"}, nt: {"a"}}
	if got := build(); !reflect.DeepEqual(got, want) {
		t.Fatalf("two users: got %v, want %v", got, want)
	}

	// 停用 a：从所有入站消失，Naive 随之不再输出；绑定还在。
	a.Enabled = false
	if err := users.Update(ctx, a); err != nil {
		t.Fatal(err)
	}
	if got, want := build(), map[string][]string{vt: {"b"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("a disabled: got %v, want %v", got, want)
	}

	a.Enabled = true
	if err := users.Update(ctx, a); err != nil {
		t.Fatal(err)
	}
	if got := build(); !reflect.DeepEqual(got, want) {
		t.Fatalf("a re-enabled: got %v, want %v", got, want)
	}

	// 删除用户：他的凭据随之消失，其他用户不受影响。
	if err := users.Delete(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	if got, want := build(), map[string][]string{vt: {"a"}, nt: {"a"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("b deleted: got %v, want %v", got, want)
	}
	if err := users.Delete(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if got, want := build(), map[string][]string{vt: {}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("all deleted: got %v, want %v", got, want)
	}
}

// 相同的数据库状态必须生成逐字节相同的配置，与用户的插入顺序无关（否则 Apply 会白白重启核心）。
func TestBuilderUsersAreDeterministic(t *testing.T) {
	ctx := context.Background()
	db := newBuilderDB(t)
	in := normalized(t, inbound.Inbound{Name: "v", Protocol: inbound.Trojan, Port: 20001, TLS: inbound.TLS{Mode: inbound.TLSCert, CertificatePath: "/c", KeyPath: "/k"}})
	in.ID = 0
	created, err := store.NewInbounds(db).Create(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	users := store.NewUsers(db)
	var ids []int64
	for _, n := range []string{"a", "b", "c"} { // 名称与 id 同序：用户按 id 排，不是按名称
		u, _ := users.Create(ctx, user.User{Name: n, Enabled: true, SubToken: n, CreatedAt: time.Now()})
		ids = append(ids, u.ID)
	}
	for _, i := range []int{2, 0, 1} { // 乱序绑定
		if err := users.Bind(ctx, ids[i], created.ID, user.Credential{Password: "p"}); err != nil {
			t.Fatal(err)
		}
	}
	first, _ := Builder{}.Build(ctx, db, Features{})
	second, _ := Builder{}.Build(ctx, db, Features{})
	if string(first) != string(second) {
		t.Error("Build is not deterministic")
	}
	want := []string{"a", "b", "c"}
	if got := usersByTag(t, first)[inboundTag(created.ID)]; !reflect.DeepEqual(got, want) {
		t.Errorf("users = %v, want id order %v", got, want)
	}
}
