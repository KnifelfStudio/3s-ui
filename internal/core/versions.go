package core

// 核心的版本目录（4.3）：每个装过的核心在 <核心目录>/versions/<id>/ 下各占一个目录（sing-box 与 meta.json），
// 当前与上一个版本记在 settings（core.version、core.previous_version），不靠符号链接：
// 记录与配置在同一个事务里改、随事务回滚，换核心失败时数据库与运行中的核心不会分叉。
//
// id 是 "<版本>+<二进制 sha256 的前 8 位>"：官方发行版与自编译的同一版本号是两个不同的核心
// （后者带 with_v2ray_api），只用版本号作目录名，装其中一个就会覆盖另一个；同一个二进制装两次则落到同一个目录。

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/store"
)

// 版本管理在 settings 里的键：值是 versions/ 下的目录名（id），空或缺失表示没有。
const (
	SettingVersion         = "core.version"
	SettingPreviousVersion = "core.previous_version"
)

const (
	versionsDirName = "versions"
	metaName        = "meta.json"
	stagingPrefix   = ".staging-" // 以点开头，不会被当成版本目录
	// maxBinaryBytes 是解出来的 sing-box 的上限，maxPackageBytes 是上传或下载的包的上限（1.14 的核心约 40 MiB）。
	maxBinaryBytes  = 200 << 20
	maxPackageBytes = 200 << 20
	// tar.gz 里跳过的条目也要解压，所以解压总量与条目数另设上限，防压缩炸弹。
	maxUnpackedBytes = 512 << 20
	maxTarEntries    = 256
	// firstRunTimeout 是新装的核心第一次运行 version 的时间上限，比 versionTimeout 宽：新出现的可执行文件
	// 首次运行可能要先被系统扫描（macOS），磁盘也是冷的；这一步在写锁之外，等久一点没有代价。
	firstRunTimeout = 15 * time.Second
)

// 版本号：major.minor.patch，可带 semver 的预发布部分（如 1.15.0-beta.3）。字符集收窄，是因为它要拼进目录名。
var (
	versionRe   = regexp.MustCompile(`^\d{1,6}\.\d{1,6}\.\d{1,6}(?:-[0-9A-Za-z][0-9A-Za-z.-]{0,40})?$`)
	versionIDRe = regexp.MustCompile(`^(\d{1,6}\.\d{1,6}\.\d{1,6}(?:-[0-9A-Za-z][0-9A-Za-z.-]{0,40})?)\+[0-9a-f]{8}$`)
)

// NormalizeVersion 把 "v1.14.4"、" 1.14.4 " 这类写法规范成 "1.14.4"；认不出时返回错误。
func NormalizeVersion(s string) (string, error) {
	v := strings.TrimPrefix(strings.TrimSpace(s), "v")
	if !versionRe.MatchString(v) {
		return "", fmt.Errorf("%q is not a version like 1.14.4", s)
	}
	return v, nil
}

// validVersionID 判断 id 是不是本程序生成的版本目录名。它只由数字、字母、点、连字符和一个 + 组成、且以数字开头，
// 不可能是 "." ".." 或含路径分隔符，拼进路径不会穿越出 versions/。
func validVersionID(id string) bool { return versionIDRe.MatchString(id) }

func versionOfID(id string) string {
	if m := versionIDRe.FindStringSubmatch(id); m != nil {
		return m[1]
	}
	return ""
}

// CompareVersions 按 semver 的优先级比较两个规范化的版本号：a < b 返回负数，相等为 0。
// 预发布版低于同号的正式版；预发布部分逐段比较，纯数字段按数值且低于字母段，前缀相同时段少的低。
func CompareVersions(a, b string) int {
	aCore, aPre, _ := strings.Cut(a, "-")
	bCore, bPre, _ := strings.Cut(b, "-")
	as, bs := strings.Split(aCore, "."), strings.Split(bCore, ".")
	for i := 0; i < 3 && i < len(as) && i < len(bs); i++ {
		x, _ := strconv.Atoi(as[i])
		y, _ := strconv.Atoi(bs[i])
		if x != y {
			return x - y
		}
	}
	switch {
	case aPre == bPre:
		return 0
	case aPre == "":
		return 1
	case bPre == "":
		return -1
	}
	ap, bp := strings.Split(aPre, "."), strings.Split(bPre, ".")
	for i := 0; i < len(ap) && i < len(bp); i++ {
		x, xerr := strconv.Atoi(ap[i])
		y, yerr := strconv.Atoi(bp[i])
		switch {
		case xerr == nil && yerr == nil:
			if x != y {
				return x - y
			}
		case xerr == nil:
			return -1
		case yerr == nil:
			return 1
		default:
			if c := strings.Compare(ap[i], bp[i]); c != 0 {
				return c
			}
		}
	}
	return len(ap) - len(bp)
}

// InstalledVersion 是 versions/ 下装好的一个核心。
type InstalledVersion struct {
	ID          string    `json:"-"`
	Version     string    `json:"version"`
	V2RayAPI    bool      `json:"v2ray_api"` // 带 with_v2ray_api：按用户的流量统计要靠它
	Source      string    `json:"source"`    // upload / adopted / github:<owner>/<repo>
	SHA256      string    `json:"sha256"`    // sing-box 二进制的
	InstalledAt time.Time `json:"installed_at"`
	Size        int64     `json:"-"`
}

func (m *Manager) versionsDir() string { return filepath.Join(m.dir, versionsDirName) }

func (m *Manager) versionBinary(id string) string {
	return filepath.Join(m.versionsDir(), id, defaultBinaryName)
}

// managedBinary 是版本管理的当前核心（core.version）。没有记录、或记录的目录不在了（比如在另一台服务器上恢复了备份：
// 数据库随备份走，版本目录不随），退回 <核心目录>/sing-box：Docker 入口脚本与安装脚本放内置核心的地方，
// 也是版本管理之前的默认路径；Versions.Adopt 会在下次启动或换核心时把它纳管。
func (m *Manager) managedBinary(ctx context.Context, s *store.Settings) (string, error) {
	id, err := settingOrEmpty(ctx, s, SettingVersion)
	if err != nil {
		return "", err
	}
	if validVersionID(id) {
		if p := m.versionBinary(id); fileExists(p) {
			return p, nil
		}
	}
	return filepath.Join(m.dir, defaultBinaryName), nil
}

func settingOrEmpty(ctx context.Context, s *store.Settings, key string) (string, error) {
	v, err := s.Get(ctx, key)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	return v, err
}

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.Mode().IsRegular()
}

// installed 读 versions/<id>/ 的记录；目录不合规、没有二进制或记录时返回 ErrVersionNotFound。
func (m *Manager) installed(id string) (InstalledVersion, error) {
	if !validVersionID(id) {
		return InstalledVersion{}, fmt.Errorf("%w: %q", ErrVersionNotFound, id)
	}
	raw, err := os.ReadFile(filepath.Join(m.versionsDir(), id, metaName))
	if err != nil {
		return InstalledVersion{}, fmt.Errorf("%w: %s", ErrVersionNotFound, id)
	}
	var iv InstalledVersion
	if err := json.Unmarshal(raw, &iv); err != nil {
		return InstalledVersion{}, fmt.Errorf("%w: %s has an unreadable %s", ErrVersionNotFound, id, metaName)
	}
	info, err := os.Stat(m.versionBinary(id))
	if err != nil || !info.Mode().IsRegular() {
		return InstalledVersion{}, fmt.Errorf("%w: %s has no binary", ErrVersionNotFound, id)
	}
	iv.ID, iv.Size = id, info.Size()
	return iv, nil
}

// installedVersions 列出 versions/ 下的全部核心，版本号从新到旧、同号按安装时间从新到旧。不合规的目录忽略。
func (m *Manager) installedVersions() ([]InstalledVersion, error) {
	entries, err := os.ReadDir(m.versionsDir())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list core versions: %w", err)
	}
	var out []InstalledVersion
	for _, e := range entries {
		if !e.IsDir() || !validVersionID(e.Name()) {
			continue
		}
		if iv, err := m.installed(e.Name()); err == nil {
			out = append(out, iv)
		}
	}
	slices.SortFunc(out, func(a, b InstalledVersion) int {
		if c := CompareVersions(b.Version, a.Version); c != 0 {
			return c
		}
		return b.InstalledAt.Compare(a.InstalledAt)
	})
	return out, nil
}

// pruneVersions 返回要删除的版本：当前与上一个永远保留，其余按安装时间从新到旧补足，总数不超过 keep。
func pruneVersions(all []InstalledVersion, current, previous string, keep int) []string {
	kept := 0
	for _, iv := range all {
		if iv.ID == current || iv.ID == previous {
			kept++
		}
	}
	others := slices.DeleteFunc(slices.Clone(all), func(iv InstalledVersion) bool { return iv.ID == current || iv.ID == previous })
	slices.SortStableFunc(others, func(a, b InstalledVersion) int { return b.InstalledAt.Compare(a.InstalledAt) })
	var drop []string
	for _, iv := range others {
		if kept < keep {
			kept++
			continue
		}
		drop = append(drop, iv.ID)
	}
	return drop
}

// InputError 表示输入不可用：上传或下载的东西不是可用的 sing-box（格式不对、解不开、版本号认不出），或来源设置不合规。
// Msg 可以直接给用户看，httpapi 映射成 400。
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }

func invalid(format string, args ...any) error { return &InputError{Msg: fmt.Sprintf(format, args...)} }

// isExecutable 看文件开头像不像内核能执行的东西：ELF、Mach-O（开发机）或 #! 脚本。
// 只是在运行之前挡住传错的文件（zip、文本、网页），免得白白消耗一个一次性验证码；能否运行最终由 `version` 决定。
func isExecutable(head []byte) bool {
	for _, magic := range [][]byte{
		{0x7f, 'E', 'L', 'F'},
		{0xcf, 0xfa, 0xed, 0xfe}, {0xfe, 0xed, 0xfa, 0xcf}, {0xca, 0xfe, 0xba, 0xbe}, // Mach-O 64 位两种字节序、通用二进制
		{'#', '!'},
	} {
		if bytes.HasPrefix(head, magic) {
			return true
		}
	}
	return false
}

// readPackage 从 r 取出 sing-box 二进制写到 w，不运行任何东西：r 是 tar.gz（官方发行版的格式，只取名为 sing-box 的那一个条目）
// 或二进制本身。limit 是二进制的大小上限。
func readPackage(r io.Reader, w io.Writer, limit int64) error {
	br := bufio.NewReader(r)
	head, _ := br.Peek(4)
	if bytes.HasPrefix(head, []byte{0x1f, 0x8b}) {
		return ExtractTarGz(br, defaultBinaryName, w, limit)
	}
	if !isExecutable(head) {
		return invalid("not a sing-box binary or a .tar.gz package")
	}
	n, err := io.Copy(w, io.LimitReader(br, limit+1))
	if err != nil {
		return fmt.Errorf("copy binary: %w", err)
	}
	if n > limit {
		return invalid("the binary is larger than %d MiB", limit>>20)
	}
	return nil
}

// ExtractTarGz 只取出名为 name 的普通文件（在包的根目录或第一层目录里）写到 w，别的条目不落盘，也不运行任何东西。
// 链接、多个同名文件、带 .. 或绝对路径的名字一律拒绝：内容只写到调用方给的 w，本不会穿越，
// 但这样的包本身就可疑，不值得冒险去猜它想装哪一个。面板自更新（selfupdate）取包里的 cantabox 也用它。
func ExtractTarGz(r io.Reader, name string, w io.Writer, limit int64) error {
	zr, err := gzip.NewReader(r)
	if err != nil {
		return invalid("not a valid .tar.gz: %v", err)
	}
	lr := &io.LimitedReader{R: zr, N: maxUnpackedBytes}
	tr := tar.NewReader(lr)
	found := false
	for i := 0; ; i++ {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return invalid("the package is damaged or too large: %v", err)
		}
		if i >= maxTarEntries {
			return invalid("the package has more than %d entries", maxTarEntries)
		}
		entry := strings.TrimPrefix(hdr.Name, "./")
		if path.Base(entry) != name {
			continue
		}
		switch {
		case found:
			return invalid("the package contains more than one %s", name)
		case hdr.Typeflag != tar.TypeReg:
			return invalid("%s in the package is not a regular file", name)
		case path.IsAbs(entry) || strings.Contains(entry, "..") || strings.Count(entry, "/") > 1:
			return invalid("%s in the package has a suspicious path %q", name, hdr.Name)
		case hdr.Size > limit:
			return invalid("the binary is larger than %d MiB", limit>>20)
		}
		br := bufio.NewReader(tr)
		if head, _ := br.Peek(4); !isExecutable(head) {
			return invalid("%s in the package is not an executable", name)
		}
		if _, err := io.Copy(w, br); err != nil {
			return invalid("the package is damaged: %v", err)
		}
		found = true
	}
	if !found {
		return invalid("no %s in the package", name)
	}
	// tar 读到结束标记就停，gzip 的校验和（CRC 与长度）只在读到流的末尾时才核对：读完它，截断或损坏的包才会被发现。
	if _, err := io.Copy(io.Discard, lr); err != nil || lr.N == 0 {
		return invalid("the package is damaged or too large")
	}
	return nil
}

// staged 是暂存在 versions/.staging-*/ 里、还没运行过的核心。
type staged struct {
	dir    string
	bin    string
	sha256 string
}

func (s staged) remove() { _ = os.RemoveAll(s.dir) }

// stage 把包解到 versions/ 下一个新的暂存目录（0700，二进制 0700），不运行它。
func (m *Manager) stage(r io.Reader) (staged, error) {
	if err := os.MkdirAll(m.versionsDir(), 0o700); err != nil {
		return staged{}, fmt.Errorf("create versions dir: %w", err)
	}
	dir, err := os.MkdirTemp(m.versionsDir(), stagingPrefix)
	if err != nil {
		return staged{}, fmt.Errorf("create staging dir: %w", err)
	}
	st := staged{dir: dir, bin: filepath.Join(dir, defaultBinaryName)}
	if st.sha256, err = writeBinary(st.bin, r); err != nil {
		st.remove()
		return staged{}, err
	}
	return st, nil
}

// writeBinary 把包里的二进制写到 bin 并返回它的 sha256。
func writeBinary(bin string, r io.Reader) (sum string, err error) {
	f, err := os.OpenFile(bin, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
	if err != nil {
		return "", fmt.Errorf("create staged binary: %w", err)
	}
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}()
	h := sha256.New()
	if err := readPackage(r, io.MultiWriter(f, h), maxBinaryBytes); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), f.Sync()
}

// commit 运行暂存的二进制的 `version`，确认它是 sing-box、认出版本号与能力，然后改名成 versions/<id>/。
// 同一个二进制已经装过（目录已在）就丢掉暂存、沿用已有的。它会运行这个程序。
func (m *Manager) commit(ctx context.Context, st staged, source string, now time.Time) (InstalledVersion, error) {
	defer st.remove() // 改名成功后它已不在，RemoveAll 什么也不做
	out, err := readVersion(ctx, st.bin, firstRunTimeout)
	if err != nil {
		return InstalledVersion{}, invalid("running `sing-box version` failed: %v", err)
	}
	if !strings.HasPrefix(out, "sing-box version") {
		return InstalledVersion{}, invalid("this does not look like sing-box (unexpected output of version)")
	}
	ver, err := NormalizeVersion(parseVersion(out))
	if err != nil {
		// 自编译时没设 -X github.com/sagernet/sing-box/constant.Version=… 版本号就是 unknown。
		return InstalledVersion{}, invalid("unrecognised sing-box version: %v", err)
	}
	iv := InstalledVersion{
		ID: ver + "+" + st.sha256[:8], Version: ver, V2RayAPI: parseFeatures(out).V2RayAPI,
		Source: source, SHA256: st.sha256, InstalledAt: now.UTC(),
	}
	if have, err := m.installed(iv.ID); err == nil {
		if have.SHA256 != iv.SHA256 {
			return InstalledVersion{}, fmt.Errorf("core version %s is already installed with a different binary", iv.ID)
		}
		return have, nil
	}
	meta, err := json.Marshal(iv)
	if err != nil {
		return InstalledVersion{}, err
	}
	if err := writeFileSynced(filepath.Join(st.dir, metaName), meta); err != nil {
		return InstalledVersion{}, fmt.Errorf("write %s: %w", metaName, err)
	}
	if err := renameSynced(st.dir, filepath.Join(m.versionsDir(), iv.ID)); err != nil {
		return InstalledVersion{}, fmt.Errorf("install core version %s: %w", iv.ID, err)
	}
	return m.installed(iv.ID)
}

// cleanStaging 删掉上次没收拾的暂存目录（面板在下载或校验中途退出）。只在没有操作进行时调用。
func (m *Manager) cleanStaging() {
	entries, _ := os.ReadDir(m.versionsDir())
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), stagingPrefix) {
			_ = os.RemoveAll(filepath.Join(m.versionsDir(), e.Name()))
		}
	}
}
