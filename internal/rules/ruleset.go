package rules

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/faillog"
)

// GeoIPUpstream 是 geoip 规则集的来源：Loyalsoldier/geoip 的 release 分支，srs 目录里每个国家或服务一份（cn、telegram…）。
// 中国大陆的 IP 段取自 gaoyifan/china-operator-ip，比 MaxMind 的新。只给服务端的路由规则用（订阅的分流表不引用 geoip 规则集）。
// 写死在代码里：要换来源就改这里。
const GeoIPUpstream = "https://raw.githubusercontent.com/Loyalsoldier/geoip/release/"

// upstreamURL 是规则集 s 在格式 f 下的上游地址；没有这种组合时返回空串。
// Loyalsoldier 的规则集只有 yaml 文本一种上游格式，sing-box 的 srs 由面板从它生成。
func upstreamURL(s Set, f Format) string {
	switch {
	case s.Kind == Loyalsoldier && f == YAML:
		return LoyalsoldierUpstream + s.Name + ".txt"
	case s.Kind == GeoIP && f == SRS:
		return GeoIPUpstream + "srs/" + s.Name + ".srs"
	}
	return ""
}

// dailyHour 是每天更新规则集的本地时刻（点）：上游每天构建一次，凌晨拉取、客户端白天拿到的是新的。
const dailyHour = 3

// lastSlot 是不晚于 now 的最近一个本地 dailyHour:00。缓存里早于它的文件就是过期的。
func lastSlot(now time.Time) time.Time {
	t := time.Date(now.Year(), now.Month(), now.Day(), dailyHour, 0, 0, 0, now.Location())
	if t.After(now) {
		t = t.AddDate(0, 0, -1)
	}
	return t
}

// formatsFor 是规则集 s 要缓存的格式：geoip 只有 srs；Loyalsoldier 的是 yaml（Clash 原样用）与 sing-box 的 srs。
func formatsFor(s Set) []Format {
	switch s.Kind {
	case GeoIP:
		return []Format{SRS}
	case Loyalsoldier:
		return []Format{YAML, SRS}
	}
	return nil
}

// Cache 是规则集文件在数据目录里的缓存（<数据目录>/rules/，文件名是 Set.File）。面板把它们经订阅地址提供给客户端，
// 而不是让客户端直接去上游下载：客户端拉得到订阅就连得上面板，上游（GitHub）在一些网络里连不上。
type Cache struct {
	Dir string
}

// Has 报告规则集 s 的 f 格式是否已经缓存。
func (c Cache) Has(s Set, f Format) bool {
	fi, err := os.Stat(c.Path(s, f))
	return err == nil && fi.Mode().IsRegular()
}

// Open 打开缓存的文件；没有时返回的错误满足 errors.Is(err, fs.ErrNotExist)。
func (c Cache) Open(s Set, f Format) (*os.File, error) {
	return os.Open(c.Path(s, f))
}

// Path 是规则集 s 的 f 格式在缓存里的路径。sing-box 服务端的路由规则（5.2）直接以 local 规则集引用这个文件。
func (c Cache) Path(s Set, f Format) string { return filepath.Join(c.Dir, s.File(f)) }

// write 原子地替换缓存文件：先写同目录的临时文件再改名，读的一方（订阅下载）要么看到旧文件、要么看到完整的新文件。
func (c Cache) write(s Set, f Format, data []byte, at time.Time) error {
	if err := os.MkdirAll(c.Dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(c.Dir, ".download-*") // CreateTemp 建的文件就是 0600
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // 改名成功后它已不存在，这里只清理失败的情况
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	// 先落盘再改名：XFS 上没 fsync 的文件崩溃后可能是 0 字节，而 Has/fresh 会把它当作有效缓存信 24 小时。
	// 目录不用 sync：丢了这次改名只是留下旧文件。
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	// 修改时间记 Updater 的时钟（而不是写文件的真实时刻）：过期与否比的就是它与 lastSlot，两边用同一个时钟，测试才可控。
	if err := os.Chtimes(tmp.Name(), at, at); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), c.Path(s, f))
}

// stale 报告规则集 s 的 f 格式缓存是否缺失、或早于 slot（最近一个更新时刻）。
func (c Cache) stale(s Set, f Format, slot time.Time) bool {
	fi, err := os.Stat(c.Path(s, f))
	return err != nil || fi.ModTime().Before(slot)
}

// Compiler 把 sing-box 规则集的源格式 JSON 编成 srs，由核心管理器（core.Manager）实现：
// 编译要用服务器上的 sing-box，面板自己不会编。
type Compiler interface {
	Compile(ctx context.Context, sourceJSON []byte) ([]byte, error)
}

// Fetcher 下载一个地址的内容。HTTPFetcher 是真实的实现，测试里换成假的。
type Fetcher interface {
	Fetch(ctx context.Context, url string) ([]byte, error)
}

// RouteSets 是 sing-box 服务端路由规则（route 包，5.2）引用的规则集，*route.RuleService 实现。
type RouteSets interface {
	RuleSets(ctx context.Context) ([]Set, error)
}

// TableSource 给出订阅分流表里启用的规则集，*Service 实现。
type TableSource interface {
	RuleSets(ctx context.Context) ([]Set, error)
}

// UpdaterConfig 是 Updater 的依赖；Cache、Fetch、Compile 必填，其余取默认。
type UpdaterConfig struct {
	Cache   Cache
	Fetch   Fetcher
	Compile Compiler
	Every   time.Duration // 检查间隔，默认 1 小时
	// Table 是订阅分流表里启用的规则集（管理员在设置里增删、启停），可以为空：为空时按默认表引用的集合（TableSets）。
	Table TableSource
	// TableChanged 有信号时立即检查（Service.Changed：改了分流表），可以为空。
	TableChanged <-chan struct{}
	// Routes 是服务端路由规则引用的规则集，可以为空。它们只需要 sing-box 的 srs 一种格式。
	Routes RouteSets
	// RoutesChanged 有信号时立即检查（RuleService.Changed：改了路由规则），可以为空。
	RoutesChanged <-chan struct{}
	// RouteSetsAdded 在一次检查新得到（之前没有缓存的）路由规则用的 srs 之后同步调用，可以为空：
	// 引用它的规则此前因文件不存在没进 sing-box 配置（见 core.Builder），要重新 Apply 才上线。
	// 已缓存的文件刷新内容不调用：sing-box 监视着 local 规则集的文件，替换后自己重新加载，配置也没变。
	RouteSetsAdded func(ctx context.Context)
	Now            func() time.Time
	Log            *slog.Logger
}

// Updater 让订阅分流表引用的规则集（yaml、srs 各一份）与服务端路由规则引用的规则集保持新鲜：
// 每天本地 3 点更新一次；缓存里缺的立刻补上（新装或重启后不必等到次日）。
// 失败只记日志、保留旧文件，下一次检查（默认一小时后）再试；订阅照常渲染，拿不到的规则集由渲染器省略，
// 服务端略去引用它的路由规则。
type Updater struct {
	cfg   UpdaterConfig
	fails *faillog.Reporter
}

func NewUpdater(cfg UpdaterConfig) (*Updater, error) {
	if cfg.Cache.Dir == "" || cfg.Fetch == nil || cfg.Compile == nil {
		return nil, errors.New("rules: Cache, Fetch and Compile are required")
	}
	if cfg.Every <= 0 {
		cfg.Every = time.Hour
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Updater{cfg: cfg, fails: faillog.New(cfg.Log, "rule set update failed, keeping the cached files", "rule set update recovered")}, nil
}

// Run 立即检查一次，之后每隔 Every、以及每次 RoutesChanged 或 TableChanged 有信号时检查一次，直到 ctx 取消。
// 改了路由规则要马上下载：规则集没缓存时引用它的规则进不了 sing-box 配置。检查间隔比一天短得多，失败的按这个间隔重试。
func (u *Updater) Run(ctx context.Context) {
	t := time.NewTicker(u.cfg.Every)
	defer t.Stop()
	for {
		if err := u.Update(ctx); ctx.Err() == nil {
			u.fails.Report(err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-u.cfg.RoutesChanged:
		case <-u.cfg.TableChanged:
		}
	}
}

// Update 更新缺失或过期的规则集。一个集合失败不影响其他集合，所有失败合在一起返回；失败的文件保持原样。
func (u *Updater) Update(ctx context.Context) error {
	now := u.cfg.Now()
	slot := lastSlot(now)
	sets := TableSets()
	route := map[Set]bool{} // 路由规则要用的集合
	var errs []error
	if u.cfg.Table != nil {
		ts, err := u.cfg.Table.RuleSets(ctx)
		if err != nil {
			// 读不到就退回默认表引用的集合：宁可多下载，也不让订阅引用的规则集过期。
			errs = append(errs, fmt.Errorf("read the subscription rules: %w", err))
		} else {
			sets = ts
		}
	}
	if u.cfg.Routes != nil {
		rs, err := u.cfg.Routes.RuleSets(ctx)
		if err != nil {
			errs = append(errs, fmt.Errorf("read the route rules: %w", err))
		}
		for _, s := range rs {
			route[s] = true
			if !slices.Contains(sets, s) {
				sets = append(sets, s)
			}
		}
	}
	added := false
	for _, s := range sets {
		existed := u.cfg.Cache.Has(s, SRS)
		if err := u.refresh(ctx, s, slot, now); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", s.Tag(), err))
		}
		added = added || (route[s] && !existed && u.cfg.Cache.Has(s, SRS))
	}
	if added && u.cfg.RouteSetsAdded != nil {
		u.cfg.RouteSetsAdded(ctx)
	}
	return errors.Join(errs...)
}

// refresh 让规则集 s 的各格式都不早于 slot。
func (u *Updater) refresh(ctx context.Context, s Set, slot, now time.Time) error {
	fs := formatsFor(s)
	if len(fs) == 0 {
		return fmt.Errorf("unsupported rule set kind %q", s.Kind)
	}
	if !slices.ContainsFunc(fs, func(f Format) bool { return u.cfg.Cache.stale(s, f, slot) }) {
		return nil
	}
	if s.Kind == GeoIP {
		body, err := u.cfg.Fetch.Fetch(ctx, upstreamURL(s, SRS))
		if err != nil {
			return err
		}
		if err := checkSRS(body); err != nil {
			return err
		}
		return u.cfg.Cache.write(s, SRS, body, now)
	}
	return u.refreshLoyalsoldier(ctx, s, slot, now)
}

// refreshLoyalsoldier 更新 Loyalsoldier 的一个规则集：yaml 过期才下载，srs 从 yaml 派生。
// yaml 已是新的而派生文件缺失或过期时（上一次编译失败），直接用缓存的 yaml 重新派生，不再下载：
// 核心没装好时每小时重试也不会反复拉取几 MB 的列表。
func (u *Updater) refreshLoyalsoldier(ctx context.Context, s Set, slot, now time.Time) error {
	behavior, ok := LoyalsoldierBehavior(s.Name)
	if !ok {
		return errors.New("unknown rule set")
	}
	c := u.cfg.Cache
	refreshed := c.stale(s, YAML, slot)
	var body []byte
	var err error
	if refreshed {
		if body, err = u.cfg.Fetch.Fetch(ctx, upstreamURL(s, YAML)); err != nil {
			return err
		}
	} else if body, err = os.ReadFile(c.Path(s, YAML)); err != nil {
		return err
	}
	items, err := PayloadItems(body, behavior == "classical")
	if err != nil {
		return err
	}
	if refreshed {
		if err := c.write(s, YAML, body, now); err != nil {
			return err
		}
	}
	if refreshed || c.stale(s, SRS, slot) {
		if err := u.compile(ctx, s, behavior, items, now); err != nil {
			return fmt.Errorf("srs: %w", err)
		}
	}
	return nil
}

func (u *Updater) compile(ctx context.Context, s Set, behavior string, items []string, now time.Time) error {
	src, err := SingBoxSource(behavior, items)
	if err != nil {
		return err
	}
	srs, err := u.cfg.Compile.Compile(ctx, src)
	if err != nil {
		return err
	}
	if err := checkSRS(srs); err != nil {
		return err
	}
	return u.cfg.Cache.write(s, SRS, srs, now)
}

// checkSRS 粗查内容确实是 sing-box 的规则集（挡住错误页、截断的空文件）。
func checkSRS(body []byte) error {
	if !bytes.HasPrefix(body, []byte("SRS")) {
		return errors.New("not a sing-box rule set (bad magic)")
	}
	return nil
}

// maxDownload 是单个规则集文件的大小上限。最大的 reject 列表约 3 MB（编出的 srs 与派生的 JSON 不经过下载），留足余量。
const maxDownload = 32 << 20

// HTTPFetcher 只用 https 下载（重定向到 http 也拒绝），有超时与大小上限。
type HTTPFetcher struct {
	Client *http.Client
}

func NewHTTPFetcher() HTTPFetcher {
	return HTTPFetcher{Client: &http.Client{
		Timeout: 2 * time.Minute,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if req.URL.Scheme != "https" || len(via) >= 5 {
				return errors.New("refusing a non-https or too long redirect")
			}
			return nil
		},
	}}
}

func (h HTTPFetcher) Fetch(ctx context.Context, url string) ([]byte, error) {
	if !strings.HasPrefix(url, "https://") {
		return nil, errors.New("only https downloads are allowed")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := h.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDownload+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxDownload {
		return nil, fmt.Errorf("larger than %d bytes", maxDownload)
	}
	return body, nil
}
