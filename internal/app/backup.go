package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/KnifelfStudio/cantabox/internal/backup"
	"github.com/KnifelfStudio/cantabox/internal/config"
	"github.com/KnifelfStudio/cantabox/internal/secret"
	"github.com/KnifelfStudio/cantabox/internal/store"
)

// ErrRestart 表示面板要重启自己：导入的备份已就绪（要在下次启动、打开数据库之前换上）、换上了新版本，或设置页要求重启。
// Run 返回它时已经优雅地停掉了一切，调用方应当重新执行本程序（见 cmd/cantabox）。
var ErrRestart = errors.New("panel restart requested")

// newBackupService 组装备份模块。db 为 nil 表示没有当前数据库（命令行恢复到空的数据目录）。
// blocked 报告面板是否正在自更新（见 backup.Config.Blocked），可以为 nil。
func newBackupService(db *store.DB, dataDir string, restart func(), blocked func() bool, log *slog.Logger) (*backup.Service, error) {
	cfg := backup.Config{DataDir: dataDir, Prepare: prepareRestore, Restart: restart, Blocked: blocked, Log: log}
	if db != nil { // 不能把 nil 的 *store.DB 直接赋给接口：那是一个非 nil 的接口值
		cfg.DB = db
	}
	svc, err := backup.NewService(cfg)
	if err != nil {
		return nil, fmt.Errorf("backup service: %w", err)
	}
	return svc, nil
}

// newBackupScheduler 组装定时备份：计划与状态在 settings 表里，口令与目标凭据用主密钥加密（与 DNS 凭据同一个 Box）。
// onFailure 收到每次失败（告警用，4.4），可以为 nil。
func newBackupScheduler(db *store.DB, svc *backup.Service, box *secret.Box, onFailure func(error), log *slog.Logger) (*backup.Scheduler, error) {
	s, err := backup.NewScheduler(backup.SchedulerConfig{Service: svc, Store: store.NewBackupSchedule(db), Secrets: box, OnFailure: onFailure, Log: log})
	if err != nil {
		return nil, fmt.Errorf("backup scheduler: %w", err)
	}
	return s, nil
}

// prepareRestore 实现 backup.Preparer：库的检查与改写归 store，面板路径的键归 bootstrap。
func prepareRestore(ctx context.Context, path, certsFrom, certsTo string) (backup.DBInfo, error) {
	db, err := store.OpenRestore(ctx, path)
	if err != nil {
		return backup.DBInfo{}, err
	}
	defer db.Close()
	panelPath, err := store.NewSettings(db).Get(ctx, settingPanelPath)
	if errors.Is(err, store.ErrNotFound) {
		return backup.DBInfo{}, &backup.InvalidError{Msg: "panel.db has no panel path"}
	}
	if err != nil {
		return backup.DBInfo{}, err
	}
	username, err := db.PrepareRestore(ctx, certsFrom, certsTo)
	if err != nil {
		return backup.DBInfo{}, err
	}
	// 关闭时 SQLite 把 WAL 写回库文件，换上去的就是一个完整的 panel.db。
	if err := db.Close(); err != nil {
		return backup.DBInfo{}, fmt.Errorf("close restored database: %w", err)
	}
	return backup.DBInfo{PanelPath: panelPath, Username: username}, nil
}

// Restore 是命令行 restore 的实现：`cantabox restore [-data DIR] [-passphrase-file FILE] ARCHIVE`。
// 它与面板里的导入走同一条路（校验、改写、先另存当前数据），只是不重启：备份在面板下次启动时换上。
// 所以面板停着时可以用（迁到新服务器的空实例、面板起不来时），运行中用也安全（重启面板后生效）。
func Restore(ctx context.Context, cfg config.Config, log *slog.Logger, out io.Writer) error {
	if len(cfg.Args) != 1 {
		return errors.New("usage: cantabox restore [-data DIR] [-passphrase-file FILE] ARCHIVE")
	}
	passphrase, err := readPassphrase(cfg.PassphraseFile)
	if err != nil {
		return err
	}
	f, err := os.Open(cfg.Args[0])
	if err != nil {
		return err
	}
	defer f.Close()
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return fmt.Errorf("create data dir: %w", err)
	}
	// 当前有数据才另存一份；不能用 openStore：它会在空目录里建一个新库，还会建表。
	var db *store.DB
	if _, err := os.Stat(filepath.Join(cfg.DataDir, "panel.db")); err == nil {
		if db, err = store.Open(ctx, filepath.Join(cfg.DataDir, "panel.db")); err != nil {
			return err
		}
		defer db.Close()
	}
	svc, err := newBackupService(db, cfg.DataDir, nil, nil, log)
	if err != nil {
		return err
	}
	res, err := svc.Import(ctx, f, passphrase)
	if err != nil {
		return err
	}
	// 面板路径与用户名是命令的输出，不是日志。
	_, err = fmt.Fprintf(out, "backup from %s is ready; it replaces the data in %s when the panel starts next (restart it if it is running)\npanel path: /%s/\nusername:   %s\n",
		res.CreatedAt.Local().Format("2006-01-02 15:04:05"), cfg.DataDir, res.PanelPath, res.Username)
	if err == nil && res.PreRestore != "" {
		_, err = fmt.Fprintf(out, "the current data was saved to %s\n", filepath.Join(cfg.DataDir, res.PreRestore))
	}
	return err
}

// readPassphrase 读口令文件（"-" 是标准输入），去掉末尾的一个换行：用 echo 写的文件都带着它。
// 口令不走命令行参数，免得进 shell 历史与进程列表。
func readPassphrase(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	var (
		b   []byte
		err error
	)
	if path == "-" {
		b, err = io.ReadAll(io.LimitReader(os.Stdin, 4096))
	} else {
		b, err = os.ReadFile(path)
	}
	if err != nil {
		return "", fmt.Errorf("read passphrase: %w", err)
	}
	s := strings.TrimSuffix(string(b), "\n")
	return strings.TrimSuffix(s, "\r"), nil
}
