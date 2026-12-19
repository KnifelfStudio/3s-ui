package backup

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/secret"
)

// 归档是 tar.gz，条目依次是：manifest.json（必须是第一个）、panel.db、secret.key（有就带）、certs/ 下的全部目录与文件。
// 除此之外的条目一律拒绝，所以导入只会写这几样东西。
const (
	formatName    = "cantabox-backup"
	formatVersion = 1

	manifestName = "manifest.json"
	dbName       = "panel.db"
	keyName      = "secret.key"
	certsName    = "certs"
	// certmagic 的文件锁是运行中进程的状态，恢复到别处没有意义，不进备份。
	certLocks = "certs/locks"

	maxManifest = 64 << 10
)

type manifest struct {
	Format    string    `json:"format"`
	Version   int       `json:"version"`
	CreatedAt time.Time `json:"created_at"`
	// CertsDir 是导出时证书目录的绝对路径。库里的证书记录存的是绝对路径，恢复到别的数据目录时据此改写。
	CertsDir string `json:"certs_dir"`
}

// limits 是解包的上限（解压后的总字节数、条目数），防解压炸弹。测试里调小。
type limits struct {
	bytes   int64
	entries int
}

// 单用户面板的数据库与证书一般只有几 MB；上限留得很宽，只为挡住恶意或误选的文件。
var defaultLimits = limits{bytes: 1 << 30, entries: 10000}

// writeArchive 把清单、dbFile（数据库快照）、数据目录里的 secret.key 与 certs/ 写成 tar.gz。
func writeArchive(w io.Writer, m manifest, dbFile, dataDir string) error {
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	if err := writeEntries(tw, m, dbFile, dataDir); err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}

func writeEntries(tw *tar.Writer, m manifest, dbFile, dataDir string) error {
	mj, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: manifestName, Size: int64(len(mj)), Mode: 0o600, ModTime: m.CreatedAt}); err != nil {
		return err
	}
	if _, err := tw.Write(mj); err != nil {
		return err
	}
	if err := addFile(tw, dbName, dbFile, m.CreatedAt); err != nil {
		return fmt.Errorf("add database: %w", err)
	}
	if err := addFile(tw, keyName, filepath.Join(dataDir, keyName), m.CreatedAt); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("add %s: %w", keyName, err)
	}
	// ponytail: 证书目录逐个文件读取，没有快照；恰逢续签（先写私钥再写证书）时可能拿到不配对的一对，
	// 恢复后 sing-box 与面板 HTTPS 沿用上一份、certmagic 照常续签。要根除得在导出期间暂停 certmagic 的写入。
	return filepath.WalkDir(filepath.Join(dataDir, certsName), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil // 还没有证书目录，或遍历时文件刚被改名替换（certmagic 写临时文件再改名）
			}
			return err
		}
		rel, err := filepath.Rel(dataDir, p)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(rel)
		switch {
		case d.IsDir() && name == certLocks:
			return fs.SkipDir
		case d.IsDir():
			return tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: name + "/", Mode: 0o700, ModTime: m.CreatedAt})
		case d.Type().IsRegular():
			if err := addFile(tw, name, p, m.CreatedAt); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("add %s: %w", name, err)
			}
			return nil
		default:
			return nil // 符号链接之类：certmagic 不会建；跟过去可能把数据目录之外的文件打进备份
		}
	})
}

// addFile 流式写入一个文件。先打开再取大小：文件随后被改名替换也不影响已经打开的这一份。
func addFile(tw *tar.Writer, name, path string, mod time.Time) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Size: st.Size(), Mode: 0o600, ModTime: mod}); err != nil {
		return err
	}
	_, err = io.Copy(tw, f)
	return err
}

// extract 校验并解包 r（tar.gz）到 dir（空目录），返回清单。格式问题一律是 *InvalidError（或 ErrTooNew、ErrTooLarge），
// 写 dir 失败是普通错误。dir 之外什么都不会写：条目只能是规定的几样，路径必须是规整的相对路径，链接与设备文件拒绝。
func extract(r io.Reader, dir string, lim limits) (manifest, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return manifest{}, damaged(err)
	}
	src := &limitedReader{r: gz, left: lim.bytes}
	tr := tar.NewReader(src)
	m, err := readManifest(tr)
	if err != nil {
		return manifest{}, err
	}
	// 每个路径的种类：显式的目录或文件只能出现一次；文件的上级目录可以没有自己的条目（隐式），
	// 但之后不能再有同名的文件。
	const (
		implicitDir = iota
		explicitDir
		file
	)
	kinds := map[string]int{}
	for n := 0; ; n++ {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return manifest{}, damaged(err)
		}
		if n >= lim.entries {
			return manifest{}, invalid("the archive has more than %d entries", lim.entries)
		}
		name, err := entryName(h)
		if err != nil {
			return manifest{}, err
		}
		isDir := h.Typeflag == tar.TypeDir
		if k, ok := kinds[name]; ok && !(k == implicitDir && isDir) {
			return manifest{}, invalid("entry %q appears more than once", name)
		}
		for p := path.Dir(name); p != "."; p = path.Dir(p) {
			if k, ok := kinds[p]; ok && k == file {
				return manifest{}, invalid("entry %q is inside the file %q", name, p)
			} else if !ok {
				kinds[p] = implicitDir
			}
		}
		target := filepath.Join(dir, filepath.FromSlash(name))
		if isDir {
			kinds[name] = explicitDir
			if err := os.MkdirAll(target, 0o700); err != nil {
				return manifest{}, fmt.Errorf("unpack %s: %w", name, err)
			}
			continue
		}
		kinds[name] = file
		if name == keyName && h.Size != secret.KeySize {
			return manifest{}, invalid("%s must be %d bytes", keyName, secret.KeySize)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return manifest{}, fmt.Errorf("unpack %s: %w", name, err)
		}
		if err := writeEntry(target, tr); err != nil {
			var pe *fs.PathError
			if errors.As(err, &pe) {
				return manifest{}, fmt.Errorf("unpack %s: %w", name, err)
			}
			return manifest{}, damaged(err)
		}
	}
	if kinds[dbName] != file {
		return manifest{}, invalid("the archive has no %s", dbName)
	}
	// 一直读到 gzip 流的末尾：这时才校验它的 CRC 与长度；加密的备份也是到这里才验到末块，截断与末尾多出的数据在这里发现。
	if _, err := io.Copy(io.Discard, src); err != nil {
		return manifest{}, damaged(err)
	}
	return m, nil
}

func readManifest(tr *tar.Reader) (manifest, error) {
	h, err := tr.Next()
	if err != nil {
		return manifest{}, damaged(err)
	}
	if h.Name != manifestName || h.Typeflag != tar.TypeReg || h.Size > maxManifest {
		return manifest{}, invalid("not a cantabox backup (no %s at the start)", manifestName)
	}
	var m manifest
	if err := json.NewDecoder(tr).Decode(&m); err != nil {
		if known(err) {
			return manifest{}, err
		}
		return manifest{}, invalid("%s is not valid JSON", manifestName)
	}
	switch {
	case m.Format != formatName:
		return manifest{}, invalid("not a cantabox backup")
	case m.Version > formatVersion:
		return manifest{}, fmt.Errorf("%w (backup format %d)", ErrTooNew, m.Version)
	case m.Version < 1:
		return manifest{}, invalid("unknown backup format version %d", m.Version)
	case !filepath.IsAbs(m.CertsDir) || filepath.Clean(m.CertsDir) != m.CertsDir:
		return manifest{}, invalid("%s has no valid certificate directory", manifestName)
	}
	return m, nil
}

// entryName 检查条目的类型与路径，返回去掉末尾斜杠的名字。
func entryName(h *tar.Header) (string, error) {
	name := strings.TrimSuffix(h.Name, "/")
	if h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeDir {
		return "", invalid("entry %q is not a regular file or directory (links and devices are not allowed)", name)
	}
	if !filepath.IsLocal(name) || path.Clean(name) != name || strings.ContainsFunc(name, func(r rune) bool { return r == '\\' || r < 0x20 || r == 0x7f }) {
		return "", invalid("entry %q has an unsafe path", name)
	}
	isDir := h.Typeflag == tar.TypeDir
	switch {
	case name == dbName || name == keyName:
		if isDir {
			return "", invalid("entry %q must be a file", name)
		}
	case name == certsName:
		if !isDir {
			return "", invalid("entry %q must be a directory", name)
		}
	case strings.HasPrefix(name, certsName+"/"):
	default:
		return "", invalid("unexpected entry %q", name)
	}
	return name, nil
}

// writeEntry 新建 path（不覆盖）并写入 r 的内容。落盘后才返回：暂存目录改名成待恢复之后断电，也不会换上空文件。
// ponytail: 只 fsync 文件，不逐个 fsync 新建的子目录（ext4 等日志文件系统在 fsync 文件时一并提交目录项）。
func writeEntry(path string, r io.Reader) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// damaged 给 gzip、tar 报上来的错误归类：本包已经分好类的原样返回，其余都是"归档坏了"。
func damaged(err error) error {
	if known(err) {
		return err
	}
	return invalid("the archive is damaged: %v", err)
}

// limitedReader 最多交出 left 个字节，再多就是 ErrTooLarge（而不是像 io.LimitReader 那样悄悄截断）。
type limitedReader struct {
	r    io.Reader
	left int64
}

func (l *limitedReader) Read(p []byte) (int, error) {
	if l.left < 0 {
		return 0, ErrTooLarge
	}
	if int64(len(p)) > l.left+1 {
		p = p[:l.left+1]
	}
	n, err := l.r.Read(p)
	l.left -= int64(n)
	if l.left < 0 {
		return n, ErrTooLarge
	}
	return n, err
}
