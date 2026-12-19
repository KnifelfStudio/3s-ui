package core

// 加锁顺序（整个包只有这一种，不存在反过来的路径）：SQLite 写锁 → Manager.sem。
//
//   - Apply：调用方已经在自己的 store.WithTx 里（持有写锁），Apply 再取 sem。
//   - Start / Restart：自己 WithTx 拿写锁，再取 sem，并在这个事务里读库生成配置。
//   - Stop：只取 sem，不读库，不需要写锁。
//   - Status：什么锁都不取（只经连接池读设置；WAL 下读不被写事务阻塞）。
//
// 为什么 Start/Restart 也要先拿写锁：Apply 在事务提交之前就释放了 sem，而 COMMIT 在其后才发生。
// 若 Start/Restart 只取 sem、从连接池读库，它在这个间隙里读到的是 Apply 之前的快照，
// 会把旧配置装回去并重启核心，随后那个事务提交了新状态——数据库与运行配置悄悄分叉，且没有任何报错。
// 先拿写锁，就把它们与 Apply 的"改库 + 装配置 + 提交"整体排了序：要么在整个事务之前，要么在提交之后。
// 两个 Apply 之间本来就由 _txlock=immediate 的 BEGIN 排序。

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/store"
)

// SettingBinaryPath 是 settings 里核心二进制路径的键：管理员指定的二进制，版本管理不接管；空或缺失时由版本管理决定（见 managedBinary）。
const SettingBinaryPath = "core.binary_path"

const (
	defaultBinaryName = "sing-box"
	liveName          = "config.json"           // 生效中的配置
	backupName        = "config.json.bak"       // 上一份生效配置，每次替换前备份
	candidateName     = "config.candidate.json" // 待校验的候选配置，校验失败即删除
)

// 应用配置的时间预算。
//
// Apply 在调用方的数据库写事务内执行（见 Apply 的注释），所以校验、重启和健康检查期间 SQLite 的写锁一直被持有，
// 而 busy_timeout 只有 5 秒：别的写入等不到锁就会失败。后果因写入而异：
//   - 只记日志、请求照常成功：会话滑动续期、令牌最近使用时间、登录时顺手清理过期会话；
//   - 请求失败（500）：登录（建会话、占用 TOTP 验证码）、登出、改账号、创建/撤销令牌，以及 Start/Restart（它们自己开事务取写锁）。
//
// 健康时写锁只被占用约 0.6 s（真实 sing-box 校验约 30 ms、就绪约 50 ms，再加 500 ms 稳定期）。
// 下面的上限只是出问题时的兜底，各项叠加后的最坏情形是：
//   - Apply 约 16 s：check 3 + 停旧进程 3 + 健康窗口 3 + 回滚（停新进程 3 + 用旧配置重启的健康窗口 3；
//     回滚整体另有 rollbackTimeout 的硬上限），再加 check 的 WaitDelay 1；
//   - Start/Restart 约 22 s：同样的 sync，再加 reconcile 兜底激活（停 3 + 健康窗口 3）；
//     它们自己进事务时还可能先等写锁，最多 busy_timeout 的 5 s。
//
// 超过 5 s 的那段时间里，排队的写入会按上面的区分失败或只记日志；核心已经坏掉时才会走到这里，这是有意接受的。
const (
	defaultHealthWindow = 3 * time.Second
	defaultHealthSettle = 500 * time.Millisecond
	checkTimeout        = 3 * time.Second
	versionTimeout      = 3 * time.Second
	// 回滚必须跑完，不能随请求取消而半途放弃，所以用独立的 context 和自己的预算。
	rollbackTimeout = 10 * time.Second
)

// HealthCheck 定义"核心健康"：在 Window 内打印出就绪标志，并且之后又存活了 Settle。
type HealthCheck struct {
	Window time.Duration
	Settle time.Duration
}

// ConfigBuilder 由 Manager 使用：从 q（可能是未提交的事务）生成完整的候选配置。
// 接口放在使用方，这样 Apply 的测试可以喂任意内容，Builder 是生产实现。
//
// Build 总是在持有 SQLite 写锁的事务里被调用（Apply 的调用方事务，或 Start/Restart 自己开的事务），
// 所以读到的状态与写锁的持有者严格排序。它仍然必须只读、不写库：写库会让"生成配置"这一步产生副作用，
// 而生成可能因 check 失败等原因被整体回滚、重复执行。
//
// f 是当前核心二进制的能力：配置里只能出现它支持的东西（比如没有 V2Ray API 的核心不能写 v2ray_api）。
type ConfigBuilder interface {
	Build(ctx context.Context, q store.Querier, f Features) ([]byte, error)
}

// Process 是 Manager 对核心进程的全部要求，*Supervisor 是唯一的生产实现。
type Process interface {
	Start(spec Spec) error
	Stop(ctx context.Context) error
	WaitReady(ctx context.Context, settle time.Duration) error
	Status() ProcStatus
}

var (
	_ Process       = (*Supervisor)(nil)
	_ ConfigBuilder = Builder{}
)

// Status 是对外展示的核心状态。
type Status struct {
	State     State
	PID       int
	Version   string
	Features  Features
	Uptime    time.Duration
	Restarts  int
	LastError string
}

// Database 是 Manager 对存储的全部要求，*store.DB 满足它：
// 作为 Querier 在事务之外读设置（Status），WithTx 供 Start/Restart 先拿写锁再读库（见文件开头的加锁顺序）。
type Database interface {
	store.Querier
	WithTx(ctx context.Context, fn func(store.Querier) error) error
}

// Options 是 Manager 的依赖。
type Options struct {
	Dir     string   // 核心目录（<数据目录>/core）：配置、候选、备份和默认二进制都放这里
	DB      Database // Status 的只读查询，以及 Start/Restart 自己开的事务
	Builder ConfigBuilder
	Process Process
	Health  HealthCheck // 零值取默认
	Log     *slog.Logger
}

// Manager 把"数据库里的配置"安全地变成"核心正在运行的配置"：校验、备份、替换、重启、健康检查、回滚。
// 数据库是唯一真相来源，Manager 不保存任何配置状态，磁盘上的 config.json 只是它的最近一次产物。
type Manager struct {
	opts   Options
	dir    string
	live   string
	backup string
	cand   string

	// sem 串行化所有会改变核心的操作；用通道而不是 Mutex，是为了等待时能响应 ctx 取消。
	// 取它之前必须已持有 SQLite 写锁（Stop 除外，它不读库），顺序见文件开头。
	// Apply、Start、Restart 因此已被写锁串行化，sem 实际串行的是它们与 Stop，
	// 以及没有事务可用的调用（测试里直接传连接池的 Apply）。
	sem chan struct{}

	mu      sync.Mutex // 只保护下面这些小字段；Status 不拿 sem，应用配置期间也能轮询
	want    bool       // 管理员希望核心在运行：Stop 之后为 false，此时 Apply 只更新配置文件而不拉起核心
	lastErr string
	ver     versionCache
	// running 是最近一次拉起核心用的二进制。换核心（switchBinary）失败时回滚要用它把旧核心拉回来：
	// 回滚恢复的旧配置是按旧核心的能力生成的，用新二进制跑它没有意义。
	running string
}

// binaryInfo 是 `<核心> version` 输出里面板关心的部分。
type binaryInfo struct {
	Version  string
	Features Features
}

type versionCache struct {
	path    string
	modTime time.Time
	size    int64
	value   binaryInfo
}

// NewManager 创建核心目录（0700：配置里有用户凭据）并返回 Manager。
func NewManager(opts Options) (*Manager, error) {
	if opts.DB == nil || opts.Builder == nil || opts.Process == nil {
		return nil, errors.New("core: DB, Builder and Process are required")
	}
	if opts.Log == nil {
		opts.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if opts.Health == (HealthCheck{}) {
		opts.Health = HealthCheck{Window: defaultHealthWindow, Settle: defaultHealthSettle}
	}
	// 绝对路径：Supervisor 会设置子进程的工作目录，相对路径的二进制会因此解析到别处。
	dir, err := filepath.Abs(opts.Dir)
	if err != nil {
		return nil, fmt.Errorf("resolve core dir: %w", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create core dir: %w", err)
	}
	return &Manager{
		opts: opts, dir: dir,
		live: filepath.Join(dir, liveName), backup: filepath.Join(dir, backupName), cand: filepath.Join(dir, candidateName),
		sem: make(chan struct{}, 1),
	}, nil
}

// Apply 把 q 里的数据库状态应用到核心。q 通常是调用方 store.WithTx 的事务：
//
//	db.WithTx(ctx, func(tx store.Querier) error {
//		modify(tx)
//		return mgr.Apply(ctx, tx)
//	})
//
// Builder 从同一个事务读取，所以看得到尚未提交的改动；Apply 返回错误时事务随之回滚，
// 于是数据库与运行中的配置不会分叉：
//   - 校验失败：返回 *CheckError，活动配置与进程都没动；
//   - 激活（重启 + 健康检查）失败：恢复旧配置并让核心回到之前的状态，返回 *ActivationError。
//
// 代价：事务的 SQLite 写锁在校验、重启、健康检查期间一直被持有（见上面时间预算的说明）。
// q 必须是调用方持有写锁的事务（生产路径）；传连接池只用于测试，那样读不到未提交的改动，也得不到上面的排序保证。
//
// 仍有一个无法消除的窗口：Apply 成功之后事务的 COMMIT 失败，此时运行中的配置领先于数据库。
// 它不会被悄悄固化——下一次 Apply 或面板重启都会从数据库重新生成配置并覆盖掉它。
//
// 若管理员显式停止了核心，Apply 只校验并更新磁盘上的配置，不会替他把核心拉起来。
func (m *Manager) Apply(ctx context.Context, q store.Querier) error {
	unlock, err := m.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	return m.sync(ctx, q, false)
}

// Start 让核心运行起来：已在运行则什么都不做；否则从数据库重新生成配置、校验、写盘并启动。
// 面板启动时也调用它，保证数据库始终是真相来源。
//
// 它自己开一个事务（先拿 SQLite 写锁，再取 sem），在事务里读库、生成配置。事务本身不写任何东西，
// 开它只为了遵守加锁顺序，并让读到的数据库状态与某次 Apply 的提交严格排序（见文件开头）。
// 因此不能在调用方的 WithTx 里调用：写锁已被自己持有，会自我死锁（5 s 后 database is locked）；
// 已经持有事务的调用方应当用 Apply。
func (m *Manager) Start(ctx context.Context) error {
	return m.opts.DB.WithTx(ctx, func(tx store.Querier) error {
		unlock, err := m.lock(ctx)
		if err != nil {
			return err
		}
		defer unlock()
		if _, err := m.binaryPath(ctx, tx); err != nil {
			return err
		}
		m.setWant(true)
		if m.opts.Process.Status().State == StateRunning {
			return nil
		}
		return m.reconcile(ctx, tx)
	})
}

// Restart 重新从数据库生成配置并重启核心（无论它现在是否在运行）。加锁方式同 Start：
// 自己开事务，所以同样不能在调用方的 WithTx 里调用（自我死锁），已持有事务的调用方用 Apply。
func (m *Manager) Restart(ctx context.Context) error {
	return m.opts.DB.WithTx(ctx, func(tx store.Querier) error {
		unlock, err := m.lock(ctx)
		if err != nil {
			return err
		}
		defer unlock()
		if _, err := m.binaryPath(ctx, tx); err != nil {
			return err
		}
		m.setWant(true)
		return m.reconcile(ctx, tx)
	})
}

// switchBinary 换用新的核心二进制：调用方在同一个事务 q 里先改了 core.version（见 Versions.switchTo），
// 这里与 Apply 一样在调用方的事务里、取 sem 之后，用新二进制探测能力、按它生成配置、check，然后无论配置变没变都重启并做健康检查。
// 失败时 sync 恢复旧配置并用旧二进制把核心拉回来（见 rollback），返回的错误让调用方回滚事务，core.version 随之复原。
// 和 Restart 一样记下"管理员希望核心运行"：换核心就是要它跑起来，健康检查也只能对运行中的进程做。
func (m *Manager) switchBinary(ctx context.Context, q store.Querier) error {
	unlock, err := m.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	m.setWant(true)
	return m.sync(ctx, q, true)
}

// Stop 停止核心，并记下"管理员不想让它运行"，直到下一次 Start/Restart。面板退出时也用它。
// 这个意愿不落库：面板重启后会按"核心应当运行"重新来过。
// 它不读库，只取 sem，不需要写锁：停止核心不依赖数据库状态，也就不会装回一份过期的配置。
func (m *Manager) Stop(ctx context.Context) error {
	unlock, err := m.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	m.setWant(false)
	return m.opts.Process.Stop(ctx)
}

// Status 返回核心状态，不等待正在进行的 Apply。
func (m *Manager) Status(ctx context.Context) Status {
	ps := m.opts.Process.Status()
	st := Status{State: ps.State, PID: ps.PID, Uptime: ps.Uptime, Restarts: ps.Restarts, LastError: ps.LastExit}
	m.mu.Lock()
	if m.lastErr != "" {
		st.LastError = m.lastErr
	}
	m.mu.Unlock()

	bin, err := m.binaryPath(ctx, m.opts.DB)
	switch {
	case err == nil:
		// 失败时两项都是零值：Version 为空串就表示"没探测到"，见 StatsSource.target。
		info, _ := m.probe(ctx, bin)
		st.Version, st.Features = info.Version, info.Features
	case errors.Is(err, ErrNotInstalled) && st.State == StateStopped:
		st.State = StateNotInstalled
	}
	return st
}

// reconcile 以数据库为准同步并（重）启动核心。失败时若磁盘上有最近一份可用配置而核心没在运行，
// 就用它把核心拉起来——数据库里的配置出了问题不该让代理整个停摆；错误照常返回，状态里也会带着它。
// q 是 Start/Restart 自己开的事务（调用方已持有写锁与 sem）。
func (m *Manager) reconcile(ctx context.Context, q store.Querier) error {
	err := m.sync(ctx, q, true)
	if err == nil {
		return nil
	}
	m.setLastErr(err.Error())
	if m.opts.Process.Status().State == StateRunning {
		return err // 已回滚到之前运行的那份
	}
	if _, statErr := os.Stat(m.live); statErr != nil {
		return err
	}
	bin, binErr := m.binaryPath(ctx, q)
	if binErr != nil {
		return err
	}
	m.opts.Log.Error("configuration from the database failed, starting with the last known good one", "err", err)
	if aerr := m.activate(ctx, bin); aerr != nil {
		return errors.Join(err, aerr)
	}
	return err
}

// sync 是 Apply / Start / Restart 共用的主流程。force 为 true 时无论配置有无变化都重启。
func (m *Manager) sync(ctx context.Context, q store.Querier, force bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	bin, err := m.binaryPath(ctx, q)
	if err != nil {
		return err
	}
	info, err := m.probe(ctx, bin)
	if err != nil {
		return fmt.Errorf("probe sing-box: %w", err)
	}
	cand, err := m.opts.Builder.Build(ctx, q, info.Features)
	if err != nil {
		return fmt.Errorf("build config: %w", err)
	}
	if err := m.check(ctx, bin, cand); err != nil {
		return err
	}

	prev, err := os.ReadFile(m.live)
	hadPrev := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		_ = os.Remove(m.cand)
		return fmt.Errorf("read live config: %w", err)
	}
	changed := !hadPrev || !bytes.Equal(prev, cand)
	wasRunning := m.opts.Process.Status().State == StateRunning
	m.mu.Lock()
	want, prevBin := m.want, m.running
	m.mu.Unlock()
	if prevBin == "" {
		prevBin = bin
	}

	// 配置没变且核心正常运行：不重启，否则每次无关紧要的改动（比如只改了备注）都会白白断开所有连接。
	restart := force || (want && (changed || !wasRunning))

	if changed {
		if err := m.install(prev, hadPrev); err != nil {
			return err
		}
	} else {
		_ = os.Remove(m.cand)
	}
	if !restart {
		m.setLastErr("")
		return nil
	}
	if err := m.activate(ctx, bin); err != nil {
		return m.rollback(ctx, rollbackTo{bin: prevBin, binChanged: prevBin != bin, changed: changed, hadPrev: hadPrev, prev: prev, wasRunning: wasRunning}, err)
	}
	m.setLastErr("")
	return nil
}

// rollbackTo 是激活失败时回滚需要知道的"应用之前"的状态。
type rollbackTo struct {
	bin        string // 之前运行的二进制
	binChanged bool   // 这次换了二进制（switchBinary）
	changed    bool   // 这次换了配置文件
	hadPrev    bool   // 之前有配置文件（prev 是它的内容）
	prev       []byte
	wasRunning bool
}

// install 备份当前配置并用候选配置原子替换它：rename 在同一目录内是原子的，
// 任何时刻磁盘上的 config.json 要么是旧的完整文件，要么是新的完整文件。
func (m *Manager) install(prev []byte, hadPrev bool) error {
	if hadPrev {
		if err := writeFileAtomic(m.backup, prev); err != nil {
			_ = os.Remove(m.cand)
			return fmt.Errorf("back up live config: %w", err)
		}
	}
	if err := renameSynced(m.cand, m.live); err != nil {
		_ = os.Remove(m.cand)
		return fmt.Errorf("replace live config: %w", err)
	}
	return nil
}

// activate 用磁盘上的活动配置重启核心，并在限定时间内确认它健康。
func (m *Manager) activate(ctx context.Context, bin string) error {
	if err := m.opts.Process.Stop(ctx); err != nil {
		return fmt.Errorf("stop sing-box: %w", err)
	}
	spec := Spec{Binary: bin, Args: []string{"run", "-c", m.live, "--disable-color"}, Dir: m.dir}
	if err := m.opts.Process.Start(spec); err != nil {
		return err
	}
	m.mu.Lock()
	m.running = bin
	m.mu.Unlock()
	hctx, cancel := context.WithTimeout(ctx, m.opts.Health.Window)
	defer cancel()
	return m.opts.Process.WaitReady(hctx, m.opts.Health.Settle)
}

// rollback 在激活失败后把磁盘配置和核心进程（含二进制）恢复到应用之前的状态，返回 *ActivationError。
//
// 用脱离请求的 context：激活失败常常正是因为请求被取消（客户端断开、超时），
// 若回滚也跟着取消，就会把一份已知有问题的配置留在磁盘上、核心停在半途。
func (m *Manager) rollback(ctx context.Context, to rollbackTo, cause error) error {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackTimeout)
	defer cancel()
	ae := &ActivationError{Cause: cause}

	if to.changed {
		var err error
		if to.hadPrev {
			err = writeFileAtomic(m.live, to.prev)
		} else if err = os.Remove(m.live); errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
		if err != nil {
			ae.RestoreErr = fmt.Errorf("restore live config: %w", err)
		}
	}
	// 先把有问题的进程停掉。没有可恢复的东西（配置与二进制都没换）、没有可恢复的配置、
	// 或应用之前核心本就没在运行时，到这里就够了。
	if err := m.opts.Process.Stop(rctx); err != nil && ae.RestoreErr == nil {
		ae.RestoreErr = fmt.Errorf("stop sing-box: %w", err)
	}
	restorable := (to.changed && to.hadPrev) || (!to.changed && to.binChanged)
	if ae.RestoreErr == nil && restorable && to.wasRunning {
		if err := m.activate(rctx, to.bin); err != nil {
			ae.RestoreErr = fmt.Errorf("restart with the previous config: %w", err)
		}
	}
	ae.Restored = (to.changed || to.binChanged) && ae.RestoreErr == nil
	if ae.RestoreErr != nil {
		m.opts.Log.Error("rolling back the configuration failed; sing-box may be down", "cause", cause, "err", ae.RestoreErr)
	}
	return ae
}

// check 把候选配置写盘并交给 sing-box check。失败时候选文件被丢弃，活动配置原封不动。
func (m *Manager) check(ctx context.Context, bin string, cand []byte) error {
	if err := writeFileSynced(m.cand, cand); err != nil {
		return fmt.Errorf("write candidate config: %w", err)
	}
	cctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	// --disable-color：sing-box 即使输出到管道也会带 ANSI 颜色码。
	cmd := exec.CommandContext(cctx, bin, "check", "-c", m.cand, "--disable-color")
	cmd.Dir = m.dir
	cmd.WaitDelay = time.Second // 即便有孙进程握着输出管道，也不会一直卡在读输出上
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	_ = os.Remove(m.cand)
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return &CheckError{Output: strings.TrimSpace(string(out))}
	}
	return fmt.Errorf("run sing-box check: %w", err)
}

// binaryPath 返回核心二进制的绝对路径：settings 里的 core.binary_path（管理员指定，版本管理不接管）；
// 没指定就是版本管理的当前版本（见 managedBinary）。
// 通过 q 读取，所以同一事务里刚改的路径与版本马上生效。二进制不存在或不可执行时返回 ErrNotInstalled。
func (m *Manager) binaryPath(ctx context.Context, q store.Querier) (string, error) {
	s := store.NewSettings(q)
	p, err := settingOrEmpty(ctx, s, SettingBinaryPath)
	if err == nil && p == "" {
		p, err = m.managedBinary(ctx, s)
	}
	if err != nil {
		return "", err
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", fmt.Errorf("resolve binary path %q: %w", p, err)
	}
	info, err := os.Stat(abs)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", fmt.Errorf("%w: %s", ErrNotInstalled, abs)
	case err != nil:
		return "", fmt.Errorf("stat %s: %w", abs, err)
	case info.IsDir() || info.Mode().Perm()&0o111 == 0:
		return "", fmt.Errorf("%w: %s is not an executable file", ErrNotInstalled, abs)
	}
	return abs, nil
}

// probe 返回 `<核心> version` 解析出的版本号与能力；按二进制的路径、修改时间与大小缓存，
// 这样状态轮询不会每次都 fork 一个进程。取不到时返回错误（不缓存失败：可能只是 ctx 被取消）：
// 调用方不能把它当成"没有任何能力"——生成配置时那会悄悄去掉统计一节，流量就此中断。
func (m *Manager) probe(ctx context.Context, bin string) (binaryInfo, error) {
	info, err := os.Stat(bin)
	if err != nil {
		return binaryInfo{}, err
	}
	m.mu.Lock()
	c := m.ver
	m.mu.Unlock()
	if c.path == bin && c.modTime.Equal(info.ModTime()) && c.size == info.Size() {
		return c.value, nil
	}

	out, err := readVersion(ctx, bin, versionTimeout)
	if err != nil {
		m.opts.Log.Warn("read sing-box version", "err", err)
		return binaryInfo{}, err
	}
	v := binaryInfo{Version: parseVersion(string(out)), Features: parseFeatures(string(out))}
	m.mu.Lock()
	m.ver = versionCache{path: bin, modTime: info.ModTime(), size: info.Size(), value: v}
	m.mu.Unlock()
	return v, nil
}

// readVersion 运行 `<核心> version` 并返回它的输出，至多等 timeout。
func readVersion(ctx context.Context, bin string, timeout time.Duration) (string, error) {
	vctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(vctx, bin, "version")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	return string(out), err
}

// CheckBinaryFile 检查 path 是绝对路径、存在、且是可执行文件。它不运行任何程序。
func CheckBinaryFile(path string) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("%q is not an absolute path", path)
	}
	info, err := os.Stat(path)
	switch {
	case err != nil:
		return err
	case info.IsDir() || info.Mode().Perm()&0o111 == 0:
		return fmt.Errorf("%s is not an executable file", path)
	}
	return nil
}

// CheckBinary 检查 path 是一个能用的 sing-box：CheckBinaryFile 通过，且 `version` 的输出像 sing-box。
// 设置页保存核心路径之前用它，免得把一个起不来的路径写进库、之后每次启动与 Apply 都失败。
// 注意它会运行这个程序，调用方要先做过 CheckBinaryFile。
func CheckBinary(ctx context.Context, path string) error {
	if err := CheckBinaryFile(path); err != nil {
		return err
	}
	out, err := readVersion(ctx, path, versionTimeout)
	if err != nil {
		return fmt.Errorf("run %s version: %w", path, err)
	}
	if parseVersion(out) == "" || !strings.HasPrefix(out, "sing-box version") {
		return fmt.Errorf("%s does not look like sing-box (unexpected output of version)", path)
	}
	return nil
}

// parseVersion 从 `sing-box version` 的输出取第一行的版本号，如 "sing-box version 1.14.4" → "1.14.4"。
func parseVersion(out string) string {
	first, _, _ := strings.Cut(out, "\n")
	first = strings.TrimSpace(first)
	return strings.TrimSpace(strings.TrimPrefix(first, "sing-box version"))
}

func (m *Manager) lock(ctx context.Context) (unlock func(), err error) {
	select {
	case m.sem <- struct{}{}:
		return func() { <-m.sem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (m *Manager) setWant(v bool) {
	m.mu.Lock()
	m.want = v
	m.mu.Unlock()
}

func (m *Manager) setLastErr(s string) {
	m.mu.Lock()
	m.lastErr = s
	m.mu.Unlock()
}

// writeFileSynced 写文件并 fsync，保证之后 rename 到位时内容已经落盘。权限 0600：配置里有用户凭据。
func writeFileSynced(path string, data []byte) (err error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}()
	if _, err = f.Write(data); err != nil {
		return err
	}
	return f.Sync()
}

// renameSynced 原子地把 from 改名为 to，并 fsync 目录让改名本身也落盘。
func renameSynced(from, to string) error {
	if err := os.Rename(from, to); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(to))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

// writeFileAtomic 先写同目录下的临时文件再改名，读者永远看不到写了一半的文件。
func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := writeFileSynced(tmp, data); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := renameSynced(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
