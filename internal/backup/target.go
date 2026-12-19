package backup

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

// 定时备份的目标用注册表组织：每种一个文件（target_local.go、target_webdav.go、target_s3.go），在 init 里调 registerTarget
// 声明自己，新增一种只需要加一个文件；前端按字段定义渲染表单，同样不用改。注册表只在启动时由 init 写入，之后只读；
// Scheduler 经 SchedulerConfig.Targets 注入，测试可以换成假的。

// Target 是定时备份上传的目的地。文件名都由本包生成（scheduledName），不含路径分隔符。
type Target interface {
	// Put 上传 r 里的 size 个字节，同名覆盖。r 可以 Seek：S3 要先算出内容的哈希再上传。
	Put(ctx context.Context, name string, r io.ReadSeeker, size int64) error
	// List 列出目标位置里（不递归）的文件名。
	List(ctx context.Context) ([]string, error)
	// Delete 删除一个文件；本来就不存在不算错误。
	Delete(ctx context.Context, name string) error
}

// TargetField 描述目标的一项配置，前端据此渲染表单。
type TargetField struct {
	ID    string
	Label string
	// Secret 的值只写不读：加密后存库，绝不经 API 返回；保存时留空表示保持原值。其余字段照常回显，留空就是清空。
	Secret   bool
	Required bool
	Hint     string   // 输入框的占位示例
	Options  []string // 非空时只能取其中之一，留空取第一个
}

// TargetSpec 是一种目标的声明。
type TargetSpec struct {
	ID   string
	Name string
	// Remote 表示备份会离开这台服务器：备份里有全部私钥、凭据与主密钥，所以这种目标必须设加密口令。
	Remote bool
	Fields []TargetField
	// New 用（已通过 merge 校验的）字段值建出目标，只检查格式，不联网：配置对不对要到第一次备份时才知道。
	New func(values map[string]string) (Target, error)
}

var targetRegistry []TargetSpec

// registerTarget 供各目标文件的 init 调用。声明写错是编程错误，直接 panic，让测试与启动立刻暴露。
func registerTarget(s TargetSpec) {
	if s.ID == "" || s.Name == "" || s.New == nil || len(s.Fields) == 0 {
		panic("backup: incomplete target spec " + s.ID)
	}
	for _, f := range s.Fields {
		if f.ID == "" || f.Label == "" || (f.Secret && len(f.Options) > 0) {
			panic("backup: target " + s.ID + " has an invalid field " + f.ID)
		}
	}
	if slices.ContainsFunc(targetRegistry, func(o TargetSpec) bool { return o.ID == s.ID }) {
		panic("backup: duplicate target " + s.ID)
	}
	targetRegistry = append(targetRegistry, s)
	slices.SortFunc(targetRegistry, func(a, b TargetSpec) int { return strings.Compare(a.ID, b.ID) }) // init 顺序取决于文件名，展示顺序不该
}

// Targets 返回已注册的全部目标，按 id 排序。
func Targets() []TargetSpec { return slices.Clone(targetRegistry) }

const maxFieldLen = 1024

// merge 把提交的 in 与已保存的 old（目标换了就是空）合并成完整的字段值：秘密字段留空保持原值，其余字段以提交的为准。
// 错误信息里不含字段的值。
func (s TargetSpec) merge(old, in map[string]string) (map[string]string, error) {
	for id := range in {
		if !slices.ContainsFunc(s.Fields, func(f TargetField) bool { return f.ID == id }) {
			return nil, &InputError{Msg: fmt.Sprintf("unknown field %q for %s", id, s.Name)}
		}
	}
	out := make(map[string]string, len(s.Fields))
	for _, f := range s.Fields {
		v := strings.TrimSpace(in[f.ID])
		if v == "" && f.Secret {
			v = old[f.ID]
		}
		if v == "" && len(f.Options) > 0 {
			v = f.Options[0]
		}
		switch {
		case len(v) > maxFieldLen || strings.ContainsFunc(v, unicode.IsControl):
			return nil, &InputError{Msg: fmt.Sprintf("%s must be at most %d characters without line breaks", f.ID, maxFieldLen)}
		case len(f.Options) > 0 && !slices.Contains(f.Options, v):
			return nil, &InputError{Msg: fmt.Sprintf("%s must be one of %s", f.ID, strings.Join(f.Options, ", "))}
		case f.Required && v == "":
			return nil, &InputError{Msg: f.ID + " is required"}
		}
		if v != "" {
			out[f.ID] = v
		}
	}
	return out, nil
}

// split 把字段值分成回显的普通字段与加密保存的秘密字段。
func (s TargetSpec) split(values map[string]string) (config, secrets map[string]string) {
	config, secrets = map[string]string{}, map[string]string{}
	for _, f := range s.Fields {
		if v, ok := values[f.ID]; ok {
			if f.Secret {
				secrets[f.ID] = v
			} else {
				config[f.ID] = v
			}
		}
	}
	return config, secrets
}

// 定时备份的文件名：时间是 UTC（夏令时、改时区都不会让顺序乱掉），带 Z 与网页导出的文件名区分开，
// 保留策略只认这个格式，绝不碰目标位置里的其他文件（包括手动放进去的网页导出）。时间戳定长，字典序就是时间顺序。
const scheduledStamp = "20060102-150405"

var scheduledNameRe = regexp.MustCompile(`^cantabox-backup-[0-9]{8}-[0-9]{6}Z\.tar\.gz(\.enc)?$`)

func scheduledName(t time.Time, encrypted bool) string {
	name := "cantabox-backup-" + t.UTC().Format(scheduledStamp) + "Z.tar.gz"
	if encrypted {
		name += ".enc"
	}
	return name
}

// expired 从目标上的文件名里挑出按保留份数该删的。只看定时备份的命名；current（刚上传的）总是留下、占一个名额，
// 这样时钟被调回、新备份的时间戳反而更早时，删掉的也不会是它。kept 是清理之后剩下的份数（含 current）。
func expired(names []string, keep int, current string) (del []string, kept int) {
	var ours []string
	for _, n := range names {
		if n != current && scheduledNameRe.MatchString(n) && !slices.Contains(ours, n) {
			ours = append(ours, n)
		}
	}
	slices.Sort(ours)
	slices.Reverse(ours)
	room := max(keep-1, 0)
	if len(ours) <= room {
		return nil, len(ours) + 1
	}
	return ours[room:], room + 1
}

// remoteURL 检查管理员填的服务地址。只认 https：WebDAV 的 Basic 认证就是明文密码，走 http 等于交给链路上的任何人；
// 同机的回环地址（本机的 MinIO、rclone serve，以及测试）例外，可以用 http。
func remoteURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Opaque != "" {
		return nil, &InputError{Msg: "the address must be a URL like https://host/path"}
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, &InputError{Msg: "the address must not contain credentials, a query or a fragment"}
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !loopback(u.Hostname()) {
			return nil, &InputError{Msg: "the address must use https (http is only allowed for localhost)"}
		}
	default:
		return nil, &InputError{Msg: "the address must use https"}
	}
	return u, nil
}

func loopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}

// newRemoteClient 不跟随重定向：凭据只发给管理员填的那个地址，被重定向到别处一律当作失败，让管理员改成最终地址。
// 没有整体超时：备份可能很大，时限由每次备份的 context 给出。
func newRemoteClient() *http.Client {
	return &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// maxListBytes 是列目录响应的读取上限，防止对端返回没完没了的内容。
const maxListBytes = 16 << 20

// drain 读掉并关闭响应体，让连接能复用。
func drain(resp *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	_ = resp.Body.Close()
}

// uploadBody 把 r 包成请求体：不让 http 包在发送后关掉调用方的文件，并且只发 size 个字节。
func uploadBody(r io.Reader, size int64) io.ReadCloser { return io.NopCloser(io.LimitReader(r, size)) }
