package rules

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeFetcher 按地址返回内容；没有的地址返回 err（或 404 之类的错误）。
type fakeFetcher struct {
	mu    sync.Mutex
	files map[string]string
	err   error
	calls []string
}

func (f *fakeFetcher) Fetch(_ context.Context, url string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, url)
	if f.err != nil {
		return nil, f.err
	}
	body, ok := f.files[url]
	if !ok {
		return nil, errors.New("unexpected status 404 Not Found")
	}
	return []byte(body), nil
}

func TestHTTPFetcher(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.Write([]byte("SRS"))
		case "/big":
			w.Write(make([]byte, maxDownload+1))
		case "/to-http":
			http.Redirect(w, r, "http://example.com/x", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	f := NewHTTPFetcher()
	f.Client.Transport = srv.Client().Transport // 信任测试服务器的证书
	ctx := context.Background()

	if body, err := f.Fetch(ctx, srv.URL+"/ok"); err != nil || string(body) != "SRS" {
		t.Errorf("ok: %q %v", body, err)
	}
	for _, path := range []string{"/big", "/to-http", "/missing"} {
		if _, err := f.Fetch(ctx, srv.URL+path); err == nil {
			t.Errorf("%s: want an error", path)
		}
	}
	if _, err := f.Fetch(ctx, "http://example.com/x"); err == nil {
		t.Error("plain http was allowed")
	}
}

// fakeCompiler 把源 JSON 加上 "SRS" 开头当作编译结果，并记下每次收到的源。
type fakeCompiler struct {
	mu      sync.Mutex
	sources []string
	err     error
}

func (f *fakeCompiler) Compile(_ context.Context, src []byte) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	f.sources = append(f.sources, string(src))
	return append([]byte("SRS"), src...), nil
}

// tableFiles 是分流表引用的 11 个规则集在上游的内容：applications 是进程名，三个 *cidr 是网段，其余是域名。
func tableFiles() map[string]string {
	files := map[string]string{}
	for _, s := range TableSets() {
		body := "payload:\n  - '+." + s.Name + ".example'\n"
		switch b, _ := LoyalsoldierBehavior(s.Name); b {
		case "classical":
			body = "payload:\n  - PROCESS-NAME,frpc\n"
		case "ipcidr":
			body = "payload:\n  - '10.0.0.0/8'\n"
		}
		files[upstreamURL(s, YAML)] = body
	}
	return files
}

// 本地时间的固定时刻：lastSlot 看本地 3 点。
func at(day, hour, min int) time.Time {
	return time.Date(2026, time.January, day, hour, min, 0, 0, time.Local)
}

func newTestUpdater(t *testing.T, cfg UpdaterConfig) (*Updater, Cache) {
	t.Helper()
	cache := Cache{Dir: filepath.Join(t.TempDir(), "rules")}
	cfg.Cache = cache
	u, err := NewUpdater(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return u, cache
}

func TestLastSlot(t *testing.T) {
	tests := []struct{ now, want time.Time }{
		{at(10, 2, 59), at(9, 3, 0)},
		{at(10, 3, 0), at(10, 3, 0)},
		{at(10, 3, 1), at(10, 3, 0)},
		{at(10, 23, 59), at(10, 3, 0)},
		{at(1, 0, 0), time.Date(2025, time.December, 31, 3, 0, 0, 0, time.Local)},
	}
	for _, tt := range tests {
		if got := lastSlot(tt.now); !got.Equal(tt.want) {
			t.Errorf("lastSlot(%v) = %v, want %v", tt.now, got, tt.want)
		}
	}
}

func TestUpstreamURL(t *testing.T) {
	tests := []struct {
		s    Set
		f    Format
		want string
	}{
		{Set{Loyalsoldier, "tld-not-cn"}, YAML, "https://raw.githubusercontent.com/Loyalsoldier/clash-rules/release/tld-not-cn.txt"},
		{Set{GeoIP, "cn"}, SRS, "https://raw.githubusercontent.com/Loyalsoldier/geoip/release/srs/cn.srs"},
		// 其余组合没有上游：Loyalsoldier 的 srs 是面板自己生成的。
		{Set{Loyalsoldier, "reject"}, SRS, ""},
		{Set{GeoIP, "cn"}, YAML, ""},
	}
	for _, tt := range tests {
		if got := upstreamURL(tt.s, tt.f); got != tt.want {
			t.Errorf("upstreamURL(%v, %s) = %q, want %q", tt.s, tt.f, got, tt.want)
		}
	}
}

func TestFormatsFor(t *testing.T) {
	tests := []struct {
		s    Set
		want []Format
	}{
		{Set{Loyalsoldier, "reject"}, []Format{YAML, SRS}},
		{Set{GeoIP, "cn"}, []Format{SRS}},
		{Set{Match("geosite"), "cn"}, nil}, // 旧的种类没有格式
	}
	for _, tt := range tests {
		if got := formatsFor(tt.s); !slices.Equal(got, tt.want) {
			t.Errorf("formatsFor(%v) = %v, want %v", tt.s, got, tt.want)
		}
	}
}

// 第一次：分流表的 11 个集合各下载一次 yaml，srs 由它派生；文件只有面板用户能读，没有残留的临时文件。
func TestUpdaterFirstRun(t *testing.T) {
	ctx := context.Background()
	fetch := &fakeFetcher{files: tableFiles()}
	comp := &fakeCompiler{}
	u, cache := newTestUpdater(t, UpdaterConfig{Fetch: fetch, Compile: comp, Now: func() time.Time { return at(10, 4, 0) }})
	if err := u.Update(ctx); err != nil {
		t.Fatal(err)
	}
	if len(fetch.calls) != 11 {
		t.Errorf("downloads = %d, want 11", len(fetch.calls))
	}
	google := Set{Loyalsoldier, "google"}
	for f, want := range map[Format]string{
		YAML: "payload:\n  - '+.google.example'\n",
		SRS:  `SRS{"version":1,"rules":[{"domain_suffix":["google.example"]}]}`,
	} {
		got, err := os.ReadFile(cache.Path(google, f))
		if err != nil || string(got) != want {
			t.Errorf("google.%s = %q %v, want %q", f, got, err, want)
		}
		if fi, _ := os.Stat(cache.Path(google, f)); fi == nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("google.%s mode = %v, want 0600", f, fi)
		}
	}
	apps := Set{Loyalsoldier, "applications"}
	if !cache.Has(apps, YAML) || !cache.Has(apps, SRS) {
		t.Error("applications should have yaml and srs")
	}
	if fi, _ := os.Stat(cache.Dir); fi.Mode().Perm() != 0o700 {
		t.Errorf("cache dir mode = %v", fi.Mode())
	}
	if entries, _ := os.ReadDir(cache.Dir); len(entries) != 11*2 {
		t.Errorf("cache dir has %d entries, want %d and no leftover temp files", len(entries), 11*2)
	}
}

// 过了一个 3 点才更新；同一个 3 点之后不重复下载。
func TestUpdaterSchedule(t *testing.T) {
	ctx := context.Background()
	now := at(10, 4, 0)
	fetch := &fakeFetcher{files: tableFiles()}
	u, _ := newTestUpdater(t, UpdaterConfig{Fetch: fetch, Compile: &fakeCompiler{}, Now: func() time.Time { return now }})
	if err := u.Update(ctx); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name  string
		now   time.Time
		fetch int
	}{
		{"same day, evening", at(10, 20, 0), 0},
		{"next day before 3", at(11, 2, 59), 0},
		{"next day after 3", at(11, 3, 1), 11},
	} {
		fetch.calls, now = nil, tt.now
		if err := u.Update(ctx); err != nil || len(fetch.calls) != tt.fetch {
			t.Errorf("%s: err %v, downloads %d, want %d", tt.name, err, len(fetch.calls), tt.fetch)
		}
	}
}

// 编译失败（核心没装好）：yaml 照常更新，旧 srs 保留；修好之后用缓存的 yaml 重新编译，不再下载。
func TestUpdaterCompileFailure(t *testing.T) {
	ctx := context.Background()
	now := at(10, 4, 0)
	files := tableFiles()
	fetch := &fakeFetcher{files: files}
	comp := &fakeCompiler{}
	u, cache := newTestUpdater(t, UpdaterConfig{Fetch: fetch, Compile: comp, Now: func() time.Time { return now }})
	if err := u.Update(ctx); err != nil {
		t.Fatal(err)
	}
	google := Set{Loyalsoldier, "google"}
	oldSRS, _ := os.ReadFile(cache.Path(google, SRS))

	now = at(11, 4, 0)
	files[upstreamURL(google, YAML)] = "payload:\n  - '+.new.example'\n"
	comp.err = errors.New("sing-box is not installed")
	err := u.Update(ctx)
	if err == nil || !strings.Contains(err.Error(), "sing-box is not installed") {
		t.Fatalf("err = %v, want the compile failure", err)
	}
	if got, _ := os.ReadFile(cache.Path(google, YAML)); !strings.Contains(string(got), "new.example") {
		t.Errorf("yaml = %q, want the new list even though compiling failed", got)
	}
	if got, _ := os.ReadFile(cache.Path(google, SRS)); string(got) != string(oldSRS) {
		t.Errorf("srs = %q, want the old one kept", got)
	}

	comp.err, fetch.calls = nil, nil
	if err := u.Update(ctx); err != nil || len(fetch.calls) != 0 {
		t.Errorf("after the fix: err %v, downloads %v, want none", err, fetch.calls)
	}
	if got, _ := os.ReadFile(cache.Path(google, SRS)); !strings.Contains(string(got), "new.example") {
		t.Errorf("srs = %q, want it rebuilt from the cached yaml", got)
	}
}

// 上游返回了不是规则集的东西（错误页）：不覆盖旧文件；一个集合失败不影响其他集合。
func TestUpdaterRejectsGarbage(t *testing.T) {
	ctx := context.Background()
	now := at(10, 4, 0)
	files := tableFiles()
	fetch := &fakeFetcher{files: files}
	u, cache := newTestUpdater(t, UpdaterConfig{Fetch: fetch, Compile: &fakeCompiler{}, Now: func() time.Time { return now }})
	if err := u.Update(ctx); err != nil {
		t.Fatal(err)
	}
	google, apple := Set{Loyalsoldier, "google"}, Set{Loyalsoldier, "apple"}
	old, _ := os.ReadFile(cache.Path(google, YAML))

	now = at(11, 4, 0)
	files[upstreamURL(google, YAML)] = "<html>rate limited</html>"
	files[upstreamURL(apple, YAML)] = "payload:\n  - '+.fresh.example'\n"
	err := u.Update(ctx)
	if err == nil || !strings.Contains(err.Error(), "loyalsoldier-google") {
		t.Errorf("err = %v, want the failing set named", err)
	}
	if got, _ := os.ReadFile(cache.Path(google, YAML)); string(got) != string(old) {
		t.Errorf("google yaml = %q, want the old file", got)
	}
	if got, _ := os.ReadFile(cache.Path(apple, YAML)); !strings.Contains(string(got), "fresh.example") {
		t.Errorf("apple yaml = %q, want it updated despite google failing", got)
	}
}

type fixedRouteSets []Set

func (f fixedRouteSets) RuleSets(context.Context) ([]Set, error) { return f, nil }

// 服务端路由规则引用的规则集：geoip 只下载 srs（直接取上游的），表外的 Loyalsoldier 集合也更新；
// 与分流表共用的不重复下载。新得到（之前没有缓存）的 srs 才调用 RouteSetsAdded，刷新已有的不调用（sing-box 自己监视文件）。
func TestUpdaterRouteSets(t *testing.T) {
	ctx := context.Background()
	now := at(10, 4, 0)
	cn, gfw, google := Set{GeoIP, "cn"}, Set{Loyalsoldier, "gfw"}, Set{Loyalsoldier, "google"}
	files := tableFiles()
	files[upstreamURL(cn, SRS)] = "SRS\x02cn"
	files[upstreamURL(gfw, YAML)] = "payload:\n  - '+.gfw.example'\n"
	fetch := &fakeFetcher{files: files}
	added := 0
	routes := fixedRouteSets{cn, gfw, google}
	u, cache := newTestUpdater(t, UpdaterConfig{
		Fetch: fetch, Compile: &fakeCompiler{}, Now: func() time.Time { return now },
		Routes: routes, RouteSetsAdded: func(context.Context) { added++ },
	})
	if err := u.Update(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(cache.Path(cn, SRS)); string(got) != "SRS\x02cn" || cache.Has(cn, YAML) {
		t.Errorf("geoip cn cached as %q, want only the upstream srs", got)
	}
	if !cache.Has(gfw, SRS) {
		t.Error("gfw (a route-only Loyalsoldier set) has no srs")
	}
	if len(fetch.calls) != 13 || added != 1 { // 表里 11 个，加 gfw 与 geoip cn；google 与表共用
		t.Errorf("downloads %d, RouteSetsAdded called %d times", len(fetch.calls), added)
	}
	// 次日刷新：文件换了内容，但配置不变，不用 Apply。
	now = at(11, 4, 0)
	if err := u.Update(ctx); err != nil || added != 1 {
		t.Errorf("refresh: err %v, added %d", err, added)
	}
	// 新的 geoip 下载失败：不通知；之后成功了再通知。
	us := Set{GeoIP, "us"}
	u.cfg.Routes = fixedRouteSets{us}
	if err := u.Update(ctx); err == nil || added != 1 {
		t.Errorf("failed download: err %v, added %d", err, added)
	}
	files[upstreamURL(us, SRS)] = "SRS\x02us"
	if err := u.Update(ctx); err != nil || added != 2 {
		t.Errorf("new rule set: err %v, added %d", err, added)
	}
	// geoip 上游返回错误页：不写进缓存。
	jp := Set{GeoIP, "jp"}
	u.cfg.Routes = fixedRouteSets{jp}
	files[upstreamURL(jp, SRS)] = "<html>"
	if err := u.Update(ctx); err == nil || cache.Has(jp, SRS) {
		t.Errorf("garbage geoip: err %v, cached %v", err, cache.Has(jp, SRS))
	}
}

// 路由规则变了：Run 不等下一个间隔，马上下载新引用的规则集；ctx 取消后退出。
func TestUpdaterRunsOnRoutesChange(t *testing.T) {
	cn := Set{GeoIP, "cn"}
	files := tableFiles()
	files[upstreamURL(cn, SRS)] = "SRS\x02cn"
	routes := &mutableRouteSets{}
	changed := make(chan struct{}, 1)
	u, cache := newTestUpdater(t, UpdaterConfig{
		Fetch: &fakeFetcher{files: files}, Compile: &fakeCompiler{}, Every: time.Hour,
		Routes: routes, RoutesChanged: changed,
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { u.Run(ctx); close(done) }()
	waitHas := func(s Set, f Format, why string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for !cache.Has(s, f) {
			if time.Now().After(deadline) {
				t.Fatal(why)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	waitHas(Set{Loyalsoldier, "google"}, SRS, "the first check did not download the table's sets")

	routes.set(cn)
	changed <- struct{}{}
	waitHas(cn, SRS, "a route change did not trigger a download")
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
}

type mutableRouteSets struct {
	mu   sync.Mutex
	sets []Set
}

func (m *mutableRouteSets) set(s ...Set) { m.mu.Lock(); m.sets = s; m.mu.Unlock() }
func (m *mutableRouteSets) RuleSets(context.Context) ([]Set, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sets, nil
}

// 下载哪些规则集由 Table 给的（订阅分流表里启用的行）决定，不再是写死的默认表：只下载 gfw，默认表里的其他集合不请求。
func TestUpdaterDownloadsEnabledTableSets(t *testing.T) {
	gfw := Set{Loyalsoldier, "gfw"}
	files := map[string]string{upstreamURL(gfw, YAML): "payload:\n  - '+.gfw.example'\n"}
	fetch := &fakeFetcher{files: files}
	u, cache := newTestUpdater(t, UpdaterConfig{
		Fetch: fetch, Compile: &fakeCompiler{}, Now: func() time.Time { return at(10, 4, 0) },
		Table: fixedRouteSets{gfw},
	})
	if err := u.Update(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !cache.Has(gfw, YAML) || !cache.Has(gfw, SRS) {
		t.Error("gfw was not downloaded")
	}
	for _, url := range fetch.calls {
		if url != upstreamURL(gfw, YAML) {
			t.Errorf("unexpected download %s", url)
		}
	}
}

// 分流表变了：Run 不等下一个间隔，马上下载新启用的规则集。
func TestUpdaterRunsOnTableChange(t *testing.T) {
	google, gfw := Set{Loyalsoldier, "google"}, Set{Loyalsoldier, "gfw"}
	files := tableFiles()
	files[upstreamURL(gfw, YAML)] = "payload:\n  - '+.gfw.example'\n"
	table := &mutableRouteSets{sets: []Set{google}}
	changed := make(chan struct{}, 1)
	u, cache := newTestUpdater(t, UpdaterConfig{
		Fetch: &fakeFetcher{files: files}, Compile: &fakeCompiler{}, Every: time.Hour,
		Table: table, TableChanged: changed,
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { u.Run(ctx); close(done) }()
	waitFor := func(s Set, why string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for !cache.Has(s, SRS) {
			if time.Now().After(deadline) {
				t.Fatal(why)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	waitFor(google, "the first check did not download the enabled sets")
	table.set(google, gfw)
	changed <- struct{}{}
	waitFor(gfw, "a table change did not trigger a download")
	cancel()
	<-done
}
