package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/core"
	"github.com/KnifelfStudio/cantabox/internal/store"
)

// SettingRepo 是 settings 里发行仓库的键（owner/repo）；没设置过就是 DefaultRepo。
const SettingRepo = "panel.release_repo"

// DefaultRepo 是本项目的仓库（git remote）。自己发布的分支可以在面板里改成自己的仓库。
const DefaultRepo = "KnifelfStudio/cantabox"

const (
	// assetTemplate 与 `make release` 的产物同名。
	assetTemplate   = "cantabox-{os}-{arch}.tar.gz"
	releasesTTL     = 10 * time.Minute
	releasesErrTTL  = time.Minute
	maxPackageBytes = 200 << 20 // 包里还有 sing-box
	maxBinaryBytes  = 200 << 20
	selfCheckTime   = 15 * time.Second // 与核心第一次运行 version 同样宽松，理由见 core.firstRunTimeout
)

// 不能一键更新的原因（API 的 reason），前端据此说明。
const (
	ReasonDocker     = "docker"      // 提示 DockerCommand
	ReasonNotSystemd = "not_systemd" // 不是 install.sh 装的 systemd 服务
	ReasonDevBuild   = "dev_build"   // 开发构建，没有可比较的版本号
	ReasonNoAsset    = "no_asset"    // 最新版本里没有本机架构的包
	ReasonNoDigest   = "no_digest"   // GitHub 没给 sha256，无法校验
	ReasonTooLarge   = "too_large"
)

// Stage 是进行中的更新走到了哪一步。
type Stage string

const (
	StageDownloading Stage = "downloading"
	StageVerifying   Stage = "verifying"  // 核对 sha256、解包、运行新二进制的 version
	StageSwitching   Stage = "switching"  // 快照数据库、换上新二进制
	StageRestarting  Stage = "restarting" // 面板正在重启；之后的状态看重启后的进程
)

var (
	// ErrBusy：已有一次更新在进行，或导入的备份正等着重启。
	ErrBusy = errors.New("a panel update is already in progress")
	// ErrBackupPending：导入的备份正等着下次启动换上，这时更新会和它抢那次重启。
	ErrBackupPending = errors.New("a restored backup is waiting for the panel to restart; restart the panel first")
	// ErrReleasesUnavailable：取不到发行版列表（离线、被墙、限流）。
	ErrReleasesUnavailable = errors.New("the release list is not available")
)

// InputError 表示请求不能执行（不是最新版本、已经是最新、包有问题），Msg 可以直接给用户看。
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }

func invalid(format string, args ...any) error { return &InputError{Msg: fmt.Sprintf(format, args...)} }

// UnsupportedError 表示这种部署不能一键更新。Reason 是上面的 Reason* 之一。
type UnsupportedError struct{ Reason string }

func (e *UnsupportedError) Error() string {
	return "this deployment cannot update the panel by itself (" + e.Reason + ")"
}

// Settings 是 settings 表的读写（*store.Settings）。
type Settings interface {
	Get(ctx context.Context, key string) (string, error)
	Set(ctx context.Context, key, value string) error
}

// Snapshotter 写出数据库的一致快照（*store.DB）。
type Snapshotter interface {
	Snapshot(ctx context.Context, path string) error
}

// Config 是 Service 的依赖。OS、Arch 为空取本机的；Now 为空取 time.Now。
type Config struct {
	DataDir  string
	Version  string // 这个二进制的版本（main.version）
	Deploy   Deploy
	DB       Snapshotter
	Settings Settings
	Source   core.ReleaseSource
	// Restart 让面板优雅地停下并重新执行自己（app 的 ErrRestart），换上的新二进制由 Launch 接手。
	Restart func()
	// BackupPending 报告导入的备份是否正等着重启（backup.Pending）。
	BackupPending func() bool
	Log           *slog.Logger
	OS, Arch      string
	Now           func() time.Time
}

// Release 是最新的正式版。
type Release struct {
	Version     string
	Tag         string
	PublishedAt time.Time
	Asset       string // 本机架构的包；空表示没有
	URL         string
	Size        int64
	SHA256      string
}

// Op 是进行中的更新。
type Op struct {
	Target    string
	Stage     Stage
	StartedAt time.Time
}

// View 是面板版本的全貌。
type View struct {
	Version   string
	Deploy    Deploy
	Repo      string
	Latest    *Release // nil：没取到列表，或者仓库里还没有正式版
	Newer     bool     // Latest 比当前版本新
	CanUpdate bool     // 现在就能一键更新到 Latest
	Reason    string   // 不能一键更新的原因（Reason*）；能更新或没有新版本时可能为空
	CheckErr  error
	CheckedAt time.Time
	Op        *Op
	Last      *Result
}

// Service 是面板的版本检查与自更新。更新同一时刻只有一个，在 Run 的协程里异步进行。
type Service struct {
	cfg Config
	dir string

	busy atomic.Bool
	jobs chan Release

	mu sync.Mutex
	op *Op

	relMu sync.Mutex
	rel   releaseCache
}

type releaseCache struct {
	repo string
	at   time.Time
	list []core.Release
	err  error
}

func NewService(cfg Config) (*Service, error) {
	if cfg.DataDir == "" || cfg.DB == nil || cfg.Settings == nil || cfg.Source == nil || cfg.Restart == nil || cfg.BackupPending == nil || cfg.Log == nil {
		return nil, errors.New("selfupdate: DataDir, DB, Settings, Source, Restart, BackupPending and Log are required")
	}
	if cfg.OS == "" {
		cfg.OS = runtime.GOOS
	}
	if cfg.Arch == "" {
		cfg.Arch = runtime.GOARCH
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Service{cfg: cfg, dir: filepath.Join(cfg.DataDir, dirName), jobs: make(chan Release, 1)}, nil
}

// Run 执行排队的更新，直到 ctx 取消。成功的更新以 Restart 结束：ctx 随之取消，之后的事在新进程里。
func (s *Service) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case rel := <-s.jobs:
			if err := s.update(ctx, rel); err != nil {
				s.fail(rel, err)
			}
		}
	}
}

// Repo 是设置里的发行仓库。
func (s *Service) Repo(ctx context.Context) (string, error) {
	repo, err := s.cfg.Settings.Get(ctx, SettingRepo)
	if errors.Is(err, store.ErrNotFound) || err == nil && repo == "" {
		return DefaultRepo, nil
	}
	return repo, err
}

// SetRepo 保存发行仓库。它不下载也不运行任何东西。
func (s *Service) SetRepo(ctx context.Context, repo string) (string, error) {
	repo = strings.TrimSpace(repo)
	if !core.ValidRepo(repo) {
		return "", invalid("repository must look like owner/repo")
	}
	return repo, s.cfg.Settings.Set(ctx, SettingRepo, repo)
}

// Status 返回当前版本、最新的正式版与能否一键更新。取不到发行版列表时 CheckErr 说明原因，返回的 error 仍为 nil。
func (s *Service) Status(ctx context.Context) (View, error) {
	repo, err := s.Repo(ctx)
	if err != nil {
		return View{}, err
	}
	list, at, checkErr := s.releases(ctx, repo)
	last, err := readResult(s.dir)
	if err != nil {
		return View{}, err
	}
	v := View{Version: s.cfg.Version, Deploy: s.cfg.Deploy, Repo: repo, Latest: latest(list), CheckErr: checkErr, CheckedAt: at, Last: last}
	s.mu.Lock()
	if s.op != nil {
		op := *s.op
		v.Op = &op
	}
	s.mu.Unlock()

	cur, verr := core.NormalizeVersion(s.cfg.Version)
	switch {
	case s.cfg.Deploy == DeployDocker:
		v.Reason = ReasonDocker
	case s.cfg.Deploy != DeploySystemd:
		v.Reason = ReasonNotSystemd
	case verr != nil:
		v.Reason = ReasonDevBuild
	}
	if verr == nil && v.Latest != nil {
		v.Newer = core.CompareVersions(v.Latest.Version, cur) > 0
	}
	if v.Newer && v.Reason == "" {
		switch {
		case v.Latest.Asset == "":
			v.Reason = ReasonNoAsset
		case v.Latest.SHA256 == "":
			v.Reason = ReasonNoDigest
		case v.Latest.Size > maxPackageBytes:
			v.Reason = ReasonTooLarge
		}
	}
	v.CanUpdate = v.Newer && v.Reason == ""
	return v, nil
}

// latest 是列表里版本号最大的正式版（预发布不提示）。
func latest(list []core.Release) *Release {
	var best *core.Release
	for i := range list {
		r := &list[i]
		if !r.Prerelease && (best == nil || core.CompareVersions(r.Version, best.Version) > 0) {
			best = r
		}
	}
	if best == nil {
		return nil
	}
	return &Release{Version: best.Version, Tag: best.Tag, PublishedAt: best.PublishedAt, Asset: best.Asset, URL: best.URL, Size: best.Size, SHA256: best.SHA256}
}

func (s *Service) releases(ctx context.Context, repo string) ([]core.Release, time.Time, error) {
	s.relMu.Lock()
	defer s.relMu.Unlock()
	c := s.rel
	ttl := releasesTTL
	if c.err != nil {
		ttl = releasesErrTTL
	}
	if c.repo != repo || c.at.IsZero() || s.cfg.Now().Sub(c.at) > ttl {
		// 脱离请求的取消：关掉页面不该让"被取消"缓存一分钟；Releases 自己有超时。
		src := core.ReleaseSourceConfig{Repo: repo, Asset: assetTemplate}
		list, err := s.cfg.Source.Releases(context.WithoutCancel(ctx), src, s.cfg.OS, s.cfg.Arch)
		if err != nil {
			err = fmt.Errorf("%w: %v", ErrReleasesUnavailable, err)
		}
		c = releaseCache{repo: repo, at: s.cfg.Now(), list: list, err: err}
		s.rel = c
	}
	return c.list, c.at, c.err
}

// Update 更新到 version（必须是最新的正式版，免得页面过时时装上别的版本）。不运行程序的检查同步做，
// 下载、校验、自检与换上在 Run 的协程里进行，成功则重启面板。
func (s *Service) Update(ctx context.Context, version string) error {
	v, err := s.Status(ctx)
	if err != nil {
		return err
	}
	switch v.Reason {
	case ReasonDocker, ReasonNotSystemd, ReasonDevBuild:
		return &UnsupportedError{Reason: v.Reason}
	}
	if v.CheckErr != nil {
		return v.CheckErr
	}
	want, err := core.NormalizeVersion(version)
	switch {
	case err != nil:
		return invalid("%v", err)
	case v.Latest == nil:
		return invalid("%s has no release yet", v.Repo)
	case want != v.Latest.Version:
		return invalid("only the latest release (%s) can be installed", v.Latest.Version)
	case !v.Newer:
		return invalid("the panel is already at %s", v.Version)
	case v.Reason == ReasonNoAsset:
		return invalid("release %s has no %s", v.Latest.Tag, strings.NewReplacer("{os}", s.cfg.OS, "{arch}", s.cfg.Arch).Replace(assetTemplate))
	case v.Reason == ReasonNoDigest:
		return invalid("GitHub gives no sha256 digest for %s, so the download cannot be verified; update with install.sh instead", v.Latest.Asset)
	case v.Reason == ReasonTooLarge:
		return invalid("%s is larger than %d MiB", v.Latest.Asset, maxPackageBytes>>20)
	}
	if !s.busy.CompareAndSwap(false, true) {
		return ErrBusy
	}
	if s.cfg.BackupPending() {
		s.busy.Store(false)
		return ErrBackupPending
	}
	s.mu.Lock()
	s.op = &Op{Target: v.Latest.Version, Stage: StageDownloading, StartedAt: s.cfg.Now()}
	s.mu.Unlock()
	s.jobs <- *v.Latest
	return nil
}

// Busy 报告是否有一次更新正在进行，或已经换上、正等着重启：这期间导入备份会和它抢同一次重启与同一份数据
// （更新回滚时库换回快照而 secret.key 已是备份里的，加密的数据就全解不开了），备份模块据此拒绝导入。
func (s *Service) Busy() bool { return s.busy.Load() }

func (s *Service) progress(stage Stage) {
	s.mu.Lock()
	if s.op != nil {
		s.op.Stage = stage
	}
	s.mu.Unlock()
}

// fail 记下换上之前的失败：什么也没动，结果落盘（与回滚的结果在同一个地方显示）。
func (s *Service) fail(rel Release, err error) {
	s.cfg.Log.Warn("panel update failed", "to", rel.Version, "err", err)
	if werr := writeResult(s.dir, Result{From: s.cfg.Version, To: rel.Version, Code: CodeFailed, Message: err.Error(), At: s.cfg.Now().UTC()}); werr != nil {
		s.cfg.Log.Warn("record the panel update result", "err", werr)
	}
	s.mu.Lock()
	s.op = nil
	s.mu.Unlock()
	s.busy.Store(false)
}

// update 下载、校验、自检，然后换上并重启。换上之前的任何失败都不改动现有的二进制与库。
func (s *Service) update(ctx context.Context, rel Release) error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(s.dir, stagingPrefix)
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)

	pkg, err := s.download(ctx, rel, filepath.Join(stage, "pkg"))
	if err != nil {
		return err
	}
	defer pkg.Close()
	s.progress(StageVerifying)
	bin := filepath.Join(stage, binName)
	if err := extract(pkg, bin); err != nil {
		return err
	}
	if err := selfCheck(ctx, bin, rel.Version); err != nil {
		return err
	}

	s.progress(StageSwitching)
	if s.cfg.BackupPending() {
		return ErrBackupPending
	}
	if err := s.swap(ctx, bin, rel.Version); err != nil {
		return err
	}
	s.progress(StageRestarting)
	s.cfg.Log.Info("panel binary updated; restarting", "from", s.cfg.Version, "to", rel.Version)
	s.cfg.Restart()
	return nil
}

// download 把包写进 path 并核对 GitHub 给出的 sha256，返回定位到开头的文件。
func (s *Service) download(ctx context.Context, rel Release, path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	if err := s.cfg.Source.Download(ctx, rel.URL, io.MultiWriter(f, h), maxPackageBytes); err != nil {
		f.Close()
		return nil, err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != rel.SHA256 {
		f.Close()
		return nil, invalid("the download of %s does not match the sha256 digest GitHub gives (got %s, want %s)", rel.Asset, got, rel.SHA256)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// extract 只取出包里的 cantabox（包里还有 sing-box 与 unit：核心另有版本管理，unit 改不了，都不碰）。
func extract(pkg io.Reader, bin string) (err error) {
	f, err := os.OpenFile(bin, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}()
	if err := core.ExtractTarGz(pkg, binName, f, maxBinaryBytes); err != nil {
		var ie *core.InputError
		if errors.As(err, &ie) {
			return invalid("%s", ie.Msg)
		}
		return err
	}
	return f.Sync()
}

// selfCheck 运行新二进制的 version：它得在这台机器上跑得起来（架构、动态库），并且就是要装的那个版本。
func selfCheck(ctx context.Context, bin, want string) error {
	ctx, cancel := context.WithTimeout(ctx, selfCheckTime)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "version").Output()
	if err != nil {
		return invalid("the new binary does not run here (`cantabox version`: %v)", err)
	}
	got, err := core.NormalizeVersion(parseVersionLine(string(out)))
	if err != nil {
		return invalid("the new binary does not look like cantabox (unexpected output of version)")
	}
	if got != want {
		return invalid("the new binary reports version %s, but the release is %s", got, want)
	}
	return nil
}

// swap 换上新二进制。顺序是为了任何一步之后崩溃，下次启动都能回到一致的状态（见 launch.go）：
//  1. 数据库快照（回滚时连库一起回）；
//  2. 原来的 selfupdate/cantabox 硬链接成 cantabox.bak（先于 pending：pending 一出现，回滚就可能用到它，不能是更早的版本）；
//  3. 写 pending（带本进程的进程号）；
//  4. 新文件改名成 selfupdate/cantabox（原子）。
func (s *Service) swap(ctx context.Context, bin, version string) error {
	snap := filepath.Join(s.dir, dbBakName)
	if err := os.Remove(snap); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := s.cfg.DB.Snapshot(ctx, snap); err != nil {
		return err
	}
	managed, bak := filepath.Join(s.dir, binName), filepath.Join(s.dir, bakName)
	previous := prevSystem
	if _, err := os.Stat(managed); err == nil {
		previous = prevManaged
		if err := os.Remove(bak); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := os.Link(managed, bak); err != nil {
			return fmt.Errorf("keep the current binary: %w", err)
		}
	}
	p := pending{From: s.cfg.Version, To: version, PID: os.Getpid(), Previous: previous, At: s.cfg.Now().UTC()}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(s.dir, pendingName), raw); err != nil {
		return err
	}
	if err := os.Rename(bin, managed); err != nil {
		_ = os.Remove(filepath.Join(s.dir, pendingName))
		return fmt.Errorf("install the new binary: %w", err)
	}
	return syncDir(s.dir)
}
