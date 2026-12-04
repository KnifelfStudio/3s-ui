package cert

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/caddyserver/certmagic"
	"github.com/mholt/acmez/v3"
	"github.com/mholt/acmez/v3/acme"
	"go.uber.org/zap"
)

// 这个文件是面板里唯一认识 certmagic 的地方（zaplog.go 是它的日志适配）。只用 certmagic 这个库，不运行 Caddy：
// 签发、续签、文件存储都由它负责，这里把设置翻译成它的配置、把它的事件翻译成面板的 Event。

// 事件名以 certmagic v0.25.6 的源码为准（config.go 里的 emit 调用）；这三个事件的 data 里都有 "identifier"（域名），
// 续签时 cert_obtaining 与 cert_obtained、cert_failed 另带 "renewal": true，cert_failed 带 "error"。
const (
	eventObtaining = "cert_obtaining"
	eventObtained  = "cert_obtained"
	eventFailed    = "cert_failed"
)

// translate 把 certmagic 的事件翻译成 Event；不关心的事件返回 false。
func translate(name string, data map[string]any) (Event, bool) {
	var kind EventKind
	switch name {
	case eventObtaining:
		kind = EventObtaining
	case eventObtained:
		kind = EventObtained
	case eventFailed:
		kind = EventFailed
	default:
		return Event{}, false
	}
	domain, _ := data["identifier"].(string)
	if domain == "" {
		return Event{}, false
	}
	ev := Event{Kind: kind, Domain: strings.ToLower(domain)}
	ev.Renewal, _ = data["renewal"].(bool)
	if kind == EventFailed {
		ev.Err = fmt.Sprint(data["error"])
	}
	return ev, true
}

// caDirectory 是各 CA 的 ACME 目录地址。
var caDirectory = map[CA]string{
	CALetsEncrypt: certmagic.LetsEncryptProductionCA,
	CAZeroSSL:     certmagic.ZeroSSLProductionCA,
}

const eventBuffer = 64

// Magic 用 certmagic 实现 Backend。证书落盘在 dir（certmagic 的文件存储：目录 0700、文件 0600），
// 不经过任何 HTTP 路由；Service 只把其中的文件路径告诉管理员。
type Magic struct {
	dir   string // 绝对路径
	log   *slog.Logger
	zlog  *zap.Logger
	cache *certmagic.Cache

	cur    atomic.Pointer[magicState] // 当前设置对应的配置；Configure 整体替换
	events chan Event
	base   context.Context // 全部托管的根 context，Close 时取消；不跟随调用 Manage 的 HTTP 请求
	stop   context.CancelFunc
	done   chan struct{}
	once   sync.Once

	mu      sync.Mutex
	cancels map[string]context.CancelFunc // 各域名当前这一轮托管任务的取消函数，Remove 与下一轮 Manage/Renew 用
	assign  map[string]assignment         // 各域名用哪种验证方式，选配置用
}

// assignment 是一个域名的验证方式（与 DNS 提供商 id）。
type assignment struct {
	challenge Challenge
	provider  string
}

// magicState 是按某一份设置建好的 certmagic 配置，加上它的 CA 存储键（落盘目录名的一部分）。
//
// 为什么一个验证方式一份配置：certmagic 的 Issuer 是配置级而不是域名级，而 ACMEIssuer 一旦设了 DNS01Solver，
// 就**只**用 DNS-01（v0.25.6 的 newACMEClient：DNS01Solver 非空时只登记 DNS-01，HTTP-01 与 TLS-ALPN-01 都不登记）。
// 所以"普通域名走 HTTP-01、泛域名与选了 DNS-01 的走 DNS-01"没法在一个 Issuer 里并存，只能分成几份配置：
// http 给 HTTP-01 证书，dns 每个提供商一份。它们共用同一个 Cache 与存储，各自的证书互不干扰；
// 首次签发由 Manage 挑好配置去 ManageAsync，续签由缓存经 GetConfigForCert 按域名找回同一份配置。
type magicState struct {
	http      *certmagic.Config
	dns       map[string]*certmagic.Config // 提供商 id → 该提供商的 DNS-01 配置
	issuerKey string
}

// configFor 返回 a 对应的配置。DNS-01 的提供商没配置时报错，而不是退回 HTTP-01：泛域名走 HTTP-01 必然失败，
// 普通域名悄悄换了验证方式则违背用户的选择。
func (st *magicState) configFor(a assignment) (*certmagic.Config, error) {
	switch a.challenge {
	case ChallengeHTTP01:
		return st.http, nil
	case ChallengeDNS01:
		if cfg, ok := st.dns[a.provider]; ok {
			return cfg, nil
		}
		return nil, fmt.Errorf("DNS provider %q is not configured", a.provider)
	}
	return nil, fmt.Errorf("unknown validation method %q", a.challenge)
}

// NewMagic 建好证书缓存（它会起一个续签维护协程，Close 时停止）并创建 dir。设置要稍后经 Configure 给出。
func NewMagic(dir string, log *slog.Logger) (*Magic, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve cert dir: %w", err)
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return nil, fmt.Errorf("create cert dir: %w", err)
	}
	m := &Magic{
		dir: abs, log: log, zlog: newZapLogger(log),
		events: make(chan Event, eventBuffer), done: make(chan struct{}),
		cancels: map[string]context.CancelFunc{}, assign: map[string]assignment{},
	}
	m.base, m.stop = context.WithCancel(context.Background())
	m.cache = certmagic.NewCache(certmagic.CacheOptions{
		// 配置是动态取的：设置或提供商凭据改了，已缓存证书的下一次续签就按新配置走。
		GetConfigForCert: m.configForCert,
		Logger:           m.zlog,
	})
	return m, nil
}

// configForCert 按证书的域名找回托管它时选的那份配置（续签与 OCSP 装订都经这里）。
func (m *Magic) configForCert(c certmagic.Certificate) (*certmagic.Config, error) {
	st := m.cur.Load()
	if st == nil {
		return nil, errors.New("ACME settings not applied yet")
	}
	if len(c.Names) == 0 {
		return nil, errors.New("certificate has no names")
	}
	m.mu.Lock()
	a, ok := m.assign[strings.ToLower(c.Names[0])]
	m.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("%s is not managed", c.Names[0])
	}
	return st.configFor(a)
}

var _ Backend = (*Magic)(nil)

// Configure 按 s 与 dns 建一套新的 certmagic 配置并换上：一份 HTTP-01，加每个已配置的 DNS 提供商各一份 DNS-01。
func (m *Magic) Configure(s Settings, dns map[string]DNSProvider) error {
	ca, ok := caDirectory[s.CA]
	if !ok {
		return fmt.Errorf("unknown CA %q", s.CA)
	}
	// newConfig 建一份配置；solver 为 nil 就是 HTTP-01，否则只做 solver 的 DNS-01（见 magicState）。
	newConfig := func(solver acmez.Solver) (*certmagic.Config, string) {
		cfg := certmagic.New(m.cache, certmagic.Config{
			Storage: &certmagic.FileStorage{Path: m.dir},
			Logger:  m.zlog,
			// 回调是同步的、返回错误会中止一次签发，所以只转发事件，永远返回 nil。
			OnEvent: m.onEvent,
		})
		iss := certmagic.NewACMEIssuer(cfg, certmagic.ACMEIssuer{
			CA:     ca,
			Email:  s.Email,
			Agreed: s.Agreed,
			// TLS-ALPN-01 要占 443，而 443 常被 sing-box 入站占用，永远不用。
			DisableTLSALPNChallenge: true,
			// 挑战期间 certmagic 在这个端口（缺省 80）上临时监听。
			AltHTTPPort: s.HTTPPort,
			// 单实例，用不着把挑战信息写进存储去分发。
			DisableDistributedSolvers: true,
			DNS01Solver:               solver,
			Logger:                    m.zlog,
			NewAccountFunc:            zeroSSLAccount(s),
		})
		cfg.Issuers = []certmagic.Issuer{iss}
		return cfg, iss.IssuerKey()
	}

	httpCfg, issuerKey := newConfig(nil)
	st := &magicState{http: httpCfg, dns: make(map[string]*certmagic.Config, len(dns)), issuerKey: issuerKey}
	for id, p := range dns {
		// 传播等待、超时用 certmagic 的默认值，解析 DNS 用系统默认解析器。
		cfg, _ := newConfig(&certmagic.DNS01Solver{DNSManager: certmagic.DNSManager{DNSProvider: p, Logger: m.zlog}})
		st.dns[id] = cfg
	}
	m.cur.Store(st)
	return nil
}

// zeroSSLAccount 返回注册 ACME 账号前的回调：ZeroSSL 的 ACME 要求外部账号绑定（EAB），
// 按邮箱向它的公开接口换一份即可（Caddy 的做法）。其他 CA 不需要。
func zeroSSLAccount(s Settings) func(context.Context, *certmagic.ACMEIssuer, acme.Account) (acme.Account, error) {
	if s.CA != CAZeroSSL {
		return nil
	}
	return func(ctx context.Context, iss *certmagic.ACMEIssuer, a acme.Account) (acme.Account, error) {
		if iss.ExternalAccount != nil {
			return a, nil
		}
		eab, err := zeroSSLEAB(ctx, s.Email)
		if err != nil {
			return a, fmt.Errorf("get ZeroSSL external account credentials: %w", err)
		}
		iss.ExternalAccount = eab
		return a, nil
	}
}

const zeroSSLEABEndpoint = "https://api.zerossl.com/acme/eab-credentials-email"

// zeroSSLEAB 用邮箱换 ZeroSSL 的 EAB 凭据。
// 未在真实 ZeroSSL 上验证：接口与字段名依据 Caddy 的实现。
func zeroSSLEAB(ctx context.Context, email string) (*acme.EAB, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, zeroSSLEABEndpoint, strings.NewReader(url.Values{"email": {email}}.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out struct {
		Success bool   `json:"success"`
		KeyID   string `json:"eab_kid"`
		MACKey  string `json:"eab_hmac_key"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&out); err != nil {
		return nil, fmt.Errorf("decode response (HTTP %d): %w", resp.StatusCode, err)
	}
	if !out.Success || out.KeyID == "" || out.MACKey == "" {
		return nil, fmt.Errorf("ZeroSSL refused (HTTP %d)", resp.StatusCode)
	}
	return &acme.EAB{KeyID: out.KeyID, MACKey: out.MACKey}, nil
}

func (m *Magic) onEvent(_ context.Context, name string, data map[string]any) error {
	ev, ok := translate(name, data)
	if !ok {
		return nil
	}
	select {
	case m.events <- ev:
	case <-m.done: // 关闭之后没人再收事件，别卡住 certmagic 的协程
	}
	return nil
}

func (m *Magic) Events() <-chan Event { return m.events }

// Manage 开始托管 c.Domain，按它的验证方式挑配置。certmagic 的 ManageAsync 立即返回，签发与续签在它自己的协程里进行。
func (m *Magic) Manage(c Cert) error {
	d, cfg, ctx, cancel, err := m.start(c)
	if err != nil {
		return err
	}
	if err := cfg.ManageAsync(ctx, []string{d}); err != nil {
		cancel()
		return err
	}
	return nil
}

// renewTimeout 是一次手动续签最多等多久。正常的签发一两分钟内结束（DNS-01 要等记录传播）；
// 超时多半是拿不到 certmagic 的存储锁，这时让管理员看到失败，而不是一直显示"续签中"。
const renewTimeout = 10 * time.Minute

// Renew 用 certmagic 的 RenewCertSync(force=true) 立即续签 c.Domain：只试一次、不按退避重试，失败直接返回给 Service 记下。
// 已在缓存里托管的证书再 ManageAsync 什么也不做（manageOne 见到已托管就返回），所以手动续签只能走它。
// 它会先取消这个域名上一轮托管任务：面板启动时 ManageAsync 对临近到期的证书起的 RenewCertAsync 会在持有存储锁的情况下
// 按退避重试很久，不取消它这里就只能等锁。它“同步”的另一层意思是交互式：没有邮箱或没同意条款时会去问标准输入，
// 所以调用方（Service.Renew）先检查 ACME 设置就绪；这份配置与设置同源，不会走到提问那一步。
// 它不更新 certmagic 的内存缓存，这无关紧要：面板只用落盘的文件，维护循环到旧证书该续签时发现存储里的已续过、会重新载入。
func (m *Magic) Renew(c Cert) error {
	d, cfg, ctx, cancel, err := m.start(c)
	if err != nil {
		return err
	}
	ctx, stop := context.WithTimeout(ctx, renewTimeout)
	defer stop()
	defer cancel() // 这一轮任务只有这次续签；缓存的维护循环用它自己的 context，不受影响
	return cfg.RenewCertSync(ctx, d, true)
}

// start 为 c 开始新的一轮托管任务：挑好配置、取消同一域名的上一轮、登记验证方式（续签经 configForCert 按它找回配置）。
func (m *Magic) start(c Cert) (string, *certmagic.Config, context.Context, context.CancelFunc, error) {
	d, err := NormalizeDomain(c.Domain)
	if err != nil {
		return "", nil, nil, nil, err
	}
	st := m.cur.Load()
	if st == nil {
		return "", nil, nil, nil, errors.New("ACME settings not applied yet")
	}
	a := assignment{challenge: c.Challenge, provider: c.Provider}
	cfg, err := st.configFor(a)
	if err != nil {
		return "", nil, nil, nil, err
	}
	ctx, cancel := context.WithCancel(m.base)
	m.mu.Lock()
	if prev := m.cancels[d]; prev != nil {
		prev()
	}
	m.cancels[d] = cancel
	m.assign[d] = a
	m.mu.Unlock()
	return d, cfg, ctx, cancel, nil
}

func (m *Magic) path(key string) string { return filepath.Join(m.dir, filepath.FromSlash(key)) }

// Locate 读 domain 在当前 CA 名下已落盘的证书。
func (m *Magic) Locate(domain string) (Files, bool, error) {
	st := m.cur.Load()
	if st == nil {
		return Files{}, false, errors.New("ACME settings not applied yet")
	}
	keys := certmagic.StorageKeys
	f := Files{CertFile: m.path(keys.SiteCert(st.issuerKey, domain)), KeyFile: m.path(keys.SitePrivateKey(st.issuerKey, domain))}
	raw, err := os.ReadFile(f.CertFile)
	if errors.Is(err, fs.ErrNotExist) {
		return Files{}, false, nil
	}
	if err != nil {
		return Files{}, false, err
	}
	if _, err := os.Stat(f.KeyFile); errors.Is(err, fs.ErrNotExist) {
		return Files{}, false, nil
	} else if err != nil {
		return Files{}, false, err
	}
	block, _ := pem.Decode(raw)
	if block == nil || block.Type != "CERTIFICATE" {
		return Files{}, false, fmt.Errorf("%s: no certificate in file", f.CertFile)
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return Files{}, false, fmt.Errorf("%s: %w", f.CertFile, err)
	}
	f.NotAfter = leaf.NotAfter.UTC()
	return f, true, nil
}

// storageName 是 domain 在 certmagic 存储里的目录名（泛域名的 * 被改写成 wildcard_，*.a.com 即 wildcard_.a.com）。
// certmagic 的 Safe 是"清洗"：遇到 / 之类会悄悄删掉再继续，所以要求清洗后与预期完全一致才用，
// 预期就是域名本身（泛域名只把开头的 * 换成 wildcard_）；任何被清洗改动的输入都拒绝，而不是删到别的目录。
func storageName(domain string) (string, error) {
	want := domain
	if IsWildcard(domain) {
		want = "wildcard_" + domain[1:]
	}
	n := certmagic.StorageKeys.Safe(domain)
	if n == "" || n != want || n != filepath.Base(n) || n == "." || n == ".." || strings.ContainsAny(n, `/\*?[`) {
		return "", fmt.Errorf("refusing to use %q as a storage name", domain)
	}
	return n, nil
}

// Remove 停止托管 domain 并删掉它在存储里的文件（各 CA 目录下的证书、私钥、元数据，和 OCSP 缓存）。
// 路径只由校验过的域名经 storageName 拼成，所以删不到存储目录之外或别的域名；
// 泛域名与它的根域名是两个目录（wildcard_.a.com 与 a.com），互不影响。
// ponytail: 取消后 certmagic 正在进行中的一次签发仍可能在这之后写盘，留下一份孤儿文件；
// 单管理员、删除与签发恰好重叠的概率很小，真遇到了手动删数据目录下 certs/ 里对应的目录。
func (m *Magic) Remove(domain string) error {
	d, err := NormalizeDomain(domain)
	if err != nil {
		return err
	}
	name, err := storageName(d)
	if err != nil {
		return err
	}
	m.mu.Lock()
	if cancel := m.cancels[d]; cancel != nil {
		cancel()
		delete(m.cancels, d)
	}
	delete(m.assign, d)
	m.mu.Unlock()
	m.cache.RemoveManaged([]certmagic.SubjectIssuer{{Subject: d}})

	certs := m.path("certificates")
	entries, err := os.ReadDir(certs)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if err := os.RemoveAll(filepath.Join(certs, e.Name(), name)); err != nil {
			return err
		}
	}
	// OCSP 缓存文件名是 <name>-<哈希>。域名可以含连字符，所以 a.com 的前缀 "a.com-" 也会匹配到 a.com-b.net 的文件：
	// 哈希里没有点和连字符，据此只认剩下部分不含这两个字符的。
	staples, _ := filepath.Glob(filepath.Join(m.dir, "ocsp", name+"-*")) // name 里已排除通配符
	for _, p := range staples {
		if rest := strings.TrimPrefix(filepath.Base(p), name+"-"); strings.ContainsAny(rest, ".-") {
			continue
		}
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// Close 取消全部托管并停止续签维护，只生效一次。
func (m *Magic) Close() {
	m.once.Do(func() {
		close(m.done)
		m.stop() // 取消全部托管（各域名的 context 都派生自 base）
		m.cache.Stop()
	})
}
