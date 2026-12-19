package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

func init() {
	registerTarget(TargetSpec{
		ID:   "local",
		Name: "本地目录",
		// 本机目录可以不加密（与数据目录本身同样是明文），但前端会提示：放在别的磁盘或挂载点上才防得住数据盘损坏。
		Fields: []TargetField{{ID: "dir", Label: "目录（绝对路径）", Required: true, Hint: "/var/backups/cantabox"}},
		New: func(v map[string]string) (Target, error) {
			dir := v["dir"]
			if !filepath.IsAbs(dir) {
				return nil, &InputError{Msg: "the directory must be an absolute path"}
			}
			return localTarget{dir: filepath.Clean(dir)}, nil
		},
	})
}

// localTarget 把备份放在本机的一个目录里（不存在就建，0700），文件 0600。
type localTarget struct{ dir string }

// Put 先写同目录的临时文件再改名：中途失败或崩溃不会留下一份看起来完整、其实半截的备份。
func (t localTarget) Put(_ context.Context, name string, r io.ReadSeeker, size int64) error {
	if err := os.MkdirAll(t.dir, 0o700); err != nil {
		return fmt.Errorf("create %s: %w", t.dir, err)
	}
	tmp, err := os.CreateTemp(t.dir, ".cantabox-upload-*")
	if err != nil {
		return err // 已带路径
	}
	defer os.Remove(tmp.Name()) // 改名之后是空操作
	_, err = io.Copy(tmp, io.LimitReader(r, size))
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), filepath.Join(t.dir, name))
	}
	if err != nil {
		return fmt.Errorf("write %s: %w", filepath.Join(t.dir, name), err)
	}
	return syncDir(t.dir)
}

func (t localTarget) List(context.Context) ([]string, error) {
	entries, err := os.ReadDir(t.dir)
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", t.dir, err)
	}
	var names []string
	for _, e := range entries {
		if e.Type().IsRegular() {
			names = append(names, e.Name())
		}
	}
	return names, nil
}

func (t localTarget) Delete(_ context.Context, name string) error {
	if filepath.Base(name) != name {
		return fmt.Errorf("refusing to delete %q outside %s", name, t.dir)
	}
	if err := os.Remove(filepath.Join(t.dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
