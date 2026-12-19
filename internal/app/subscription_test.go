package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/rules"
	"github.com/KnifelfStudio/cantabox/internal/settings"
	"github.com/KnifelfStudio/cantabox/internal/store"
	"github.com/KnifelfStudio/cantabox/internal/subscription"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

// subscriptionStack 是真实的 SQLite 与入站、用户、设置、订阅服务，组装方式同 Run；有一个绑定了 VLESS 入站的用户。
type subscriptionStack struct {
	*inboundStack
	users  *user.Service
	subs   *subscription.Service
	table  *rules.Service
	cache  rules.Cache
	userID int64
}

func newSubscriptionStack(t *testing.T) *subscriptionStack {
	t.Helper()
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
		t.Fatal(err)
	}
	panelHTTPS, err := newPanelHTTPS(s.db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	// 没有证书，面板在 80 端口：订阅地址是 http://<基础域名>，默认端口不带。
	settingsSvc, err := newSettingsService(s.db, settingsRuntime{panelHTTPS: panelHTTPS, activePort: 80})
	if err != nil {
		t.Fatal(err)
	}
	cache := rules.Cache{Dir: filepath.Join(s.cfg.DataDir, "rules")}
	table, err := newSubRuleService(s.db)
	if err != nil {
		t.Fatal(err)
	}
	subs, err := newSubscriptionService(s.db, settingsSvc, cache, table, nil)
	if err != nil {
		t.Fatal(err)
	}
	return &subscriptionStack{inboundStack: s, users: users, subs: subs, table: table, cache: cache, userID: u.ID}
}

func (s *subscriptionStack) token(t *testing.T) string {
	t.Helper()
	got, err := store.NewUsers(s.db).Get(context.Background(), s.userID)
	if err != nil {
		t.Fatal(err)
	}
	return got.SubToken
}

// render 拉一次订阅，规则集路径与 HTTP 层给的相同。
func (s *subscriptionStack) render(tok, format string) (string, error) {
	res, err := s.subs.Render(context.Background(), subscription.Request{
		Token: tok, Host: "sub.example.com", Format: format, RuleSetPath: "/sub/" + tok + "/rules/",
	})
	return string(res.Body), err
}

// 验收（真实的 store 与各 service 串起来）：新建用户的令牌就能拉到订阅；重置后旧令牌立即 404、新令牌可用；
// 管理员停用后同样 404；订阅地址的前缀跟着设置里的面板对外地址走。
func TestSubscriptionEndToEnd(t *testing.T) {
	ctx := context.Background()
	st := newSubscriptionStack(t)
	s, users, subs, u := st.inboundStack, st.users, st.subs, user.User{ID: st.userID}
	token := func() string { return st.token(t) }
	render := func(tok string) (string, error) { return st.render(tok, "sing-box") }

	old := token()
	body, err := render(old)
	if err != nil || !strings.Contains(body, `"type": "vless"`) || !strings.Contains(body, `"server": "sub.example.com"`) {
		t.Fatalf("subscription = %q, %v", body, err)
	}

	if err := subs.Reset(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := render(old); !errors.Is(err, subscription.ErrNotFound) {
		t.Errorf("old token after reset: %v, want ErrNotFound", err)
	}
	fresh := token()
	if got, err := render(fresh); err != nil || got != body {
		t.Errorf("new token = %q, %v; want the same nodes as before", got, err)
	}

	if _, err := users.SetEnabled(ctx, u.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := render(fresh); !errors.Is(err, subscription.ErrNotFound) {
		t.Errorf("disabled user: %v, want ErrNotFound", err)
	}

	if err := store.NewSettings(s.db).Set(ctx, settings.KeyDomain, "panel.example.com"); err != nil {
		t.Fatal(err)
	}
	urls, err := subs.URLs(ctx, "/sub/")
	if err != nil || urls[u.ID] != "http://panel.example.com/sub/"+fresh {
		t.Errorf("URLs = %v, %v", urls, err)
	}
}

// failingFetcher 模拟上游不可用。
type failingFetcher struct{}

func (failingFetcher) Fetch(context.Context, string) ([]byte, error) {
	return nil, errors.New("connection refused")
}

// 验收：规则集更新失败不影响订阅：旧缓存原样保留，订阅照常渲染、照常引用它，客户端照常下载到它；
// 从没下载到的规则集不出现在订阅里。
func TestRuleSetUpdateFailureKeepsSubscription(t *testing.T) {
	ctx := context.Background()
	st := newSubscriptionStack(t)
	tok := st.token(t)
	if err := store.NewSettings(st.db).Set(ctx, settings.KeyDomain, "panel.example.com"); err != nil {
		t.Fatal(err)
	}
	// 之前的某次更新留下了 google 的 srs，已经过期（早于最近一个更新时刻）。
	if err := os.MkdirAll(st.cache.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	cached := filepath.Join(st.cache.Dir, "loyalsoldier-google.srs")
	if err := os.WriteFile(cached, []byte("SRS-old"), 0o600); err != nil {
		t.Fatal(err)
	}
	stale := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(cached, stale, stale); err != nil {
		t.Fatal(err)
	}
	updater, err := rules.NewUpdater(rules.UpdaterConfig{Cache: st.cache, Fetch: failingFetcher{}, Compile: failingCompiler{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := updater.Update(ctx); err == nil || !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("Update = %v, want the download failure", err)
	}

	body, err := st.render(tok, "sing-box")
	if err != nil {
		t.Fatalf("subscription after a failed update: %v", err)
	}
	if !strings.Contains(body, `"url": "http://panel.example.com/sub/`+tok+`/rules/loyalsoldier-google.srs"`) || strings.Contains(body, "loyalsoldier-reject") {
		t.Errorf("subscription should reference the cached google and leave out the never-downloaded reject:\n%s", body)
	}
	for _, f := range []string{"clash", "v2ray"} {
		if _, err := st.render(tok, f); err != nil {
			t.Errorf("%s after a failed update: %v", f, err)
		}
	}
	f, err := st.subs.RuleSet(ctx, tok, "loyalsoldier-google.srs")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if got, _ := io.ReadAll(f); string(got) != "SRS-old" {
		t.Errorf("served rule set = %q, want the old cached file", got)
	}
}

// failingCompiler 是编译不出任何东西的 rules.Compiler：这些测试里 Fetch 先失败，轮不到它。
type failingCompiler struct{}

func (failingCompiler) Compile(context.Context, []byte) ([]byte, error) {
	return nil, errors.New("no sing-box")
}

// 验收：订阅规则管理里的改动（关掉、改去向、新增规则集）反映在之后拉取的订阅里，
// 并且规则集更新器要下载的集合随之变化（新增的 gfw 要下载，关掉的 google 不再下载）。
func TestSubscriptionFollowsManagedTable(t *testing.T) {
	ctx := context.Background()
	st := newSubscriptionStack(t)
	tok := st.token(t)
	if err := store.NewSettings(st.db).Set(ctx, settings.KeyDomain, "panel.example.com"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(st.cache.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"loyalsoldier-google.srs", "loyalsoldier-gfw.srs"} {
		if err := os.WriteFile(filepath.Join(st.cache.Dir, f), []byte("SRS"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if body, err := st.render(tok, "sing-box"); err != nil || !strings.Contains(body, "loyalsoldier-google") || strings.Contains(body, "loyalsoldier-gfw") {
		t.Fatalf("default table: err %v\n%s", err, body)
	}

	gfw, err := st.table.Add(ctx, "gfw")
	if err != nil {
		t.Fatal(err)
	}
	rows, _ := st.table.List(ctx)
	off := false
	for _, r := range rows {
		if r.Type == "RULE-SET" && r.Value == "google" {
			if _, err := st.table.Update(ctx, r.ID, rules.Patch{Enabled: &off}); err != nil {
				t.Fatal(err)
			}
		}
	}
	body, err := st.render(tok, "sing-box")
	if err != nil || strings.Contains(body, "loyalsoldier-google") || !strings.Contains(body, "/rules/loyalsoldier-gfw.srs") {
		t.Fatalf("after editing the table: err %v\n%s", err, body)
	}
	sets, err := st.table.RuleSets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(sets, rules.Set{Kind: rules.Loyalsoldier, Name: "gfw"}) || slices.Contains(sets, rules.Set{Kind: rules.Loyalsoldier, Name: "google"}) {
		t.Errorf("updater sets = %v, want gfw and not google", sets)
	}
	if _, err := st.table.Update(ctx, gfw.ID, rules.Patch{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	if body, _ := st.render(tok, "clash"); strings.Contains(body, "gfw") {
		t.Errorf("a disabled rule set is still in the clash subscription:\n%s", body)
	}
}
