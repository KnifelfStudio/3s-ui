// Package backup 导出与导入面板的全部数据（数据库、证书、加密第三方凭据的主密钥），用于备份与迁移到新服务器。
//
// 导入不在运行中的进程里替换数据：它把备份校验、解包到工作目录的暂存处，改好数据库（Preparer），
// 先把当前数据另存一份，再原子地把暂存处改名成 pending，然后请面板重启（Config.Restart）；
// 新进程在打开数据库之前由 ApplyPending 换上它。运行中的进程持有打开的数据库、certmagic 的缓存、
// 已读进内存的主密钥与各个监听器，逐个热替换很难做到一致，重启则让一切都从新数据重新开始。
package backup

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
	"unicode/utf8"
)

// Database 是导出需要的数据库能力，由 *store.DB 实现。
type Database interface {
	// Snapshot 把数据库的一致快照写到 path（path 必须不存在）。
	Snapshot(ctx context.Context, path string) error
}

// DBInfo 是从待恢复的数据库里读出来、要告诉管理员的东西。
type DBInfo struct {
	PanelPath string // 恢复后面板就在这个路径下
	Username  string // 恢复后登录用的管理员用户名
}

// Preparer 检查暂存的数据库 path 能否被这个版本的面板使用，并把它改成适合在这里启动的样子：清掉登录会话
// （恢复的是数据，不该让备份时的、或之后已注销的会话复活），证书文件的绝对路径从 certsFrom 改到 certsTo
// （备份来自别的数据目录时）。不能用时返回 *InvalidError。由 store.PrepareRestore 实现。
type Preparer func(ctx context.Context, path, certsFrom, certsTo string) (DBInfo, error)

// Config 是 Service 的依赖。
type Config struct {
	DataDir string
	// DB 是当前数据库，用于导出与导入前的自动备份。nil 表示没有当前数据（命令行恢复到空的数据目录）：不能导出，导入前也不备份。
	DB      Database
	Prepare Preparer
	// Restart 在备份就绪之后调用，让面板重启以换上它；nil 表示由调用方负责（命令行恢复）。
	Restart func()
	// Blocked 报告此刻是否不该换数据（面板正在自更新）；为 true 时 Import 返回 ErrBusy。可选。
	Blocked func() bool
	Log     *slog.Logger
	Now     func() time.Time // 缺省 time.Now

	kdf    kdfParams // 测试用更便宜的参数；零值即 defaultKDF
	limits limits    // 同上；零值即 defaultLimits
}

// Service 导出与导入备份。
type Service struct {
	cfg Config
	mu  sync.Mutex // 同一时间只做一次导入
}

// NewService 校验依赖并返回 Service。
func NewService(cfg Config) (*Service, error) {
	if cfg.DataDir == "" || cfg.Prepare == nil || cfg.Log == nil {
		return nil, errors.New("backup: DataDir, Prepare and Log are required")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.kdf == (kdfParams{}) {
		cfg.kdf = defaultKDF
	}
	if cfg.limits == (limits{}) {
		cfg.limits = defaultLimits
	}
	return &Service{cfg: cfg}, nil
}

const (
	// 口令丢了备份就打不开，太短又挡不住离线猜测；上限只是防止离谱的输入。
	minPassphrase = 8
	maxPassphrase = 1024
	// 导入前自动备份的当前数据保留最近几份。
	keepPreRestore   = 5
	preRestorePrefix = "pre-restore-"
	stampLayout      = "20060102-150405"
)

// Archive 是导出好的备份：一个已经从目录里删掉名字的临时文件（Close 即释放，进程崩溃也不会在磁盘上留下一份），读位置在开头。
type Archive struct {
	*os.File
	Name string // 建议的下载文件名
	Size int64
}

// Restored 是导入成功（已就绪、等待重启）的结果。
type Restored struct {
	DBInfo
	CreatedAt time.Time // 备份的时间
	// PreRestore 是导入前自动备份的当前数据（相对数据目录的路径），没有当前数据时为空。
	PreRestore string
}

func checkPassphrase(p string) error {
	switch {
	case p == "":
		return nil
	case utf8.RuneCountInString(p) < minPassphrase:
		return &InputError{Msg: fmt.Sprintf("the passphrase must be at least %d characters", minPassphrase)}
	case len(p) > maxPassphrase:
		return &InputError{Msg: fmt.Sprintf("the passphrase must be at most %d bytes", maxPassphrase)}
	}
	return nil
}

// Export 导出全部数据；passphrase 非空时整个归档用它加密。
func (s *Service) Export(ctx context.Context, passphrase string) (*Archive, error) {
	if s.cfg.DB == nil {
		return nil, errors.New("backup: no database to export")
	}
	if err := checkPassphrase(passphrase); err != nil {
		return nil, err
	}
	work, err := s.work()
	if err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(work, "export-*")
	if err != nil {
		return nil, fmt.Errorf("create export file: %w", err)
	}
	// 马上删掉名字：备份里有全部私钥与凭据，下载完关闭即释放，不留在磁盘上。
	if err := os.Remove(f.Name()); err != nil {
		f.Close()
		return nil, fmt.Errorf("unlink export file: %w", err)
	}
	a, err := s.export(ctx, f, passphrase, s.cfg.Now())
	if err != nil {
		f.Close()
		return nil, err
	}
	return a, nil
}

// export 把归档（passphrase 非空时加密）写进 f 并回到开头。网页导出与定时备份共用它。
func (s *Service) export(ctx context.Context, f *os.File, passphrase string, now time.Time) (*Archive, error) {
	name := "cantabox-backup-" + now.Format(stampLayout) + ".tar.gz"
	var w io.Writer = f
	var enc io.WriteCloser
	if passphrase != "" {
		var err error
		if enc, err = newEncrypter(f, passphrase, s.cfg.kdf); err != nil {
			return nil, err
		}
		w = enc
		name += ".enc"
	}
	if err := s.write(ctx, w, now); err != nil {
		return nil, err
	}
	if enc != nil {
		if err := enc.Close(); err != nil {
			return nil, err
		}
	}
	size, err := f.Seek(0, io.SeekCurrent)
	if err != nil {
		return nil, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	return &Archive{File: f, Name: name, Size: size}, nil
}

// write 把当前数据写成归档（不加密）。
func (s *Service) write(ctx context.Context, w io.Writer, now time.Time) error {
	work, err := s.work()
	if err != nil {
		return err
	}
	snap, err := os.MkdirTemp(work, "snapshot-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(snap)
	db := filepath.Join(snap, dbName)
	if err := s.cfg.DB.Snapshot(ctx, db); err != nil {
		return err
	}
	certs, err := filepath.Abs(filepath.Join(s.cfg.DataDir, certsName))
	if err != nil {
		return err
	}
	if err := writeArchive(w, manifest{Format: formatName, Version: formatVersion, CreatedAt: now.UTC(), CertsDir: certs}, db, s.cfg.DataDir); err != nil {
		return fmt.Errorf("write backup: %w", err)
	}
	return nil
}

// Import 校验 r 里的备份并让它在下次启动时换上当前数据，成功后调用 Config.Restart。加密的备份要给 passphrase；
// 没加密的忽略它。任何一步失败，当前数据都原样不动：之前的工作只发生在工作目录的暂存处。
func (s *Service) Import(ctx context.Context, r io.Reader, passphrase string) (Restored, error) {
	if !s.mu.TryLock() {
		return Restored{}, ErrBusy
	}
	defer s.mu.Unlock()
	if Pending(s.cfg.DataDir) || (s.cfg.Blocked != nil && s.cfg.Blocked()) {
		return Restored{}, ErrBusy
	}
	work, err := s.work()
	if err != nil {
		return Restored{}, err
	}
	staging, err := os.MkdirTemp(work, "staging-")
	if err != nil {
		return Restored{}, err
	}
	staged := false
	defer func() {
		if !staged {
			_ = os.RemoveAll(staging)
		}
	}()

	m, err := s.unpack(r, passphrase, staging)
	if err != nil {
		return Restored{}, err
	}
	certs, err := filepath.Abs(filepath.Join(s.cfg.DataDir, certsName))
	if err != nil {
		return Restored{}, err
	}
	info, err := s.cfg.Prepare(ctx, filepath.Join(staging, dbName), m.CertsDir, certs)
	if err != nil {
		return Restored{}, err
	}
	res := Restored{DBInfo: info, CreatedAt: m.CreatedAt}
	if s.cfg.DB != nil {
		if res.PreRestore, err = s.saveCurrent(ctx); err != nil {
			return Restored{}, fmt.Errorf("back up current data: %w", err)
		}
	}
	if err := os.Rename(staging, filepath.Join(work, pendingName)); err != nil {
		return Restored{}, fmt.Errorf("mark restore pending: %w", err)
	}
	staged = true
	if err := syncDir(work); err != nil {
		s.cfg.Log.Warn("sync backup work directory", "err", err)
	}
	s.cfg.Log.Info("backup is ready to restore; it replaces the current data on the next start", "created_at", m.CreatedAt, "pre_restore", res.PreRestore)
	if s.cfg.Restart != nil {
		s.cfg.Restart()
	}
	return res, nil
}

// unpack 识别是否加密并解包到 dir。上传本身读不下去（超出大小、客户端断开）时返回那个读取错误，而不是"备份损坏"。
func (s *Service) unpack(r io.Reader, passphrase, dir string) (manifest, error) {
	rec := &readRecorder{r: r}
	br := bufio.NewReader(rec)
	var src io.Reader = br
	if head, _ := br.Peek(len(cryptMagic)); encrypted(head) {
		if passphrase == "" {
			return manifest{}, ErrPassphraseRequired
		}
		d, err := newDecrypter(br, passphrase)
		if err != nil {
			if rec.err != nil {
				return manifest{}, fmt.Errorf("read backup: %w", rec.err)
			}
			return manifest{}, err
		}
		src = d
	}
	m, err := extract(src, dir, s.cfg.limits)
	if err != nil && rec.err != nil {
		return manifest{}, fmt.Errorf("read backup: %w", rec.err)
	}
	return m, err
}

// saveCurrent 把当前数据另存到 backups/pre-restore-<时间>.tar.gz（不加密：数据目录里本来就是明文），只留最近几份。
func (s *Service) saveCurrent(ctx context.Context) (string, error) {
	work, err := s.work()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(s.cfg.DataDir, backupsDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	// 先写在工作目录里（中途崩溃留下的半个文件会在下次启动时清掉），写完再改名过去。
	tmp, err := os.CreateTemp(work, preRestorePrefix+"*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name()) // 改名之后是空操作
	now := s.cfg.Now()
	err = s.write(ctx, tmp, now)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", err
	}
	name := preRestorePrefix + now.Format(stampLayout) + ".tar.gz"
	if err := os.Rename(tmp.Name(), filepath.Join(dir, name)); err != nil {
		return "", err
	}
	s.prune(dir)
	return filepath.Join(backupsDirName, name), nil
}

// prune 只留最近 keepPreRestore 份自动备份。名字里的时间戳按字典序就是时间顺序。失败只记日志：多留几份无害。
func (s *Service) prune(dir string) {
	files, err := filepath.Glob(filepath.Join(dir, preRestorePrefix+"*.tar.gz"))
	if err != nil {
		return
	}
	sort.Strings(files)
	for _, f := range files[:max(0, len(files)-keepPreRestore)] {
		if err := os.Remove(f); err != nil {
			s.cfg.Log.Warn("remove old pre-restore backup", "file", f, "err", err)
		}
	}
}

func (s *Service) work() (string, error) {
	work := workDir(s.cfg.DataDir)
	if err := os.MkdirAll(work, 0o700); err != nil {
		return "", fmt.Errorf("create %s: %w", work, err)
	}
	return work, nil
}

// readRecorder 记下底层读取的第一个错误（EOF 除外），用来区分"上传读不下去"与"内容坏了"。
type readRecorder struct {
	r   io.Reader
	err error
}

func (r *readRecorder) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if err != nil && err != io.EOF && r.err == nil {
		r.err = err
	}
	return n, err
}
