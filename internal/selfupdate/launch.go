package selfupdate

// 启动、确认与回滚。新二进制放在 <数据目录>/selfupdate/cantabox：服务用户写不了 root 的 /usr/local/bin，
// ProtectSystem=strict 下 /usr 也是只读的。systemd 照旧启动 /usr/local/bin/cantabox，由它 exec 数据目录里的那一个（Launch）。
//
// 一次更新的状态全在 selfupdate/ 里，每一步都可以重做：
//   - panel.db.bak：更新之前的数据库快照（新版本可能已经改过库结构，所以回滚要连库一起回）；
//   - pending.json：待确认的更新，存在即"还没确认"。里面记着写它的进程号：旧进程写下它之后 exec 新二进制，进程号不变，
//     新进程据此认出"我就是这次更新的那次启动"；进程号变了，说明那次启动之后进程退出过、被 systemd 或管理员重新拉起，
//     也就是新版本没能确认，回滚；
//   - cantabox.bak：上一个 selfupdate/cantabox（没有就说明上一个是 /usr/local/bin 里的那个）；
//   - result.json：最近一次更新的结果，回滚发生在另一个进程里，只放内存的话页面看不到。

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const (
	dirName       = "selfupdate"
	binName       = "cantabox"
	bakName       = "cantabox.bak"
	pendingName   = "pending.json"
	resultName    = "result.json"
	dbBakName     = "panel.db.bak"
	stagingPrefix = ".staging-"
	// dbName 是面板的数据库（app.openStore 打开的那个）；回滚在打开它之前换掉它。
	dbName = "panel.db"

	// envLaunched 标明这个进程是启动器 exec 过来的数据目录里的二进制，它不再转。
	envLaunched = "PANEL_LAUNCHED"

	// 新版本开始服务后再过 confirmDelay 才确认（刚起来就崩溃的也算没起来）；从启动起 confirmTimeout 内没确认，看门狗让进程退出。
	defaultConfirmDelay   = 10 * time.Second
	defaultConfirmTimeout = 2 * time.Minute
	confirmRetry          = 5 * time.Second
)

// 回滚时怎么回：把 cantabox.bak 改名回去（managed），还是删掉 selfupdate/cantabox、回到 /usr/local/bin 那个（system）。
const (
	prevManaged = "managed"
	prevSystem  = "system"
)

// 结果的失败码。
const (
	CodeFailed     = "update_failed" // 换上之前就失败了（下载、校验、自检），什么也没动
	CodeRolledBack = "rolled_back"   // 换上了，但新版本没能确认启动成功，已回到旧版本
)

type pending struct {
	From     string    `json:"from"`
	To       string    `json:"to"`
	PID      int       `json:"pid"`
	Previous string    `json:"previous"`
	At       time.Time `json:"at"`
}

// Result 是最近一次更新的结果。
type Result struct {
	From    string    `json:"from"`
	To      string    `json:"to"`
	OK      bool      `json:"ok"`
	Code    string    `json:"code,omitempty"`
	Message string    `json:"message,omitempty"`
	At      time.Time `json:"at"`
}

// LaunchOptions 是 Launch 的参数。
type LaunchOptions struct {
	DataDir string
	// Serve 表示运行面板本身；子命令（reset-admin、restore）只转到数据目录里的二进制，不碰待确认的更新。
	Serve  bool
	Deploy Deploy
	Log    *slog.Logger
	// 为零取缺省（10 秒、2 分钟），测试里调短。
	ConfirmDelay, ConfirmTimeout time.Duration
}

// Launch 必须在 main 里、打开数据库之前调用：
//  1. 有待确认的更新、而进程号不是写下它的那个：新版本没能确认，回滚（库、二进制），记下结果；
//  2. 数据目录里有更新过的二进制、自己却不是它：exec 它（进程号不变）。exec 失败时，若正在确认一次更新就当场回滚再试；
//  3. 这次启动就是一次待确认的更新：返回 Attempt，面板开始服务后调用它的 Run 确认；看门狗已经开始计时。
//
// 只有回滚失败才返回错误：调用方应当以非零码退出，systemd 过几秒重新拉起时再试。
func Launch(o LaunchOptions) (*Attempt, error) {
	dir := filepath.Join(o.DataDir, dirName)
	var p *pending
	if o.Serve {
		cleanStaging(dir)
		var err error
		if p, err = readPending(dir); err != nil {
			return nil, err
		}
		if p != nil && p.PID != os.Getpid() {
			if err := rollback(o.DataDir, *p, "the new version exited before it confirmed a successful start"); err != nil {
				return nil, fmt.Errorf("roll back the panel update to %s: %w", p.From, err)
			}
			o.Log.Warn("the updated panel did not start successfully; rolled back to the previous version", "failed", p.To, "restored", p.From)
			p = nil
		}
	}
	// Docker 里从不自更新，不该有这个目录；有也不转（多半是从别处拷过来的数据目录）。
	if o.Deploy != DeployDocker && os.Getenv(envLaunched) == "" {
		if err := redirect(dir); err != nil {
			o.Log.Error("run the updated panel binary; running this one instead", "path", filepath.Join(dir, binName), "err", err)
			if p != nil {
				if err := rollback(o.DataDir, *p, "the new binary could not be executed: "+err.Error()); err != nil {
					return nil, fmt.Errorf("roll back the panel update to %s: %w", p.From, err)
				}
				p = nil
				if err := redirect(dir); err != nil {
					o.Log.Error("run the restored panel binary; running this one instead", "err", err)
				}
			}
		}
	}
	if p == nil {
		return nil, nil
	}
	return newAttempt(o, dir, *p), nil
}

// redirect exec 数据目录里的二进制；没有它时返回 nil，exec 成功则不返回。
func redirect(dir string) error {
	managed := filepath.Join(dir, binName)
	fi, err := os.Stat(managed)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	// 以 root 运行（比如管理员直接跑 reset-admin）时不执行服务用户写的二进制：服务用户被攻破后，它能往数据目录里放任何东西，
	// 经这里就成了 root。root 自己更新出来的二进制属主是 root，照常转。
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && os.Geteuid() == 0 && st.Uid != 0 {
		return fmt.Errorf("%s belongs to uid %d, refusing to run it as root (run the panel as its service user)", managed, st.Uid)
	}
	return syscall.Exec(managed, os.Args, launchedEnv(os.Environ()))
}

// launchedEnv 先去掉已有的 PANEL_LAUNCHED 再加上 =1：环境里已有一个空值时（比如 unit 里写了 Environment=PANEL_LAUNCHED=），
// 只追加的话子进程读到的是排在前面的那个空值，会不停地转下去。
func launchedEnv(env []string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if !strings.HasPrefix(kv, envLaunched+"=") {
			out = append(out, kv)
		}
	}
	return append(out, envLaunched+"=1")
}

// rollback 把一次没能确认的更新撤回去。顺序：库、二进制、结果，最后删 pending——它是"还要回滚"的标记，
// 删之前每一步都可以重做（已经做过的那一步，源文件已经不在了，自然跳过）。
func rollback(dataDir string, p pending, reason string) error {
	dir := filepath.Join(dataDir, dirName)
	snap := filepath.Join(dir, dbBakName)
	if _, err := os.Lstat(snap); err == nil {
		db := filepath.Join(dataDir, dbName)
		// 先删新版本留下的 -wal/-shm/-journal：留着的话，换回来的旧库一打开就会把它们重放进去。
		for _, suffix := range []string{"-wal", "-shm", "-journal"} {
			if err := os.Remove(db + suffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		if err := os.Rename(snap, db); err != nil {
			return fmt.Errorf("restore the database snapshot: %w", err)
		}
		if err := syncDir(dataDir); err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	managed := filepath.Join(dir, binName)
	if p.Previous == prevManaged {
		bak := filepath.Join(dir, bakName)
		if err := os.Rename(bak, managed); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("restore the previous binary: %w", err)
		}
	} else if err := os.Remove(managed); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove the new binary: %w", err)
	}

	// 结果只是给页面看的，写不进去也照样回滚。
	_ = writeResult(dir, Result{From: p.From, To: p.To, Code: CodeRolledBack, Message: reason, At: time.Now().UTC()})
	if err := os.Remove(filepath.Join(dir, pendingName)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return syncDir(dir)
}

// Attempt 是一次待确认的更新：这个进程就是新版本的那次启动。
type Attempt struct {
	dir      string
	p        pending
	delay    time.Duration
	log      *slog.Logger
	watchdog *time.Timer
}

func newAttempt(o LaunchOptions, dir string, p pending) *Attempt {
	timeout := cmp.Or(o.ConfirmTimeout, defaultConfirmTimeout)
	a := &Attempt{dir: dir, p: p, delay: cmp.Or(o.ConfirmDelay, defaultConfirmDelay), log: o.Log}
	// 卡住（没崩溃、却一直起不来）的新版本不会自己退出，systemd 也就不会重新拉起它、触发回滚：由看门狗让它退出。
	a.watchdog = time.AfterFunc(timeout, func() {
		o.Log.Error("the updated panel did not confirm a successful start in time; exiting so that the previous version is restored", "version", p.To, "timeout", timeout)
		os.Exit(1)
	})
	o.Log.Info("starting the updated panel; the update is confirmed once it is serving", "from", p.From, "to", p.To)
	return a
}

// Run 在面板开始服务之后调用：再过一会儿确认这次更新。ctx 先取消（确认之前面板就要退出）时不确认、停掉看门狗，
// 由下次启动回滚。确认失败（写不了盘）每隔几秒重试，一直不成就由看门狗让进程退出，同样回滚。
func (a *Attempt) Run(ctx context.Context) {
	t := time.NewTimer(a.delay)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			a.watchdog.Stop()
			return
		case <-t.C:
		}
		if err := a.confirm(); err != nil {
			a.log.Error("confirm the panel update", "err", err)
			t.Reset(confirmRetry)
			continue
		}
		a.log.Info("panel update confirmed", "from", a.p.From, "to", a.p.To)
		return
	}
}

// confirm 删掉 pending：它一不在，这次更新就算成功了，之后再崩溃也不会被回滚。结果与快照的收尾在它之后，失败无害。
func (a *Attempt) confirm() error {
	if err := os.Remove(filepath.Join(a.dir, pendingName)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := syncDir(a.dir); err != nil {
		return err
	}
	a.watchdog.Stop()
	if err := writeResult(a.dir, Result{From: a.p.From, To: a.p.To, OK: true, At: time.Now().UTC()}); err != nil {
		a.log.Warn("record the panel update result", "err", err)
	}
	// 上一个版本的二进制与库快照一样，确认之后就没用了（回滚只发生在确认之前）。
	for _, name := range []string{dbBakName, bakName} {
		if err := os.Remove(filepath.Join(a.dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			a.log.Warn("remove the leftover from before the update", "file", name, "err", err)
		}
	}
	return nil
}

func readPending(dir string) (*pending, error) {
	raw, err := os.ReadFile(filepath.Join(dir, pendingName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var p pending
	if err := json.Unmarshal(raw, &p); err != nil {
		// 它是先写临时文件再改名的，不会只写了一半；真坏了就要人来看，不能猜该不该回滚。
		return nil, fmt.Errorf("%s is unreadable (%v): restore %s or remove %s by hand", filepath.Join(dir, pendingName), err, dbBakName, pendingName)
	}
	return &p, nil
}

func readResult(dir string) (*Result, error) {
	raw, err := os.ReadFile(filepath.Join(dir, resultName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r Result
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, nil // 只是给页面看的，坏了就当没有
	}
	return &r, nil
}

func writeResult(dir string, r Result) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(dir, resultName), raw)
}

// writeFileAtomic 先写同目录的临时文件、fsync、再改名并 fsync 目录：断电后要么是旧内容，要么是完整的新内容。
func writeFileAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), stagingPrefix+"*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return syncDir(filepath.Dir(path))
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// cleanStaging 删掉上次没收拾的暂存（面板在下载或校验中途退出）。只在启动时调用，那时没有更新在进行。
func cleanStaging(dir string) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), stagingPrefix) {
			_ = os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}
}
