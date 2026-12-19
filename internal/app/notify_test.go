package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/cert"
	"github.com/KnifelfStudio/cantabox/internal/health"
	"github.com/KnifelfStudio/cantabox/internal/notify"
	"github.com/KnifelfStudio/cantabox/internal/secret"
	"github.com/KnifelfStudio/cantabox/internal/store"
	"github.com/KnifelfStudio/cantabox/internal/sysinfo"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

// botAPI 是假的 Telegram Bot API，记下收到的消息文本。
type botAPI struct {
	mu    sync.Mutex
	texts []string
}

func (b *botAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	b.mu.Lock()
	b.texts = append(b.texts, r.PostForm.Get("text"))
	b.mu.Unlock()
	_, _ = io.WriteString(w, `{"ok":true,"result":{}}`)
}

func (b *botAPI) all() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.Join(b.texts, "\n----\n")
}

func (b *botAPI) count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.texts)
}

// 各事件源的适配经真实的通知模块（真实数据库、Telegram 通道指向本机的假 Bot API）发出去：标题、去重的 Key 与正文。
func TestNotifierAdapters(t *testing.T) {
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	db, _, _ := testStack(t, log)
	api := &botAPI{}
	srv := httptest.NewServer(api)
	defer srv.Close()
	box, err := secret.New(bytes.Repeat([]byte{9}, secret.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	sampler, err := sysinfo.NewSampler(sysinfo.SamplerConfig{Source: sysinfo.HostSource{DataDir: t.TempDir()}, Log: log})
	if err != nil {
		t.Fatal(err)
	}
	n, err := newNotifier(db, box, sampler, srv.URL, log)
	if err != nil {
		t.Fatal(err)
	}

	// 到期提醒的对象：一张 5 天后到期的证书、一个 2 天后到期的用户；没签发的证书、停用的用户不提醒。
	now := time.Now()
	certs := store.NewCerts(db)
	if _, err := certs.Create(ctx, cert.Cert{Domain: "a.example.com", Challenge: cert.ChallengeHTTP01, Status: cert.StatusIssued, NotAfter: now.Add(5*24*time.Hour + time.Hour), CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := certs.Create(ctx, cert.Cert{Domain: "pending.example.com", Challenge: cert.ChallengeHTTP01, Status: cert.StatusPending, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	soon, later := now.Add(50*time.Hour), now.Add(time.Hour)
	users := store.NewUsers(db)
	if _, err := users.Create(ctx, user.User{Name: "alice", Enabled: true, ExpiresAt: &soon, SubToken: "t1", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := users.Create(ctx, user.User{Name: "off", Enabled: false, ExpiresAt: &later, SubToken: "t2", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}

	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); n.Run(runCtx) }()
	defer func() { cancel(); <-done }()

	// 保存设置即启用，并立即检查一次到期。
	in := notify.Input{Enabled: true, Channel: "telegram", Config: map[string]string{"bot_token": "123456:AAAAAAAAAAAAAAAAAAAAAAAAAAA", "chat_id": "42"}, CooldownMinutes: 30, Recovery: true}
	if _, err := n.Update(ctx, in); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { return api.count() >= 2 })

	coreExited(n)("exit status 1: FATAL listen tcp :443: bind: address already in use", false)
	coreExited(n)("exit status 1", false) // 冷却期内同一个 Key：合并
	coreExited(n)("exit status 1 (giving up)", true)
	coreStartFailed(n, errors.New("sing-box did not become healthy"))
	alert := certAlert(n)
	alert(cert.Cert{Domain: "b.example.com", Status: cert.StatusIssued, LastError: "rate limited", NotAfter: now.Add(20 * 24 * time.Hour)}, true)
	alert(cert.Cert{Domain: "c.example.com", Status: cert.StatusFailed, LastError: "NXDOMAIN"}, true)
	alert(cert.Cert{Domain: "b.example.com", Status: cert.StatusIssued, NotAfter: now.Add(90 * 24 * time.Hour)}, false)
	suspensionAlerts(n)([]user.SuspensionChange{
		{UserID: 1, Name: "alice", From: user.NotSuspended, To: user.SuspendedQuota},
		{UserID: 2, Name: "bob", From: user.NotSuspended, To: user.SuspendedExpired},
		{UserID: 1, Name: "alice", From: user.SuspendedQuota, To: user.NotSuspended},
	})
	backupFailed(n)(errors.New("webdav: 401 Unauthorized"))
	down := health.Change{Result: health.Result{Target: health.Target{ID: 7, Name: "main", Protocol: "hysteria2", Port: 8444, Network: "udp"}, State: health.StateOccupied, Detail: "udp 端口 8444 被别的程序占着"}, Failures: 3}
	inboundAlert(n)(down)
	down.Recovered = true
	inboundAlert(n)(down)
	waitUntil(t, func() bool { return api.count() >= 14 })
	time.Sleep(100 * time.Millisecond) // 合并掉的那条若被误发，也该到了

	got := api.all()
	for _, want := range []string{
		"【告警】证书将到期\n\n证书 a.example.com 将于", "还剩 5 天",
		"【告警】用户将到期\n\n用户 alice 将于", "还剩 2 天",
		"【告警】sing-box 意外退出，正在自动重启\n\nexit status 1: FATAL listen tcp :443",
		"【严重】sing-box 反复崩溃，已停止自动重启",
		"【严重】面板启动时 sing-box 没能运行",
		"【告警】证书续签失败\n\nb.example.com：rate limited", "旧证书仍可用",
		"【严重】证书签发失败\n\nc.example.com：NXDOMAIN",
		"【恢复】证书签发已恢复\n\nb.example.com 的证书已签发",
		"【告警】用户流量用尽，已暂停\n\n用户 alice", "【告警】用户已到期，已暂停\n\n用户 bob",
		"【恢复】用户已恢复\n\n用户 alice 已自动恢复（新的流量周期开始）",
		"【告警】定时备份失败\n\nwebdav: 401 Unauthorized",
		"【严重】入站端口没有在监听\n\n入站「main」（hysteria2，UDP 端口 8444）连续 3 次检查都不可用：\nudp 端口 8444 被别的程序占着", "防火墙与云厂商安全组",
		"【恢复】入站端口已恢复\n\n入站「main」（hysteria2，UDP 端口 8444）已经在监听了。",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "pending.example.com") || strings.Contains(got, "用户 off") {
		t.Errorf("reminded an object that should not be:\n%s", got)
	}
	if c := strings.Count(got, "意外退出"); c != 1 || api.count() != 14 {
		t.Errorf("crash alerts %d, messages %d: the second crash should be merged by the cooldown\n%s", c, api.count(), got)
	}
	// 到期提醒记在库里：重启（新的服务）后不会再发。
	if r, err := store.NewNotify(db).Reminders(ctx); err != nil || len(r) != 2 {
		t.Errorf("reminders = %v, %v", r, err)
	}
}
