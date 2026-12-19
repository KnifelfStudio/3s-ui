package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/faillog"
)

// 定时备份（4.2）：按计划把与网页导出相同的归档上传到一个目标（本地目录、WebDAV、S3），按保留份数清理旧的。
// 它是无人值守的，没有人输入口令，所以口令与目标凭据都保存在计划里（secret.Box 加密，只写不读）。

// ScheduleKey 与 StatusKey 是 settings 表里的键：计划与最近一次的结果各存成一个 JSON 值，单键写入天然是原子的。
const (
	ScheduleKey = "backup.schedule"
	StatusKey   = "backup.status"
)

// 计划的取值范围与缺省。
const (
	MinEveryHours     = 1
	MaxEveryHours     = 168
	MinKeep           = 1
	MaxKeep           = 365
	defaultEveryHours = 24
	defaultKeep       = 7
	defaultTarget     = "local"
)

const (
	// startDelay：面板启动后等这么久才看要不要补跑，不与启动时的核心拉起、证书恢复、规则集下载抢资源。
	startDelay = time.Minute
	// maxWait：最长睡这么久就重新算一次下次时间（计时器走单调时钟，墙上时钟被改了也能及时跟上）。
	maxWait = time.Hour
	// runTimeout 是一次备份（导出、上传、清理）的时限，卡住的网络不会让它永远挂着。
	runTimeout = 30 * time.Minute
)

// Schedule 是存库的计划。目标的普通字段在 Config 里，秘密字段与口令加密后在 Sealed 里（JSON 是 base64）。
type Schedule struct {
	Enabled    bool              `json:"enabled"`
	EveryHours int               `json:"every_hours"`
	Keep       int               `json:"keep"`
	Target     string            `json:"target"`
	Config     map[string]string `json:"config,omitempty"`
	Sealed     []byte            `json:"sealed,omitempty"`
}

// Status 是最近一次定时或立即备份的结果，存库，重启后保持；LastRunAt 也是下一次的起点。
type Status struct {
	LastRunAt time.Time `json:"last_run_at"`
	LastOKAt  time.Time `json:"last_ok_at"`
	LastError string    `json:"last_error"` // 最近一次失败的原因，成功即清空
	LastFile  string    `json:"last_file"`  // 最近一次成功的文件名与大小
	LastSize  int64     `json:"last_size"`
	Files     int       `json:"files"` // 最近一次成功后，目标上定时备份的份数；0 表示没能列出
}

// ScheduleStore 读写计划与状态，由 store.BackupSchedule 实现。
type ScheduleStore interface {
	Schedule(ctx context.Context) (Schedule, bool, error) // 没保存过时 ok 为 false
	SaveSchedule(ctx context.Context, s Schedule) error
	Status(ctx context.Context) (Status, error) // 没有记录时是零值
	SaveStatus(ctx context.Context, s Status) error
}

// Sealer 加解密存库的口令与凭据，由 *secret.Box 实现。
type Sealer interface {
	Seal(plaintext, aad []byte) ([]byte, error)
	Open(sealed, aad []byte) ([]byte, error)
}

// ErrRunning 表示已有一次备份在进行（或已排队）。
var ErrRunning = errors.New("a backup is already running")

// NextRun 是下一次定时备份的时间（停用时 ok 为 false）：从上一次备份（成功与否、定时还是立即都算）起每 EveryHours 小时一次。
// 没备份过就是现在：刚启用就跑一次，管理员马上能看到配置对不对。错过了（面板停机）也是现在。
// 上一次比现在晚出一小时以上说明时钟被调回过，也是现在，否则备份要停到时钟追上为止；小的回拨照常顺延。
func NextRun(s Schedule, last, now time.Time) (time.Time, bool) {
	if !s.Enabled {
		return time.Time{}, false
	}
	if last.IsZero() || last.Sub(now) > time.Hour {
		return now, true
	}
	next := last.Add(time.Duration(s.EveryHours) * time.Hour)
	if next.Before(now) {
		return now, true
	}
	return next, true
}

// SchedulerConfig 是 Scheduler 的依赖。
type SchedulerConfig struct {
	Service *Service // 导出归档
	Store   ScheduleStore
	Secrets Sealer
	Targets []TargetSpec // 缺省为注册表
	Log     *slog.Logger
	Now     func() time.Time // 缺省 time.Now
	// OnFailure 在每次备份失败后调用（不去重：去重与冷却归通知模块）。这是 4.4 通知接入的地方；nil 表示不通知。
	// 在 Run 的协程里同步调用，不要阻塞。
	OnFailure func(error)
}

// Scheduler 保存计划、按计划执行备份，也执行"立即备份"。
type Scheduler struct {
	cfg     SchedulerConfig
	mu      sync.Mutex    // 串行化计划的读改写
	running atomic.Bool   // 有一次备份在执行或已排队
	manual  chan struct{} // 立即备份的请求，容量 1（running 保证至多一个）
	changed chan struct{} // 计划改了，重新算下次时间；容量 1
}

// NewScheduler 校验依赖并返回 Scheduler。
func NewScheduler(cfg SchedulerConfig) (*Scheduler, error) {
	if cfg.Service == nil || cfg.Store == nil || cfg.Secrets == nil || cfg.Log == nil {
		return nil, errors.New("backup: Service, Store, Secrets and Log are required")
	}
	if cfg.Service.cfg.DB == nil {
		return nil, errors.New("backup: the scheduler needs a service with a database to export")
	}
	if cfg.Targets == nil {
		cfg.Targets = Targets()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Scheduler{cfg: cfg, manual: make(chan struct{}, 1), changed: make(chan struct{}, 1)}, nil
}

// Targets 返回可选的目标。
func (s *Scheduler) Targets() []TargetSpec { return slices.Clone(s.cfg.Targets) }

func (s *Scheduler) spec(id string) (TargetSpec, bool) {
	i := slices.IndexFunc(s.cfg.Targets, func(t TargetSpec) bool { return t.ID == id })
	if i < 0 {
		return TargetSpec{}, false
	}
	return s.cfg.Targets[i], true
}

// sealedSecrets 是 Schedule.Sealed 加密前的内容。
type sealedSecrets struct {
	Passphrase string            `json:"passphrase,omitempty"`
	Fields     map[string]string `json:"fields,omitempty"`
}

// aad 把密文绑定在"定时备份的这种目标"上：挪到别处的密文打不开。
func sealAAD(target string) []byte { return []byte("backup.schedule:" + target) }

// plan 是计划连同解开的秘密。
type plan struct {
	Schedule
	secrets sealedSecrets
}

// values 是目标的完整字段值（普通加秘密）。
func (p plan) values() map[string]string {
	v := maps.Clone(p.Config)
	if v == nil {
		v = map[string]string{}
	}
	maps.Copy(v, p.secrets.Fields)
	return v
}

// load 读计划并解开秘密。没保存过时返回缺省计划、ok 为 false。解不开（主密钥文件丢了或换了）按"没设置"处理并记警告：
// 管理员重新填一次即可，页面不会因此 500；在那之前，远端目标的备份因缺口令而失败，失败原因会说明。
func (s *Scheduler) load(ctx context.Context) (plan, bool, error) {
	sch, ok, err := s.cfg.Store.Schedule(ctx)
	if err != nil {
		return plan{}, false, err
	}
	if !ok {
		return plan{Schedule: Schedule{EveryHours: defaultEveryHours, Keep: defaultKeep, Target: defaultTarget}}, false, nil
	}
	p := plan{Schedule: sch}
	if len(sch.Sealed) > 0 {
		plain, err := s.cfg.Secrets.Open(sch.Sealed, sealAAD(sch.Target))
		if err == nil {
			err = json.Unmarshal(plain, &p.secrets)
		}
		if err != nil {
			s.cfg.Log.Warn("the stored backup passphrase and target credentials cannot be decrypted, enter them again", "err", err)
			p.secrets = sealedSecrets{}
		}
	}
	return p, true, nil
}

// ScheduleView 是给管理员看的计划与状态：没有口令与秘密字段的值，只有"是否已设置"。
type ScheduleView struct {
	Schedule      Schedule // Sealed 已清空
	Configured    bool     // 保存过计划
	PassphraseSet bool
	Set           map[string]bool // 当前目标的秘密字段是否已设置
	Status        Status
	Running       bool
	NextRun       time.Time // 零值表示没有（停用）
}

// Get 返回计划与最近一次的结果。
func (s *Scheduler) Get(ctx context.Context) (ScheduleView, error) {
	p, ok, err := s.load(ctx)
	if err != nil {
		return ScheduleView{}, err
	}
	st, err := s.cfg.Store.Status(ctx)
	if err != nil {
		return ScheduleView{}, err
	}
	v := ScheduleView{Schedule: p.Schedule, Configured: ok, PassphraseSet: p.secrets.Passphrase != "", Set: map[string]bool{}, Status: st, Running: s.running.Load()}
	v.Schedule.Sealed = nil
	if spec, found := s.spec(p.Target); found {
		for _, f := range spec.Fields {
			if f.Secret {
				v.Set[f.ID] = p.secrets.Fields[f.ID] != ""
			}
		}
	}
	if next, on := NextRun(p.Schedule, st.LastRunAt, s.cfg.Now()); on && ok {
		v.NextRun = next
	}
	return v, nil
}

// ScheduleInput 是保存计划的请求。Config 是目标的全部字段：秘密字段留空保持原值（目标没换时），其余以提交的为准。
// Passphrase 非空即更换，留空保持；ClearPassphrase 清除（之后的备份不加密，远端目标不允许）。
type ScheduleInput struct {
	Enabled         bool
	EveryHours      int
	Keep            int
	Target          string
	Config          map[string]string
	Passphrase      string
	ClearPassphrase bool
}

// Update 整体替换计划。顺序：校验（400，不联网）→ 保存。
func (s *Scheduler) Update(ctx context.Context, in ScheduleInput) (ScheduleView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if in.EveryHours < MinEveryHours || in.EveryHours > MaxEveryHours {
		return ScheduleView{}, &InputError{Msg: fmt.Sprintf("every_hours must be %d-%d", MinEveryHours, MaxEveryHours)}
	}
	if in.Keep < MinKeep || in.Keep > MaxKeep {
		return ScheduleView{}, &InputError{Msg: fmt.Sprintf("keep must be %d-%d", MinKeep, MaxKeep)}
	}
	spec, ok := s.spec(in.Target)
	if !ok {
		return ScheduleView{}, &InputError{Msg: fmt.Sprintf("unknown target %q", in.Target)}
	}
	old, configured, err := s.load(ctx)
	if err != nil {
		return ScheduleView{}, err
	}
	var oldValues map[string]string
	if configured && old.Target == in.Target {
		oldValues = old.values()
	}
	values, err := spec.merge(oldValues, in.Config)
	if err != nil {
		return ScheduleView{}, err
	}
	if _, err := spec.New(values); err != nil {
		return ScheduleView{}, err
	}

	pass := old.secrets.Passphrase
	switch {
	case in.ClearPassphrase && in.Passphrase != "":
		return ScheduleView{}, &InputError{Msg: "set a new passphrase or clear it, not both"}
	case in.ClearPassphrase:
		pass = ""
	case in.Passphrase != "":
		if err := checkPassphrase(in.Passphrase); err != nil {
			return ScheduleView{}, err
		}
		pass = in.Passphrase
	}
	if spec.Remote && pass == "" {
		return ScheduleView{}, &InputError{Msg: "a passphrase is required for " + spec.Name + ": the backup holds every private key and credential and leaves this server"}
	}

	config, secrets := spec.split(values)
	plain, err := json.Marshal(sealedSecrets{Passphrase: pass, Fields: secrets})
	if err != nil {
		return ScheduleView{}, fmt.Errorf("encode backup secrets: %w", err)
	}
	box, err := s.cfg.Secrets.Seal(plain, sealAAD(in.Target))
	if err != nil {
		return ScheduleView{}, fmt.Errorf("seal backup secrets: %w", err)
	}
	next := Schedule{Enabled: in.Enabled, EveryHours: in.EveryHours, Keep: in.Keep, Target: in.Target, Config: config, Sealed: box}
	if err := s.cfg.Store.SaveSchedule(ctx, next); err != nil {
		return ScheduleView{}, err
	}
	select {
	case s.changed <- struct{}{}:
	default:
	}
	return s.Get(ctx)
}

// RunNow 让 Run 的协程立即执行一次备份（不论计划是否启用），立即返回；结果之后在状态里。
// 已有一次在执行或排队时返回 ErrRunning。它也算一次备份：下一次定时从它起算。
func (s *Scheduler) RunNow(ctx context.Context) error {
	if _, ok, err := s.load(ctx); err != nil {
		return err
	} else if !ok {
		return &InputError{Msg: "save the backup schedule first"}
	}
	if !s.running.CompareAndSwap(false, true) {
		return ErrRunning
	}
	s.manual <- struct{}{}
	return nil
}

// Run 按计划执行备份，直到 ctx 取消。启动后先等 startDelay 再看有没有错过的那一次；状态存库，所以重启不会重复备份。
// 失败经 faillog 记录（同一原因一次）、写进状态的 LastError，并交给 OnFailure。
func (s *Scheduler) Run(ctx context.Context) {
	fail := faillog.New(s.cfg.Log, "scheduled backup failed", "scheduled backup succeeded again")
	wait := startDelay
	for {
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
			ran, err := s.tick(ctx)
			if ctx.Err() != nil {
				return // 被中断的那一次没有结果，不能当作"恢复了"记下来
			}
			if ran || err != nil {
				fail.Report(err)
			}
		case <-s.manual:
			timer.Stop()
			err := s.runOnce(ctx)
			s.running.Store(false)
			if ctx.Err() != nil {
				return
			}
			fail.Report(err)
		case <-s.changed:
			timer.Stop()
		}
		wait = s.untilNext(ctx)
	}
}

// untilNext 是到下一次定时备份还要等多久，至多 maxWait。
func (s *Scheduler) untilNext(ctx context.Context) time.Duration {
	p, ok, err := s.load(ctx)
	if err != nil || !ok {
		return maxWait
	}
	st, err := s.cfg.Store.Status(ctx)
	if err != nil {
		return maxWait
	}
	now := s.cfg.Now()
	next, on := NextRun(p.Schedule, st.LastRunAt, now)
	if !on {
		return maxWait
	}
	return min(max(next.Sub(now), 0), maxWait)
}

// tick 到点时执行一次计划备份。ran 报告是否执行了；立即备份正在排队时让给它。
func (s *Scheduler) tick(ctx context.Context) (ran bool, err error) {
	p, ok, err := s.load(ctx)
	if err != nil || !ok {
		return false, err
	}
	st, err := s.cfg.Store.Status(ctx)
	if err != nil {
		return false, err
	}
	now := s.cfg.Now()
	if next, on := NextRun(p.Schedule, st.LastRunAt, now); !on || next.After(now) {
		return false, nil
	}
	if !s.running.CompareAndSwap(false, true) {
		return false, nil
	}
	defer s.running.Store(false)
	return true, s.runOnce(ctx)
}

// runOnce 执行一次备份并把结果写进状态。ctx 被取消（面板关闭、导入备份后重启）时不记录：这一次不算，重启后按计划补跑。
func (s *Scheduler) runOnce(ctx context.Context) error {
	start := s.cfg.Now()
	runCtx, cancel := context.WithTimeout(ctx, runTimeout)
	defer cancel()
	name, size, files, err := s.backup(runCtx, start)
	if ctx.Err() != nil {
		return nil
	}
	st, serr := s.cfg.Store.Status(ctx)
	if serr != nil {
		s.cfg.Log.Warn("read backup status", "err", serr)
	}
	st.LastRunAt = start
	if err != nil {
		st.LastError = err.Error()
	} else {
		st.LastOKAt, st.LastError, st.LastFile, st.LastSize, st.Files = start, "", name, size, files
		s.cfg.Log.Info("scheduled backup done", "file", name, "size", size, "kept", files)
	}
	if serr := s.cfg.Store.SaveStatus(ctx, st); serr != nil {
		s.cfg.Log.Error("save backup status", "err", serr)
	}
	if err != nil && s.cfg.OnFailure != nil {
		s.cfg.OnFailure(err)
	}
	return err
}

// backup 导出到工作目录里一个已 unlink 的临时文件（S3 要先算哈希、WebDAV 也要长度，所以先落盘再上传，不在内存里拼），
// 上传成功后清理旧备份。清理失败只记日志：多留几份无害。
func (s *Scheduler) backup(ctx context.Context, now time.Time) (name string, size int64, files int, err error) {
	p, ok, err := s.load(ctx)
	if err != nil {
		return "", 0, 0, err
	}
	spec, found := s.spec(p.Target)
	if !ok || !found {
		return "", 0, 0, errors.New("the backup target is not configured")
	}
	t, err := spec.New(p.values())
	if err != nil {
		return "", 0, 0, fmt.Errorf("backup target: %w", err)
	}
	if spec.Remote && p.secrets.Passphrase == "" {
		return "", 0, 0, errors.New("no passphrase is set (required for remote targets); enter it again in the backup schedule")
	}
	work, err := s.cfg.Service.work()
	if err != nil {
		return "", 0, 0, err
	}
	f, err := os.CreateTemp(work, "scheduled-*")
	if err != nil {
		return "", 0, 0, fmt.Errorf("create backup file: %w", err)
	}
	defer f.Close()
	if err := os.Remove(f.Name()); err != nil {
		return "", 0, 0, fmt.Errorf("unlink backup file: %w", err)
	}
	a, err := s.cfg.Service.export(ctx, f, p.secrets.Passphrase, now)
	if err != nil {
		return "", 0, 0, fmt.Errorf("export: %w", err)
	}
	name = scheduledName(now, p.secrets.Passphrase != "")
	if err := t.Put(ctx, name, a.File, a.Size); err != nil {
		return "", 0, 0, fmt.Errorf("upload %s: %w", name, err)
	}
	return name, a.Size, s.prune(ctx, t, p.Keep, name), nil
}

// prune 按保留份数删掉目标上旧的定时备份，返回剩下的份数（列不出来时为 0）。
func (s *Scheduler) prune(ctx context.Context, t Target, keep int, current string) int {
	names, err := t.List(ctx)
	if err != nil {
		s.cfg.Log.Warn("list backups on the target; old backups are not pruned this time", "err", err)
		return 0
	}
	del, kept := expired(names, keep, current)
	for _, n := range del {
		if err := t.Delete(ctx, n); err != nil {
			s.cfg.Log.Warn("delete old backup", "file", n, "err", err)
			kept++
		}
	}
	return kept
}
