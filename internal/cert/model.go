// Package cert 管理面板的证书：由 certmagic（Caddy 自动 HTTPS 用的那套库）申请、续签、落盘的 ACME 证书，
// 以及管理员上传的自有证书，并记录它们的状态。
// 本包与 sing-box 配置无关：入站怎么用证书由 core 与 app 负责，这里只在证书文件更新后通知 Observer。
package cert

import (
	"errors"
	"fmt"
	"net"
	"regexp"
	"strings"
	"time"
)

// Status 是证书在面板里的状态。
type Status string

const (
	StatusPending Status = "pending" // 已登记，certmagic 还没开始
	StatusIssuing Status = "issuing" // 正在向 CA 申请（首次签发）
	StatusIssued  Status = "issued"  // 有可用的证书（续签失败也保持这个状态，错误记在 LastError）
	StatusFailed  Status = "failed"  // 首次签发失败；certmagic 会按退避策略继续重试，成功后转 issued
)

// Result 是最近一次签发/续签事件的结果。
type Result string

const (
	ResultNone  Result = ""
	ResultOK    Result = "ok"
	ResultError Result = "error"
)

// Challenge 是证书用哪种 ACME 验证方式。
type Challenge string

const (
	ChallengeHTTP01 Challenge = "http-01" // 缺省：面板临时监听 80 端口应答验证请求
	ChallengeDNS01  Challenge = "dns-01"  // 经 DNS 提供商加 TXT 记录；泛域名只能用它
)

// Source 是证书从哪来。
type Source string

const (
	SourceACME   Source = "acme"   // certmagic 申请与续签
	SourceCustom Source = "custom" // 管理员上传（custom.go），面板不续签，到期前由管理员替换
)

// Cert 是一个被托管的域名及其证书状态。
type Cert struct {
	ID int64
	// Domain 是域名，泛域名写成 *.example.com；它与 example.com 是两张不同的证书。域名在全部证书里唯一。
	Domain string
	Source Source
	// Names 是证书覆盖的全部域名（已规范化），Domain 在其中；ACME 证书只有 Domain 一个。
	Names []string
	// Challenge 是验证方式；Provider 是 dns-01 用的提供商 id（见 dnsprovider.go），http-01 时为空。上传的证书两者都为空。
	Challenge Challenge
	Provider  string
	Status    Status
	// NotAfter 是证书到期时间，零值表示还没签发过。
	NotAfter time.Time
	// CertFile 与 KeyFile 是证书链与私钥文件的绝对路径，签发成功后才有。它们在数据目录的 certs/ 下（0600），
	// 续签后路径不变（certmagic 原子替换文件内容）；入站绑定证书时由 core.Builder 查出。私钥内容不会经过 API。
	CertFile, KeyFile string
	// LastResult 与 LastError、LastResultAt 是最近一次事件的结果：成功时 LastError 为空；
	// 还没有过结果时 LastResult 为空、LastResultAt 为零值。
	LastResult   Result
	LastError    string
	LastResultAt time.Time
	CreatedAt    time.Time
	// Renewing 表示管理员手动发起的续签还没出结果（Service.Renew）。不落库：续签任务属于这个进程，重启后自然没有。
	Renewing bool
}

// InputError 表示提交的内容不合法，Msg 可以直接给用户看。httpapi 映射成 400。
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }

func invalid(format string, args ...any) error { return &InputError{Msg: fmt.Sprintf(format, args...)} }

// ConflictError 表示操作与现状冲突（域名已存在）。httpapi 映射成 409。
type ConflictError struct{ Msg string }

func (e *ConflictError) Error() string { return e.Msg }

var (
	// ErrNotFound 表示没有这条证书记录。
	ErrNotFound = errors.New("certificate not found")
	// ErrUnknownProvider 表示没有这个 DNS 提供商（注册表里没有）。
	ErrUnknownProvider = errors.New("unknown DNS provider")
	// ErrDNSProviderNotConfigured 表示要用 DNS-01，但所选提供商的凭据还没填。
	ErrDNSProviderNotConfigured = errors.New("configure the DNS provider credentials first")
	// ErrACMENotConfigured 表示还没填 ACME 邮箱或还没同意 CA 的服务条款：条款必须由用户显式同意，不替他同意。
	ErrACMENotConfigured = errors.New("set the ACME email and accept the CA's terms of service first")
)

// 域名的一个标签：1–63 个小写字母数字或连字符，不以连字符开头结尾。字符集收得很窄是有意的：
// 域名会拼进存储目录的路径（certmagic 的文件存储、删除时的目标路径），不能含 / .. 之类。
var domainLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// IsWildcard 报告 domain（已规范化）是否是 *.example.com 这种泛域名。
func IsWildcard(domain string) bool { return strings.HasPrefix(domain, "*.") }

// Covers 报告证书是否覆盖主机 host（已规范化的小写域名）：Names 里有它本身，或有恰好上一级的泛域名
// （*.example.com 覆盖 a.example.com，不覆盖 example.com 与 a.b.example.com）。不看签发状态，调用方自己判断证书能不能用。
func (c Cert) Covers(host string) bool {
	_, parent, _ := strings.Cut(host, ".")
	for _, n := range c.Names {
		if n == host || (IsWildcard(n) && parent != "" && n[2:] == parent) {
			return true
		}
	}
	return false
}

// NormalizeDomain 把输入规整成小写的域名并校验。只接受带至少一个点的 ASCII 域名（IDN 要写成 xn-- 的 punycode）；
// 不接受 IP（公共 CA 不给 IP 签这类证书，HTTP-01 也验证不了）。泛域名只允许最左一个标签是 *（*.example.com），
// 它能不能用还取决于验证方式（只有 DNS-01，由 Service.Create 检查）。
func NormalizeDomain(s string) (string, error) {
	d := strings.ToLower(strings.TrimSpace(s))
	d = strings.TrimSuffix(d, ".") // 绝对域名的写法
	switch {
	case d == "":
		return "", invalid("domain is required")
	case net.ParseIP(d) != nil:
		return "", invalid("IP addresses are not supported, use a domain name")
	case len(d) > 253:
		return "", invalid("domain is too long")
	}
	// * 只在最左一个标签、且独占这个标签时合法：它会被 certmagic 改写成 wildcard_ 拼进存储路径，
	// 其余位置一律拒绝，字符集因此仍然只有 [a-z0-9.-] 加开头的 "*."。
	rest, wild := strings.CutPrefix(d, "*.")
	if strings.Contains(rest, "*") {
		return "", invalid("a wildcard must be the whole leftmost label, like *.example.com")
	}
	labels := strings.Split(rest, ".")
	if len(labels) < 2 {
		return "", invalid("domain must be a fully qualified name like panel.example.com")
	}
	for _, l := range labels {
		if !domainLabel.MatchString(l) {
			return "", invalid("domain %q is not a valid host name (use letters, digits and hyphens; internationalized names must be written as xn-- punycode)", s)
		}
	}
	// 顶级域不能全是数字：挡掉 1.2.3.4 这类被写成"域名"的 IP 片段。
	if tld := labels[len(labels)-1]; strings.Trim(tld, "0123456789") == "" {
		return "", invalid("domain %q is not a valid host name", s)
	}
	if wild {
		return "*." + rest, nil
	}
	return rest, nil
}

// Event 是证书托管库（certmagic）报告的一件事，已经翻译成面板自己的词汇。
type Event struct {
	Kind    EventKind
	Domain  string
	Renewal bool   // 是续签而不是首次签发
	Err     string // 仅 EventFailed
}

type EventKind int

const (
	EventObtaining EventKind = iota + 1 // 开始申请或续签
	EventObtained                       // 成功，证书已落盘
	EventFailed                         // 失败（certmagic 会在退避之后重试）
)

// Files 是已落盘证书的位置与到期时间。
type Files struct {
	CertFile, KeyFile string
	NotAfter          time.Time
}

const maxErrorLen = 500

// apply 返回 c 在收到事件 ev 之后的状态；Obtained 事件要带上落盘文件 files。纯函数，状态转换的规则都在这里：
//   - 首次签发开始 → issuing；续签开始不改状态（旧证书还在用）。
//   - 成功 → issued，记下文件与到期时间，清掉错误。
//   - 失败 → 记下原因；首次签发失败转 failed，已有证书的续签失败保持 issued（证书仍然可用，由错误信息提醒）。
func (c Cert) apply(ev Event, files Files, now time.Time) Cert {
	switch ev.Kind {
	case EventObtaining:
		if !ev.Renewal {
			c.Status = StatusIssuing
		}
	case EventObtained:
		c.Status = StatusIssued
		c.CertFile, c.KeyFile, c.NotAfter = files.CertFile, files.KeyFile, files.NotAfter
		c.LastResult, c.LastError, c.LastResultAt = ResultOK, "", now
	case EventFailed:
		if !(ev.Renewal && c.Status == StatusIssued) {
			c.Status = StatusFailed
		}
		c.LastResult, c.LastError, c.LastResultAt = ResultError, truncate(ev.Err, maxErrorLen), now
	}
	return c
}

// truncate 按字符截断：ACME 的错误常带整段 JSON，只需要看到开头。
func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
