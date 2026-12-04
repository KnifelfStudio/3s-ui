package backup

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// 数据目录里与备份相关的两处：
//   - workDirName：工作目录。导出时的数据库快照、导入时的暂存、等待重启的 pending、换数据时的旧数据（old）都在这里，
//     与数据同在一个文件系统，改名是原子的；除 pending 外都是临时的，面板每次启动时清掉。
//   - backupsDirName：留给人看的备份文件，现在只有导入前自动备份的当前数据（pre-restore-*.tar.gz）。
const (
	workDirName    = "backup-work"
	backupsDirName = "backups"

	pendingName = "pending"
	oldName     = "old"
)

// swapped 是恢复时整体换掉的东西（相对数据目录）。数据库的 -wal/-shm/-journal 一定要跟着走：留下旧库的 WAL，
// 新库一打开就会把它重放进去。core/ 里的两份配置是从旧库生成的，挪走它们，免得新库的配置起不来时
// 核心退回旧数据的配置（core.Manager 的回退）。规则集缓存（rules/）与核心二进制（core/sing-box）不动：前者会按新库的模板重新下载，后者与数据无关。
var swapped = []string{
	"panel.db", "panel.db-wal", "panel.db-shm", "panel.db-journal",
	keyName, certsName,
	"core/config.json", "core/config.json.bak",
}

func workDir(dataDir string) string { return filepath.Join(dataDir, workDirName) }

// Pending 报告是否有已就绪、等着下次启动时换上的备份。
func Pending(dataDir string) bool {
	_, err := os.Lstat(filepath.Join(workDir(dataDir), pendingName))
	return err == nil
}

// ApplyPending 必须在面板打开数据库之前调用：有待恢复的备份就用它换掉当前数据，返回是否换了；
// 然后清掉工作目录里上次留下的临时文件（中断的导入、导出的快照）。
//
// 两个阶段，每一步都可以重做，中途崩溃（断电、被杀）后下次启动从断点继续，不会把新旧数据混在一起：
//  1. 把 swapped 里现有的东西挪进 old.partial，全部挪完再把它改名成 old（"阶段 1 已完成"的原子标记）。
//     重做时只挪还在原处、且 old.partial 里还没有的，这时 pending 里的东西一样都还没换上，原处的一定是旧数据。
//  2. 把 pending 里的东西逐个改名到数据目录。重做时已经挪走的不在 pending 里了，自然跳过。
//
// 最后删掉整个工作目录（含 old）：导入时已经把当前数据另存成了 backups/pre-restore-*.tar.gz，old 不再需要。
func ApplyPending(dataDir string) (bool, error) {
	work := workDir(dataDir)
	pending := filepath.Join(work, pendingName)
	if _, err := os.Lstat(pending); errors.Is(err, fs.ErrNotExist) {
		return false, removeWork(work)
	} else if err != nil {
		return false, err
	}

	old := filepath.Join(work, oldName)
	if _, err := os.Lstat(old); errors.Is(err, fs.ErrNotExist) {
		partial := old + ".partial"
		if err := os.MkdirAll(partial, 0o700); err != nil {
			return false, err
		}
		for _, name := range swapped {
			src, dst := filepath.Join(dataDir, name), filepath.Join(partial, name)
			if !exists(src) || exists(dst) {
				continue
			}
			if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
				return false, err
			}
			if err := os.Rename(src, dst); err != nil {
				return false, fmt.Errorf("move current %s aside: %w", name, err)
			}
		}
		if err := os.Rename(partial, old); err != nil {
			return false, err
		}
	} else if err != nil {
		return false, err
	}

	entries, err := os.ReadDir(pending)
	if err != nil {
		return false, err
	}
	for _, e := range entries {
		if err := os.Rename(filepath.Join(pending, e.Name()), filepath.Join(dataDir, e.Name())); err != nil {
			return false, fmt.Errorf("move restored %s into place: %w", e.Name(), err)
		}
	}
	if err := syncDir(dataDir); err != nil {
		return false, err
	}
	return true, removeWork(work)
}

func removeWork(work string) error {
	if err := os.RemoveAll(work); err != nil {
		return fmt.Errorf("clean %s: %w", work, err)
	}
	return nil
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// syncDir 让目录里的改名本身落盘。
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
