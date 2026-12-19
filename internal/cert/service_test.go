package cert

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/secret"
)

// fakeStore 是内存里的 Store。
type fakeStore struct {
	mu       sync.Mutex
	certs    []Cert
	nextID   int64
	settings *Settings
	creds    map[string][]byte  // 提供商 id → 密文
	using    map[int64][]string // 证书 id → 引用它的入站名称
	failNext int                // UpdateState 接下来失败的次数（模拟写锁被占）
}

func (f *fakeStore) List(context.Context) ([]Cert, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Cert(nil), f.certs...), nil
}

func (f *fakeStore) find(match func(Cert) bool) (int, bool) {
	for i, c := range f.certs {
		if match(c) {
			return i, true
		}
	}
	return 0, false
}

func (f *fakeStore) Get(_ context.Context, id int64) (Cert, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if i, ok := f.find(func(c Cert) bool { return c.ID == id }); ok {
		return f.certs[i], nil
	}
	return Cert{}, ErrNotFound
}

func (f *fakeStore) ByDomain(_ context.Context, d string) (Cert, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if i, ok := f.find(func(c Cert) bool { return c.Domain == d }); ok {
		return f.certs[i], nil
	}
	return Cert{}, ErrNotFound
}

func (f *fakeStore) Create(_ context.Context, c Cert) (Cert, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	c.ID = f.nextID
	f.certs = append(f.certs, c)
	return c, nil
}

func (f *fakeStore) UpdateState(_ context.Context, c Cert) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failNext > 0 {
		f.failNext--
		return errors.New("database is locked")
	}
	if i, ok := f.find(func(x Cert) bool { return x.ID == c.ID }); ok {
		f.certs[i] = c
		return nil
	}
	return ErrNotFound
}

func (f *fakeStore) Delete(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if i, ok := f.find(func(c Cert) bool { return c.ID == id }); ok {
		f.certs = append(f.certs[:i], f.certs[i+1:]...)
		return nil
	}
	return ErrNotFound
}

func (f *fakeStore) InboundsUsing(_ context.Context, id int64) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.using[id], nil
}

func (f *fakeStore) Settings(context.Context) (Settings, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.settings == nil {
		return Settings{}, false, nil
	}
	return *f.settings, true, nil
}

func (f *fakeStore) SaveSettings(_ context.Context, s Settings) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.settings = &s
	return nil
}

func (f *fakeStore) DNSCredentials(_ context.Context, id string) ([]byte, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.creds[id]
	return b, ok, nil
}

func (f *fakeStore) SaveDNSCredentials(_ context.Context, id string, sealed []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.creds == nil {
		f.creds = map[string][]byte{}
	}
	f.creds[id] = sealed
	return nil
}

func (f *fakeStore) DeleteDNSCredentials(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.creds, id)
	return nil
}

// fakeBackend 记录调用，不碰网络与磁盘。
type fakeBackend struct {
	mu         sync.Mutex
	configured []Settings
	dns        []map[string]DNSProvider // 每次 Configure 收到的提供商
	managed    []string                 // 域名
	managedAs  []Cert                   // 完整的 Manage 调用
	removed    []string
	files      map[string]Files // Locate 能找到的证书
	manageErr  error
	events     chan Event
	closed     chan struct{}
	// Renew 的行为：记下调用；renewGate 非 nil 时等它关闭（测试据此观察"续签中"）；返回前把 renewEmit 放进事件通道
	// （certmagic 在 RenewCertSync 里同步发出事件），再返回 renewErr。
	renewedAs []Cert
	renewGate chan struct{}
	renewEmit []Event
	renewErr  error
}

func newFakeBackend() *fakeBackend {
	return &fakeBackend{files: map[string]Files{}, events: make(chan Event, 16), closed: make(chan struct{})}
}

func (b *fakeBackend) Configure(s Settings, dns map[string]DNSProvider) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.configured = append(b.configured, s)
	b.dns = append(b.dns, dns)
	return nil
}

func (b *fakeBackend) Manage(c Cert) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.manageErr != nil {
		return b.manageErr
	}
	b.managed = append(b.managed, c.Domain)
	b.managedAs = append(b.managedAs, c)
	return nil
}

func (b *fakeBackend) Renew(c Cert) error {
	b.mu.Lock()
	b.renewedAs = append(b.renewedAs, c)
	gate, emit, err := b.renewGate, b.renewEmit, b.renewErr
	b.mu.Unlock()
	if gate != nil {
		<-gate
	}
	for _, ev := range emit {
		b.events <- ev
	}
	return err
}

func (b *fakeBackend) Remove(d string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.removed = append(b.removed, d)
	return nil
}

func (b *fakeBackend) Locate(d string) (Files, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	f, ok := b.files[d]
	return f, ok, nil
}

func (b *fakeBackend) Events() <-chan Event { return b.events }
func (b *fakeBackend) Close()               { close(b.closed) }

var (
	testNow   = time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	readyConf = Settings{Email: "me@example.com", CA: CALetsEncrypt, Agreed: true, HTTPPort: DefaultHTTPPort}
)

type fixture struct {
	svc   *Service
	store *fakeStore
	be    *fakeBackend
	logs  *bytes.Buffer
	seen  *observer
}

// observer 记下收到的签发成功通知，以及通知时库里的状态（应当已经写回）。
type observer struct {
	store    *fakeStore
	mu       sync.Mutex
	ids      []int64
	statuses []Status
}

func (o *observer) CertObtained(id int64) {
	c, _ := o.store.Get(context.Background(), id)
	o.mu.Lock()
	defer o.mu.Unlock()
	o.ids = append(o.ids, id)
	o.statuses = append(o.statuses, c.Status)
}

func (o *observer) got() ([]int64, []Status) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]int64(nil), o.ids...), append([]Status(nil), o.statuses...)
}

func newFixture(t *testing.T, settings *Settings) *fixture {
	t.Helper()
	fs, be, logs := &fakeStore{settings: settings}, newFakeBackend(), &bytes.Buffer{}
	seen := &observer{store: fs}
	box, err := secret.New(bytes.Repeat([]byte{7}, secret.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(Config{
		Store: fs, Backend: be, Secrets: box, Dir: t.TempDir(), Now: func() time.Time { return testNow }, Observer: seen,
		Log: slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{svc: svc, store: fs, be: be, logs: logs, seen: seen}
}

func TestCreate(t *testing.T) {
	ctx := context.Background()
	t.Run("没有邮箱或没同意条款时拒绝", func(t *testing.T) {
		for name, s := range map[string]*Settings{
			"默认设置":  nil,
			"没有邮箱":  {CA: CALetsEncrypt, Agreed: true, HTTPPort: 80},
			"没同意条款": {Email: "me@example.com", CA: CALetsEncrypt, HTTPPort: 80},
		} {
			fx := newFixture(t, s)
			if _, err := fx.svc.Create(ctx, NewCert{Domain: "a.example.com"}); !errors.Is(err, ErrACMENotConfigured) {
				t.Errorf("%s: err = %v, want ErrACMENotConfigured", name, err)
			}
			if len(fx.store.certs) != 0 || len(fx.be.managed) != 0 {
				t.Errorf("%s: a record or a managed domain was created: %+v %v", name, fx.store.certs, fx.be.managed)
			}
		}
	})

	t.Run("域名不合法", func(t *testing.T) {
		fx := newFixture(t, &readyConf)
		for _, d := range []string{"a.*.example.com", "*.*.example.com", "*", "*.com", "1.2.3.4", "../x.example.com", ""} {
			var ie *InputError
			if _, err := fx.svc.Create(ctx, NewCert{Domain: d}); !errors.As(err, &ie) {
				t.Errorf("Create(%q) err = %v, want InputError", d, err)
			}
		}
		if len(fx.store.certs) != 0 {
			t.Errorf("records = %+v", fx.store.certs)
		}
	})

	t.Run("登记为 pending 并开始托管，重复域名 409", func(t *testing.T) {
		fx := newFixture(t, &readyConf)
		c, err := fx.svc.Create(ctx, NewCert{Domain: " A.Example.com "})
		if err != nil {
			t.Fatal(err)
		}
		if c.ID == 0 || c.Domain != "a.example.com" || c.Status != StatusPending || !c.CreatedAt.Equal(testNow) {
			t.Errorf("created = %+v", c)
		}
		if len(fx.be.managed) != 1 || fx.be.managed[0] != "a.example.com" {
			t.Errorf("managed = %v", fx.be.managed)
		}
		var ce *ConflictError
		if _, err := fx.svc.Create(ctx, NewCert{Domain: "a.EXAMPLE.com"}); !errors.As(err, &ce) {
			t.Errorf("duplicate err = %v, want ConflictError", err)
		}
		if len(fx.store.certs) != 1 || len(fx.be.managed) != 1 {
			t.Errorf("duplicate changed state: %+v %v", fx.store.certs, fx.be.managed)
		}
	})

	t.Run("没能开始托管就不留记录", func(t *testing.T) {
		fx := newFixture(t, &readyConf)
		fx.be.manageErr = errors.New("storage unwritable")
		if _, err := fx.svc.Create(ctx, NewCert{Domain: "a.example.com"}); err == nil || !strings.Contains(err.Error(), "storage unwritable") {
			t.Fatalf("err = %v", err)
		}
		if len(fx.store.certs) != 0 {
			t.Errorf("records = %+v", fx.store.certs)
		}
	})
}

// 事件驱动的状态变化：创建 → obtaining → obtained / failed → 续签。
func TestHandleEvents(t *testing.T) {
	ctx := context.Background()
	fx := newFixture(t, &readyConf)
	c, err := fx.svc.Create(ctx, NewCert{Domain: "a.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	files := Files{CertFile: "/data/certs/a.crt", KeyFile: "/data/certs/a.key", NotAfter: testNow.Add(90 * 24 * time.Hour)}
	fx.be.files["a.example.com"] = files

	state := func() Cert {
		t.Helper()
		got, err := fx.svc.Get(ctx, c.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	steps := []struct {
		ev     Event
		status Status
		result Result
		errSub string
	}{
		{Event{Kind: EventObtaining, Domain: "a.example.com"}, StatusIssuing, ResultNone, ""},
		{Event{Kind: EventFailed, Domain: "a.example.com", Err: "connection refused"}, StatusFailed, ResultError, "connection refused"},
		{Event{Kind: EventObtaining, Domain: "a.example.com"}, StatusIssuing, ResultError, "connection refused"},
		{Event{Kind: EventObtained, Domain: "a.example.com"}, StatusIssued, ResultOK, ""},
		{Event{Kind: EventObtaining, Domain: "a.example.com", Renewal: true}, StatusIssued, ResultOK, ""},
		{Event{Kind: EventFailed, Domain: "a.example.com", Renewal: true, Err: "rate limited"}, StatusIssued, ResultError, "rate limited"},
		{Event{Kind: EventObtained, Domain: "a.example.com", Renewal: true}, StatusIssued, ResultOK, ""},
	}
	for i, st := range steps {
		fx.svc.handle(ctx, st.ev)
		got := state()
		if got.Status != st.status || got.LastResult != st.result || !strings.Contains(got.LastError, st.errSub) || (st.errSub == "" && got.LastError != "") {
			t.Fatalf("step %d (%+v): state = %+v", i, st.ev, got)
		}
	}
	if got := state(); got.CertFile != files.CertFile || got.KeyFile != files.KeyFile || !got.NotAfter.Equal(files.NotAfter) || !got.LastResultAt.Equal(testNow) {
		t.Errorf("final state = %+v", got)
	}
	// 只有两次成功（首次签发与续签）通知 Observer，而且是在写回之后：它要按库里的状态重新生成配置。
	if ids, statuses := fx.seen.got(); len(ids) != 2 || ids[0] != c.ID || ids[1] != c.ID || statuses[0] != StatusIssued || statuses[1] != StatusIssued {
		t.Errorf("observer got %v %v, want two notifications for %d after the state was saved as issued", ids, statuses, c.ID)
	}

	// 同一种失败只在日志里出现一次（certmagic 会按退避策略反复重试），恢复时记一条。
	fx2 := newFixture(t, &readyConf)
	c2, _ := fx2.svc.Create(ctx, NewCert{Domain: "b.example.com"})
	for range 3 {
		fx2.svc.handle(ctx, Event{Kind: EventFailed, Domain: "b.example.com", Err: "no route to host"})
	}
	if n := strings.Count(fx2.logs.String(), "certificate issuance failed"); n != 1 {
		t.Errorf("failure logged %d times, want 1:\n%s", n, fx2.logs)
	}
	fx2.be.files["b.example.com"] = files
	fx2.svc.handle(ctx, Event{Kind: EventObtained, Domain: "b.example.com"})
	if !strings.Contains(fx2.logs.String(), "certificate issuance recovered") {
		t.Errorf("recovery not logged:\n%s", fx2.logs)
	}
	if got, _ := fx2.svc.Get(ctx, c2.ID); got.Status != StatusIssued {
		t.Errorf("b: %+v", got)
	}
}

// 告警（3.6）只在结果变化时发：新的失败原因、失败之后的第一次成功；同一个失败被 certmagic 反复重试不重复，
// 从未失败过的成功（首次签发、正常续签）不发。告警时记录已经写进库。
func TestHandleAlerts(t *testing.T) {
	ctx := context.Background()
	type alert struct {
		status Status
		failed bool
		errSub string
	}
	ok := Event{Kind: EventObtained, Domain: "a.example.com"}
	fail := func(renewal bool, msg string) Event {
		return Event{Kind: EventFailed, Domain: "a.example.com", Renewal: renewal, Err: msg}
	}
	tests := []struct {
		name   string
		events []Event
		want   []alert
	}{
		{"issued without failures", []Event{{Kind: EventObtaining, Domain: "a.example.com"}, ok, ok}, nil},
		{"first issuance fails, retried with the same error", []Event{fail(false, "dns"), fail(false, "dns"), fail(false, "dns")},
			[]alert{{StatusFailed, true, "dns"}}},
		{"error changes", []Event{fail(false, "dns"), fail(false, "timeout")},
			[]alert{{StatusFailed, true, "dns"}, {StatusFailed, true, "timeout"}}},
		{"renewal fails then recovers", []Event{ok, fail(true, "rate limited"), fail(true, "rate limited"), ok, ok},
			[]alert{{StatusIssued, true, "rate limited"}, {StatusIssued, false, ""}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fx := newFixture(t, &readyConf)
			var got []alert
			fx.svc.cfg.Alert = func(c Cert, failed bool) {
				stored, _ := fx.store.Get(ctx, c.ID)
				if stored.Status != c.Status || stored.LastError != c.LastError {
					t.Errorf("alert before the state was saved: %+v vs %+v", c, stored)
				}
				got = append(got, alert{c.Status, failed, c.LastError})
			}
			if _, err := fx.svc.Create(ctx, NewCert{Domain: "a.example.com"}); err != nil {
				t.Fatal(err)
			}
			fx.be.files["a.example.com"] = Files{CertFile: "/c", KeyFile: "/k", NotAfter: testNow.Add(time.Hour)}
			for _, ev := range tt.events {
				fx.svc.handle(ctx, ev)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("alerts = %+v, want %+v", got, tt.want)
			}
			for i, w := range tt.want {
				if got[i].status != w.status || got[i].failed != w.failed || !strings.Contains(got[i].errSub, w.errSub) {
					t.Errorf("alert %d = %+v, want %+v", i, got[i], w)
				}
			}
		})
	}
}

func TestHandleObtainedWithoutFiles(t *testing.T) {
	ctx := context.Background()
	fx := newFixture(t, &readyConf)
	c, _ := fx.svc.Create(ctx, NewCert{Domain: "a.example.com"})
	fx.svc.handle(ctx, Event{Kind: EventObtained, Domain: "a.example.com"}) // 后端找不到文件
	got, _ := fx.svc.Get(ctx, c.ID)
	if got.Status != StatusFailed || got.CertFile != "" || !strings.Contains(got.LastError, "not found") {
		t.Errorf("state = %+v", got)
	}
	if ids, _ := fx.seen.got(); len(ids) != 0 {
		t.Errorf("observer notified of a failure: %v", ids)
	}
}

// 写库遇到瞬时失败（写锁被占）时重试，事件不会重来，丢了记录就停在 issuing。
func TestHandleRetriesSavingState(t *testing.T) {
	ctx := context.Background()
	fx := newFixture(t, &readyConf)
	c, _ := fx.svc.Create(ctx, NewCert{Domain: "a.example.com"})
	fx.store.failNext = 1
	fx.svc.handle(ctx, Event{Kind: EventObtaining, Domain: "a.example.com"})
	if got, _ := fx.svc.Get(ctx, c.ID); got.Status != StatusIssuing {
		t.Errorf("status = %v after one failed write, want issuing from the retry", got.Status)
	}
}

func TestDelete(t *testing.T) {
	ctx := context.Background()
	fx := newFixture(t, &readyConf)
	c, _ := fx.svc.Create(ctx, NewCert{Domain: "a.example.com"})
	if err := fx.svc.Delete(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if len(fx.store.certs) != 0 || len(fx.be.removed) != 1 || fx.be.removed[0] != "a.example.com" {
		t.Errorf("records %+v, removed %v", fx.store.certs, fx.be.removed)
	}
	// 迟到的事件找不到记录：丢弃，不报错也不复活。
	fx.svc.handle(ctx, Event{Kind: EventFailed, Domain: "a.example.com", Err: "late"})
	if len(fx.store.certs) != 0 {
		t.Errorf("late event resurrected the record: %+v", fx.store.certs)
	}
	if err := fx.svc.Delete(ctx, c.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("second delete err = %v, want ErrNotFound", err)
	}
	if len(fx.be.removed) != 1 {
		t.Errorf("removed files for a record that did not exist: %v", fx.be.removed)
	}

	// 有入站绑定着的证书不能删：入站会悄悄从配置里消失。记录与文件都留着。
	used, _ := fx.svc.Create(ctx, NewCert{Domain: "b.example.com"})
	fx.store.using = map[int64][]string{used.ID: {"main", "backup"}}
	var ce *ConflictError
	if err := fx.svc.Delete(ctx, used.ID); !errors.As(err, &ce) || !strings.Contains(ce.Msg, `"main"`) {
		t.Errorf("delete a used certificate: err = %v, want ConflictError naming the inbounds", err)
	}
	if _, err := fx.svc.Get(ctx, used.ID); err != nil || len(fx.be.removed) != 1 {
		t.Errorf("a used certificate was deleted: %v, removed %v", err, fx.be.removed)
	}
}

func TestUpdateSettings(t *testing.T) {
	ctx := context.Background()
	fx := newFixture(t, nil)
	if got, err := fx.svc.Settings(ctx); err != nil || got != DefaultSettings() {
		t.Fatalf("initial Settings = %+v, %v", got, err)
	}
	var ie *InputError
	if _, err := fx.svc.UpdateSettings(ctx, Settings{Email: "nope"}); !errors.As(err, &ie) {
		t.Fatalf("err = %v, want InputError", err)
	}
	if fx.store.settings != nil || len(fx.be.configured) != 0 {
		t.Error("invalid settings were saved or applied")
	}
	got, err := fx.svc.UpdateSettings(ctx, Settings{Email: "me@example.com", Agreed: true})
	if err != nil {
		t.Fatal(err)
	}
	want := Settings{Email: "me@example.com", CA: CALetsEncrypt, Agreed: true, HTTPPort: DefaultHTTPPort}
	if got != want || *fx.store.settings != want || len(fx.be.configured) != 1 || fx.be.configured[0] != want {
		t.Errorf("got %+v, stored %+v, applied %+v", got, fx.store.settings, fx.be.configured)
	}
}

// HTTP-01 端口改了时问装配方它能不能用；没改的不问（旧设置里的端口已经在用，不该因为别的字段被拒绝）。
func TestUpdateSettingsChecksHTTPPort(t *testing.T) {
	ctx := context.Background()
	fx := newFixture(t, nil)
	var asked []int
	fx.svc.cfg.CheckHTTPPort = func(_ context.Context, port int) error {
		asked = append(asked, port)
		if port == 9527 {
			return errors.New("port 9527 is already used by the panel or an inbound")
		}
		return nil
	}
	in := Settings{Email: "me@example.com", Agreed: true}
	if _, err := fx.svc.UpdateSettings(ctx, in); err != nil || len(asked) != 0 {
		t.Fatalf("unchanged port: err %v, asked %v", err, asked)
	}
	in.HTTPPort = 9527
	var ie *InputError
	if _, err := fx.svc.UpdateSettings(ctx, in); !errors.As(err, &ie) {
		t.Fatalf("err = %v, want InputError", err)
	}
	if got, _ := fx.svc.Settings(ctx); got.HTTPPort != DefaultHTTPPort {
		t.Errorf("a rejected port was saved: %+v", got)
	}
	in.HTTPPort = 8080
	if _, err := fx.svc.UpdateSettings(ctx, in); err != nil {
		t.Fatalf("free port: %v", err)
	}
}

// Run 启动时恢复托管，之后把后端事件写回；ctx 取消即停并关闭后端。
func TestRun(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	fx := newFixture(t, &readyConf)
	// 记录是 pending，但文件其实已经在磁盘上（上次在写回结果之前退出了）；另一条是真正等待签发的。
	fx.store.certs = []Cert{{ID: 1, Domain: "a.example.com", Status: StatusPending}, {ID: 2, Domain: "b.example.com", Status: StatusPending}}
	files := Files{CertFile: "/c/a.crt", KeyFile: "/c/a.key", NotAfter: testNow.Add(time.Hour)}
	fx.be.files["a.example.com"] = files

	done := make(chan struct{})
	go func() { defer close(done); fx.svc.Run(ctx) }()

	fx.be.events <- Event{Kind: EventObtaining, Domain: "b.example.com"}
	waitFor(t, func() bool { c, _ := fx.svc.Get(context.Background(), 2); return c.Status == StatusIssuing })
	a, _ := fx.svc.Get(context.Background(), 1)
	if a.Status != StatusIssued || a.CertFile != files.CertFile || !a.NotAfter.Equal(files.NotAfter) {
		t.Errorf("recovered a = %+v", a)
	}
	// 按磁盘补记的也是一次签发成功：用到它的入站此前可能因为"没签发"而没进配置。
	if ids, _ := fx.seen.got(); len(ids) != 1 || ids[0] != 1 {
		t.Errorf("observer got %v, want the recovered certificate 1", ids)
	}
	fx.be.mu.Lock()
	if len(fx.be.configured) != 1 || len(fx.be.managed) != 2 {
		t.Errorf("configured %v, managed %v", fx.be.configured, fx.be.managed)
	}
	fx.be.mu.Unlock()

	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop")
	}
	select {
	case <-fx.be.closed:
	default:
		t.Error("backend was not closed")
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
