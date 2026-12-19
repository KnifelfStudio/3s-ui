package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/store"
)

// 保留的版本数（含当前与上一个）与发行版列表的缓存时间。未认证的 GitHub API 每小时只给 60 次，
// 失败也缓存一会儿：被墙时每次打开页面都要等满超时。
const (
	defaultKeepVersions = 3
	releasesTTL         = 10 * time.Minute
	releasesErrTTL      = time.Minute
)

// ErrReleasesUnavailable 表示取不到发行版列表（离线、被墙、限流），此时仍可手动上传。
var ErrReleasesUnavailable = errors.New("the release list is not available")

// OpKind 是版本管理的一次操作。
type OpKind string

const (
	OpInstall  OpKind = "install"  // 从发行版来源下载安装并切换
	OpUpload   OpKind = "upload"   // 上传的核心，安装并切换
	OpSwitch   OpKind = "switch"   // 切换到已安装的版本
	OpRollback OpKind = "rollback" // 切回上一个版本
)

// OpStage 是进行中的操作走到了哪一步。
type OpStage string

const (
	StageDownloading OpStage = "downloading"
	StageVerifying   OpStage = "verifying" // 解包、运行 version、认版本号与能力
	StageSwitching   OpStage = "switching" // 按新核心生成配置、check、重启、健康检查（失败自动回滚）
)

// Op 是进行中的操作。
type Op struct {
	Kind      OpKind
	Target    string // 版本号；上传的核心在认出版本号之前为空
	Stage     OpStage
	StartedAt time.Time
}

// OpResult 是最近一次操作的结果。Err 为 nil 即成功；ID 是装上或切换到的版本（失败时可能已装上但没切换）。
type OpResult struct {
	Kind       OpKind
	Target     string
	ID         string
	Err        error
	StartedAt  time.Time
	FinishedAt time.Time
}

// VersionsView 是版本管理的全貌。
type VersionsView struct {
	CustomPath string // 设置里指定的核心路径；非空时版本管理不接管
	Current    string // 当前版本的 id；空表示用的是没纳管的 <核心目录>/sing-box，或者没有核心
	Previous   string
	Installed  []InstalledVersion
	Keep       int
	Op         *Op
	Last       *OpResult
}

// AvailableRelease 是来源里的一个版本，标上它与当前核心的关系。
type AvailableRelease struct {
	Release
	Newer     bool // 比当前版本新（没有当前版本时都算新）
	Installed bool // 已装有这个版本号的核心（不一定是同一个二进制）
}

// ReleaseList 是来源里的版本，从新到旧。Err 非 nil 表示这次没取到（页面照常显示，提示可以手动上传）。
type ReleaseList struct {
	Source    ReleaseSourceConfig
	OS, Arch  string
	Releases  []AvailableRelease
	Err       error
	FetchedAt time.Time
}

// VersionsConfig 是 Versions 的依赖。Now 为空时用 time.Now。
type VersionsConfig struct {
	Manager *Manager
	Source  ReleaseSource
	Log     *slog.Logger
	Now     func() time.Time
}

// Versions 是核心的版本管理：纳管已有的核心、从发行版来源安装、上传、切换、回滚、删除、按份数清理。
//
// 换核心只经 Manager.switchBinary，在一个数据库事务里改 core.version 并重启核心，所以遵守 Manager 的加锁顺序，
// 失败时事务回滚、Manager 用旧二进制把核心拉回来。会运行新二进制的操作同一时间只有一个（其余 409），
// 在 Run 的协程里异步执行，进度与结果经 List 查询。
type Versions struct {
	m            *Manager
	src          ReleaseSource
	log          *slog.Logger
	now          func() time.Time
	goos, goarch string
	keep         int

	busy atomic.Bool // 有操作占着（含请求里还在做的检查）
	jobs chan job    // 容量 1：busy 保证至多一个

	mu   sync.Mutex
	op   *Op
	last *OpResult

	relMu sync.Mutex // 也让并发的列表请求只发一次 API 请求
	rel   releaseCache
}

type job struct {
	op  Op
	run func(ctx context.Context) (id string, err error)
}

type releaseCache struct {
	src  ReleaseSourceConfig
	at   time.Time
	list []Release
	err  error
}

func NewVersions(cfg VersionsConfig) (*Versions, error) {
	if cfg.Manager == nil || cfg.Source == nil {
		return nil, errors.New("core: Manager and Source are required")
	}
	if cfg.Log == nil {
		cfg.Log = cfg.Manager.opts.Log
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Versions{
		m: cfg.Manager, src: cfg.Source, log: cfg.Log, now: cfg.Now,
		goos: runtime.GOOS, goarch: runtime.GOARCH, keep: defaultKeepVersions,
		jobs: make(chan job, 1),
	}, nil
}

// Run 执行排队的操作，直到 ctx 取消。必须在核心停止之前结束（它会重启核心）。
func (v *Versions) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case j := <-v.jobs:
			id, err := j.run(ctx)
			// 每个操作之后都清理，不只是切换成功时：装上却没切换（缺统计、check 不过、起不来）的版本同样占份数。
			v.prune(ctx)
			v.finish(j.op, id, err)
		}
	}
}

// Prepare 在面板启动、拉起核心之前调用一次：清掉上次没收拾的暂存，并纳管已有的核心（见 adopt）。
func (v *Versions) Prepare(ctx context.Context) error {
	v.m.cleanStaging()
	return v.adopt(ctx)
}

// adopt 把没纳管的 <核心目录>/sing-box（Docker 入口脚本与安装脚本放内置核心的地方，也是版本管理之前的默认路径）
// 复制进 versions/ 并记为当前版本。原文件留在原处：入口脚本只在它不存在时才复制内置核心，删了它每次启动都会再放一份。
// 已纳管、设置里指定了核心路径、或者根本没有核心时什么也不做。它会运行这个二进制的 version——它本来就是马上要运行的核心。
func (v *Versions) adopt(ctx context.Context) error {
	custom, cur, _, err := v.state(ctx, v.m.opts.DB)
	if err != nil || custom != "" {
		return err
	}
	if validVersionID(cur) && fileExists(v.m.versionBinary(cur)) {
		return nil
	}
	legacy := filepath.Join(v.m.dir, defaultBinaryName)
	if err := CheckBinaryFile(legacy); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("adopt %s: %w", legacy, err)
	}
	f, err := os.Open(legacy)
	if err != nil {
		return fmt.Errorf("adopt %s: %w", legacy, err)
	}
	defer f.Close()
	st, err := v.m.stage(f)
	if err != nil {
		return fmt.Errorf("adopt %s: %w", legacy, err)
	}
	iv, err := v.m.commit(ctx, st, "adopted", v.now())
	if err != nil {
		return fmt.Errorf("adopt %s: %w", legacy, err)
	}
	err = v.m.opts.DB.WithTx(ctx, func(q store.Querier) error {
		s := store.NewSettings(q)
		prev, err := settingOrEmpty(ctx, s, SettingPreviousVersion)
		if err != nil {
			return err
		}
		if !validVersionID(prev) || !fileExists(v.m.versionBinary(prev)) {
			prev = ""
		}
		if err := s.Set(ctx, SettingVersion, iv.ID); err != nil {
			return err
		}
		return s.Set(ctx, SettingPreviousVersion, prev)
	})
	if err != nil {
		return fmt.Errorf("record the adopted core: %w", err)
	}
	v.log.Info("adopted the existing sing-box into version management", "version", iv.ID)
	return nil
}

// state 读版本管理的三项设置：自定义的核心路径、当前与上一个版本。
func (v *Versions) state(ctx context.Context, q store.Querier) (custom, current, previous string, err error) {
	s := store.NewSettings(q)
	if custom, err = settingOrEmpty(ctx, s, SettingBinaryPath); err != nil {
		return
	}
	if current, err = settingOrEmpty(ctx, s, SettingVersion); err != nil {
		return
	}
	previous, err = settingOrEmpty(ctx, s, SettingPreviousVersion)
	return
}

// List 返回已安装的版本、当前与上一个、进行中的操作与最近一次结果。不运行任何程序。
func (v *Versions) List(ctx context.Context) (VersionsView, error) {
	custom, cur, prev, err := v.state(ctx, v.m.opts.DB)
	if err != nil {
		return VersionsView{}, err
	}
	all, err := v.m.installedVersions()
	if err != nil {
		return VersionsView{}, err
	}
	// 记录指向的目录不在了就当作没有，与 Manager.managedBinary 的退回一致。
	has := func(id string) bool {
		return slices.ContainsFunc(all, func(iv InstalledVersion) bool { return iv.ID == id })
	}
	if !has(cur) {
		cur = ""
	}
	if !has(prev) {
		prev = ""
	}
	view := VersionsView{CustomPath: custom, Current: cur, Previous: prev, Installed: all, Keep: v.keep}
	v.mu.Lock()
	if v.op != nil {
		op := *v.op
		view.Op = &op
	}
	if v.last != nil {
		last := *v.last
		view.Last = &last
	}
	v.mu.Unlock()
	return view, nil
}

// Source 是设置里的发行版来源，没设置过就是官方仓库。
func (v *Versions) Source(ctx context.Context) (ReleaseSourceConfig, error) {
	raw, err := settingOrEmpty(ctx, store.NewSettings(v.m.opts.DB), SettingReleaseSource)
	if err != nil || raw == "" {
		return DefaultReleaseSource, err
	}
	var c ReleaseSourceConfig
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return ReleaseSourceConfig{}, fmt.Errorf("setting %s: %w", SettingReleaseSource, err)
	}
	return c.Normalize()
}

// SetSource 保存发行版来源。它不下载也不运行任何东西。
func (v *Versions) SetSource(ctx context.Context, c ReleaseSourceConfig) (ReleaseSourceConfig, error) {
	c, err := c.Normalize()
	if err != nil {
		return ReleaseSourceConfig{}, err
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return ReleaseSourceConfig{}, err
	}
	if err := store.NewSettings(v.m.opts.DB).Set(ctx, SettingReleaseSource, string(raw)); err != nil {
		return ReleaseSourceConfig{}, err
	}
	return c, nil
}

// Releases 返回来源里的版本（缓存几分钟）。取不到时 list.Err 说明原因、返回的 error 仍为 nil：页面照常可用。
func (v *Versions) Releases(ctx context.Context) (ReleaseList, error) {
	src, err := v.Source(ctx)
	if err != nil {
		return ReleaseList{}, err
	}
	view, err := v.List(ctx)
	if err != nil {
		return ReleaseList{}, err
	}
	curVersion := ""
	for _, iv := range view.Installed {
		if iv.ID == view.Current {
			curVersion = iv.Version
		}
	}

	v.relMu.Lock()
	c := v.rel
	ttl := releasesTTL
	if c.err != nil {
		ttl = releasesErrTTL
	}
	if c.src != src || c.at.IsZero() || v.now().Sub(c.at) > ttl {
		// 脱离请求的取消：关掉页面不该让一个"被取消"的错误缓存一分钟；Releases 自己有超时。
		list, ferr := v.src.Releases(context.WithoutCancel(ctx), src, v.goos, v.goarch)
		if ferr != nil {
			ferr = fmt.Errorf("%w: %v", ErrReleasesUnavailable, ferr)
		}
		slices.SortStableFunc(list, func(a, b Release) int { return CompareVersions(b.Version, a.Version) })
		c = releaseCache{src: src, at: v.now(), list: list, err: ferr}
		v.rel = c
	}
	v.relMu.Unlock()

	out := ReleaseList{Source: src, OS: v.goos, Arch: v.goarch, Err: c.err, FetchedAt: c.at}
	for _, r := range c.list {
		out.Releases = append(out.Releases, AvailableRelease{
			Release:   r,
			Newer:     curVersion == "" || CompareVersions(r.Version, curVersion) > 0,
			Installed: slices.ContainsFunc(view.Installed, func(iv InstalledVersion) bool { return iv.Version == r.Version }),
		})
	}
	return out, nil
}

// requireManaged 在设置里指定了核心路径时拒绝：那是管理员自己的二进制，版本管理不替他换。
func (v *Versions) requireManaged(ctx context.Context) error {
	custom, _, _, err := v.state(ctx, v.m.opts.DB)
	if err == nil && custom != "" {
		return ErrCustomBinary
	}
	return err
}

// Install 从来源下载 version 并切换过去。不运行程序的检查（来源里有这个版本、有本机的资产、有摘要）同步做，
// 下载、校验、运行与切换在 Run 的协程里异步进行。新核心不带 with_v2ray_api 且 accept 为假时，它装上但不切换（结果是 ErrNoStats）。
func (v *Versions) Install(ctx context.Context, version string, accept bool) error {
	if err := v.requireManaged(ctx); err != nil {
		return err
	}
	ver, err := NormalizeVersion(version)
	if err != nil {
		return invalid("%v", err)
	}
	list, err := v.Releases(ctx)
	if err != nil {
		return err
	}
	if list.Err != nil {
		return list.Err
	}
	i := slices.IndexFunc(list.Releases, func(r AvailableRelease) bool { return r.Version == ver })
	if i < 0 {
		return fmt.Errorf("%w: %s is not in the releases of %s", ErrVersionNotFound, ver, list.Source.Repo)
	}
	rel := list.Releases[i].Release
	switch {
	case rel.Asset == "":
		return invalid("release %s has no asset named %s", rel.Tag, list.Source.assetName(ver, v.goos, v.goarch))
	case rel.SHA256 == "":
		// 没有摘要就无从确认下载的就是发布的那个文件；可以自己下载核对后上传。
		return invalid("GitHub gives no sha256 digest for %s, so the download cannot be verified; download and upload it yourself", rel.Asset)
	case rel.Size > maxPackageBytes:
		return invalid("%s is larger than %d MiB", rel.Asset, maxPackageBytes>>20)
	}
	source := "github:" + list.Source.Repo
	return v.start(Op{Kind: OpInstall, Target: ver, Stage: StageDownloading}, nil,
		func(ctx context.Context) (string, error) {
			pkg, err := v.download(ctx, rel)
			if err != nil {
				return "", err
			}
			defer func() { _ = pkg.Close(); _ = os.Remove(pkg.Name()) }()
			v.progress(StageVerifying)
			return v.installAndSwitch(ctx, pkg, source, accept)
		})
}

// Upload 安装上传的核心（tar.gz 或二进制本身）并切换过去。解包与格式检查（不运行程序）同步做，传错了文件马上得到错误。
// 这是带流量统计的升级路径：上传自己编译（make core）的核心。
func (v *Versions) Upload(ctx context.Context, r io.Reader, accept bool) error {
	if err := v.requireManaged(ctx); err != nil {
		return err
	}
	var st staged
	prepare := func() error {
		var err error
		st, err = v.m.stage(r)
		return err
	}
	return v.start(Op{Kind: OpUpload, Stage: StageVerifying}, prepare, func(ctx context.Context) (string, error) {
		iv, err := v.m.commit(ctx, st, "upload", v.now())
		if err != nil {
			return "", err
		}
		return iv.ID, v.switchTo(ctx, iv, accept)
	})
}

// Switch 切换到已安装的版本 id。
func (v *Versions) Switch(ctx context.Context, id string, accept bool) error {
	return v.switchRequest(ctx, OpSwitch, id, accept)
}

// Rollback 切回上一个版本，与 Switch 走同一条路（之后"上一个"就是刚才的当前版本，再回滚一次即回来）。
func (v *Versions) Rollback(ctx context.Context, accept bool) error {
	view, err := v.List(ctx)
	if err != nil {
		return err
	}
	if view.Previous == "" {
		return fmt.Errorf("%w: there is no previous version to roll back to", ErrVersionNotFound)
	}
	return v.switchRequest(ctx, OpRollback, view.Previous, accept)
}

func (v *Versions) switchRequest(ctx context.Context, kind OpKind, id string, accept bool) error {
	if err := v.requireManaged(ctx); err != nil {
		return err
	}
	iv, err := v.m.installed(id)
	if err != nil {
		return err
	}
	if !iv.V2RayAPI && !accept {
		return ErrNoStats
	}
	return v.start(Op{Kind: kind, Target: iv.Version, Stage: StageSwitching}, nil,
		func(ctx context.Context) (string, error) { return iv.ID, v.switchTo(ctx, iv, accept) })
}

// Delete 删除一个已安装的版本；当前与上一个不能删（回滚要用）。不运行程序。
func (v *Versions) Delete(ctx context.Context, id string) error {
	if !validVersionID(id) {
		return fmt.Errorf("%w: %q", ErrVersionNotFound, id)
	}
	if !v.busy.CompareAndSwap(false, true) {
		return ErrUpgradeBusy
	}
	defer v.busy.Store(false)
	view, err := v.List(ctx)
	if err != nil {
		return err
	}
	if id == view.Current || id == view.Previous {
		return ErrVersionInUse
	}
	dir := filepath.Join(v.m.versionsDir(), id)
	if _, err := os.Stat(dir); err != nil {
		return fmt.Errorf("%w: %s", ErrVersionNotFound, id)
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("delete core version %s: %w", id, err)
	}
	return nil
}

// start 占住操作位，执行 prepare（可为 nil：不运行程序的检查与暂存），成功就把 run 交给 Run 的协程；失败让出操作位。
func (v *Versions) start(op Op, prepare func() error, run func(context.Context) (string, error)) error {
	if !v.busy.CompareAndSwap(false, true) {
		return ErrUpgradeBusy
	}
	if prepare != nil {
		if err := prepare(); err != nil {
			v.busy.Store(false)
			return err
		}
	}
	op.StartedAt = v.now()
	v.mu.Lock()
	v.op = &op
	v.mu.Unlock()
	v.jobs <- job{op: op, run: run}
	return nil
}

func (v *Versions) progress(stage OpStage) {
	v.mu.Lock()
	if v.op != nil {
		v.op.Stage = stage
	}
	v.mu.Unlock()
}

func (v *Versions) finish(op Op, id string, err error) {
	res := &OpResult{Kind: op.Kind, Target: op.Target, ID: id, Err: err, StartedAt: op.StartedAt, FinishedAt: v.now()}
	v.mu.Lock()
	v.op, v.last = nil, res
	v.mu.Unlock()
	v.busy.Store(false)
	if err != nil {
		v.log.Warn("core version operation failed", "op", op.Kind, "target", op.Target, "version", id, "err", err)
	} else {
		v.log.Info("core version operation done", "op", op.Kind, "version", id)
	}
}

// download 把资产下载到 versions/ 下的暂存文件并核对 GitHub 给出的 sha256，返回定位到开头的文件。
func (v *Versions) download(ctx context.Context, rel Release) (*os.File, error) {
	if err := os.MkdirAll(v.m.versionsDir(), 0o700); err != nil {
		return nil, fmt.Errorf("create versions dir: %w", err)
	}
	f, err := os.CreateTemp(v.m.versionsDir(), stagingPrefix+"*.pkg")
	if err != nil {
		return nil, fmt.Errorf("create download file: %w", err)
	}
	fail := func(err error) (*os.File, error) {
		_ = f.Close()
		_ = os.Remove(f.Name())
		return nil, err
	}
	h := sha256.New()
	if err := v.src.Download(ctx, rel.URL, io.MultiWriter(f, h), maxPackageBytes); err != nil {
		return fail(err)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != rel.SHA256 {
		return fail(invalid("the download of %s does not match the sha256 digest GitHub gives (got %s, want %s)", rel.Asset, got, rel.SHA256))
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return fail(err)
	}
	return f, nil
}

func (v *Versions) installAndSwitch(ctx context.Context, pkg io.Reader, source string, accept bool) (string, error) {
	st, err := v.m.stage(pkg)
	if err != nil {
		return "", err
	}
	iv, err := v.m.commit(ctx, st, source, v.now())
	if err != nil {
		return "", err
	}
	return iv.ID, v.switchTo(ctx, iv, accept)
}

// switchTo 换用 iv：在一个事务里记下当前与上一个版本，交给 Manager.switchBinary 按新核心生成配置、check、重启与健康检查；
// 任何一步失败事务回滚，核心回到旧版本（check 失败时它根本没被动过）。清理旧版本由 Run 在每个操作之后做。
func (v *Versions) switchTo(ctx context.Context, iv InstalledVersion, accept bool) error {
	if !iv.V2RayAPI && !accept {
		return ErrNoStats
	}
	// 先纳管没纳管的旧核心（设置里清掉了自定义路径之后还没重启过面板），回滚才有地方可回。
	if err := v.adopt(ctx); err != nil {
		v.log.Warn("adopt the running core before switching", "err", err)
	}
	v.progress(StageSwitching)
	return v.m.opts.DB.WithTx(ctx, func(q store.Querier) error {
		custom, cur, _, err := v.state(ctx, q)
		switch {
		case err != nil:
			return err
		case custom != "":
			return ErrCustomBinary
		case cur == iv.ID:
			return nil
		}
		prev := ""
		if validVersionID(cur) && fileExists(v.m.versionBinary(cur)) {
			prev = cur
		}
		s := store.NewSettings(q)
		if err := s.Set(ctx, SettingVersion, iv.ID); err != nil {
			return err
		}
		if err := s.Set(ctx, SettingPreviousVersion, prev); err != nil {
			return err
		}
		return v.m.switchBinary(ctx, q)
	})
}

// prune 删掉超出保留份数的旧版本（当前与上一个永远保留）。失败只记日志：多留一个目录无害。
func (v *Versions) prune(ctx context.Context) {
	view, err := v.List(ctx)
	if err != nil {
		v.log.Warn("prune core versions", "err", err)
		return
	}
	for _, id := range pruneVersions(view.Installed, view.Current, view.Previous, v.keep) {
		if err := os.RemoveAll(filepath.Join(v.m.versionsDir(), id)); err != nil {
			v.log.Warn("prune core version", "version", id, "err", err)
			continue
		}
		v.log.Info("pruned an old core version", "version", id)
	}
}
