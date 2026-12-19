package app

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/conns"
	"github.com/KnifelfStudio/cantabox/internal/core"
	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/store"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

func TestEnsureClashAPI(t *testing.T) {
	ctx := context.Background()
	s := newInboundStack(t, "")
	kv := store.NewSettings(s.db)
	port, err := ensureClashAPI(ctx, s.db, 28080)
	if err != nil || port == 28080 || port < randomPortLow || port > randomPortHigh {
		t.Fatalf("port = %d, %v", port, err)
	}
	secret, err := kv.Get(ctx, core.SettingClashAPISecret)
	if err != nil || len(secret) != 32 {
		t.Fatalf("secret = %q, %v", secret, err)
	}
	// 端口与密钥都沿用：变了配置就变了，核心要白白重启。
	again, err := ensureClashAPI(ctx, s.db, 28080)
	if err != nil || again != port {
		t.Errorf("second call = %d, %v; want %d", again, err, port)
	}
	if v, _ := kv.Get(ctx, core.SettingClashAPISecret); v != secret {
		t.Error("the secret changed on the second call")
	}
	// 与面板自己的端口撞上就重选（统计端口已在 TestEnsureStatsPort 里覆盖同一个 ensurePort）。
	if p, err := ensureClashAPI(ctx, s.db, port); err != nil || p == port {
		t.Errorf("with the stored port reserved: %d, %v", p, err)
	}
}

// 验收：真实核心 + 两个真实客户端各开一条长连接，列表里有它们、认得出用户与来源；断开一条后它在客户端那一侧结束，另一条不受影响。
func TestConnectionsAgainstRealSingBox(t *testing.T) {
	ctx := context.Background()
	bin := realSingBox(t)
	s := newInboundStack(t, bin)
	if _, err := ensureClashAPI(ctx, s.db, 28080); err != nil {
		t.Fatal(err)
	}
	if err := s.mgr.Start(ctx); err != nil {
		t.Fatalf("start core: %v", err)
	}
	if !s.mgr.Status(ctx).Features.ClashAPI {
		t.Skip("the sing-box at .tools was built without with_clash_api (run `make core`)")
	}
	users, err := newUserService(s.db, s.mgr, nil)
	if err != nil {
		t.Fatal(err)
	}
	in, err := s.svc.Create(ctx, inbound.Inbound{Name: "m", Protocol: inbound.VMess})
	if err != nil {
		t.Fatal(err)
	}
	alice, err := users.Create(ctx, user.Input{Name: "alice", InboundIDs: []int64{in.ID}})
	if err != nil {
		t.Fatal(err)
	}
	bob, err := users.Create(ctx, user.Input{Name: "bob", InboundIDs: []int64{in.ID}})
	if err != nil {
		t.Fatal(err)
	}
	bindings, err := store.NewUsers(s.db).ActiveBindings(ctx)
	if err != nil || len(bindings) != 2 {
		t.Fatalf("bindings = %+v, %v", bindings, err)
	}
	uuidOf := map[int64]string{}
	for _, b := range bindings {
		uuidOf[b.UserID] = b.UUID
	}
	dialEventually(t, fmt.Sprintf("127.0.0.1:%d", in.Port))

	// 每个用户一个客户端：本地 mixed 入站 → 面板的 VMess 入站。
	client := func(uuid string) int {
		t.Helper()
		port := freeTCPPort(t)
		cfg := fmt.Sprintf(`{"log":{"level":"warn"},
 "inbounds":[{"type":"mixed","listen":"127.0.0.1","listen_port":%d}],
 "outbounds":[{"type":"vmess","server":"127.0.0.1","server_port":%d,"uuid":%q,"security":"auto"}]}`, port, in.Port, uuid)
		path := filepath.Join(t.TempDir(), "client.json")
		if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(bin, "run", "-c", path)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		dialEventually(t, fmt.Sprintf("127.0.0.1:%d", port))
		return port
	}
	alicePort, bobPort := client(uuidOf[alice.ID]), client(uuidOf[bob.ID])

	// 源站先回一行，然后一直不结束响应：连接保持打开，直到被断开。
	release := make(chan struct{})
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("hello\n"))
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer origin.Close()
	defer close(release)

	// open 经某个客户端打开一条长连接，读到第一行后把还没读完的响应体交回来。
	open := func(port int) *bufio.Reader {
		t.Helper()
		proxy, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", port))
		hc := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}}
		resp, err := hc.Get(origin.URL)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		br := bufio.NewReader(resp.Body)
		if line, err := br.ReadString('\n'); err != nil || line != "hello\n" {
			t.Fatalf("first line = %q, %v", line, err)
		}
		return br
	}
	aliceBody, bobBody := open(alicePort), open(bobPort)
	// ended 报告长连接在客户端那一侧是否在 3 秒内结束。
	ended := func(br *bufio.Reader) bool {
		done := make(chan struct{})
		go func() { _, _ = io.Copy(io.Discard, br); close(done) }()
		select {
		case <-done:
			return true
		case <-time.After(3 * time.Second):
			return false
		}
	}

	svc := conns.NewService(core.NewConnSource(s.mgr, s.users))
	byUser := func() map[int64][]conns.Conn {
		t.Helper()
		rep, err := svc.List(ctx)
		if err != nil || !rep.Available {
			t.Fatalf("List = %+v, %v", rep, err)
		}
		m := map[int64][]conns.Conn{}
		for _, c := range rep.Conns {
			m[c.UserID] = append(m[c.UserID], c)
		}
		return m
	}
	got := byUser()
	if len(got[alice.ID]) != 1 || len(got[bob.ID]) != 1 || len(got) != 2 {
		t.Fatalf("connections by user = %+v, want one each for alice and bob", got)
	}
	originHost := origin.Listener.Addr().String()
	for id, list := range got {
		c := list[0]
		if c.InboundID != in.ID || c.Source.Addr().String() != "127.0.0.1" || c.Destination != originHost || c.Network != "tcp" || c.Outbound != "direct" || c.Down == 0 {
			t.Errorf("user %d: %+v", id, c)
		}
	}

	if err := svc.Close(ctx, got[alice.ID][0].ID); err != nil {
		t.Fatal(err)
	}
	if !ended(aliceBody) {
		t.Fatal("alice's connection was not ended by Close")
	}
	after := byUser()
	if len(after[alice.ID]) != 0 || len(after[bob.ID]) != 1 {
		t.Errorf("after closing alice's: %+v", after)
	}
	if err := svc.Close(ctx, got[alice.ID][0].ID); err != conns.ErrNotFound {
		t.Errorf("closing it again = %v, want ErrNotFound", err)
	}

	if n, err := svc.CloseUser(ctx, bob.ID); err != nil || n != 1 {
		t.Fatalf("CloseUser(bob) = %d, %v", n, err)
	}
	if !ended(bobBody) {
		t.Fatal("bob's connection was not ended by CloseUser")
	}
	if rest := byUser(); len(rest) != 0 {
		t.Errorf("connections left: %+v", rest)
	}
}
