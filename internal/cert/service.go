package cert

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/faillog"
)

// Store 是 Service 需要的持久化能力，由 store.Certs 实现。
type Store interface {
	List(ctx context.Context) ([]Cert, error) // 按 id
	Get(ctx context.Context, id int64) (Cert, error)
	ByDomain(ctx context.Context, domain string) (Cert, error)
	Create(ctx context.Context, c Cert) (Cert, error)
	// UpdateState 覆盖状态、文件、到期时间与最近一次结果（不动域名与创建时间）；记录已不存在时返回 ErrNotFound。
	UpdateState(ctx context.Context, c Cert) error
	Delete(ctx context.Context, id int64) error
	// InboundsUsing 返回引用证书 id 的入站名称（3.3：入站可以绑定面板证书）；没有就是空。
	InboundsUsing(ctx context.Context, id int64) ([]string, error)
	// Settings 返回保存过的 ACME 设置；没保存过时 ok 为 false。
	Settings(ctx context.Context) (s Settings, ok bool, err error)
	SaveSettings(ctx context.Context, s Settings) error
	// DNSCredentials 返回提供商 id 已加密的凭据；没保存过时 ok 为 false。库里从来没有明文。
	DNSCredentials(ctx context.Context, id string) (sealed []byte, ok bool, err error)
	SaveDNSCredentials(ctx context.Context, id string, sealed []byte) error
	DeleteDNSCredentials(ctx context.Context, id string) error
}

// Sealer 加解密要存库的凭据，由 *secret.Box 实现。aad 绑定密文属于哪个提供商。
type Sealer interface {
	Seal(plaintext, aad []byte) ([]byte, error)
	Open(sealed, aad []byte) ([]byte, error)
}

// Backend 是证书托管库的最小能力，由 *Magic（certmagic 的封装）实现。把它隔离出来，
// 是因为 certmagic 要联网、占端口、起后台协程，测试里不能真用它。
type Backend interface {
	// Configure 应用 ACME 设置与各 DNS 提供商（key 是提供商 id，只含已配置的）；之后的签发与续签都按新配置，不用重启。
	Configure(s Settings, dns map[string]DNSProvider) error
	// Manage 开始托管证书 c（域名、验证方式与提供商）：没有证书就异步申请，有就按到期时间续签。立即返回，结果经 Events 报告。
	// 托管的生命周期属于后端本身（到 Remove 或 Close 为止），不跟随调用方的 ctx：调用方常是一次 HTTP 请求，
	// 它一结束 ctx 就取消，签发不该跟着中断。对已在托管的域名再调用会取代上一次（凭据更新后、手动重试时用）。
	Manage(c Cert) error
	// Renew 立即强制续签已有证书的 c，只试一次，阻塞到出结果（或后端自己的超时、Remove、Close）；
	// 过程中的事件照常经 Events 报告，返回值是这次续签的结果。
	Renew(c Cert) error
	// Remove 停止托管 domain 并删除它落盘的全部文件。
	Remove(domain string) error
	// Locate 返回 domain 已落盘的证书；还没有时 ok 为 false。
	Locate(domain string) (f Files, ok bool, err error)
	Events() <-chan Event
	Close()
}

// Observer 在证书签发、续签或替换成功、结果已写进库之后收到通知（id 是证书的 id），app 据此让用到它的入站生效。
// 由 Run 的协程（或替换上传证书的请求）同步调用，必须立即返回：它挡住的是后面的事件，而 certmagic 的事件缓冲满了会卡住签发。
type Observer interface {
	CertObtained(id int64)
}

// Config 是 Service 的依赖。
type Config struct {
	Store   Store
	Backend Backend
	Secrets Sealer
	// Dir 是证书目录（数据目录的 certs/，与 certmagic 的存储同一处）；上传的证书存在它的 custom/<id>/ 下。
	Dir      string
	Log      *slog.Logger
	Observer Observer // 可选
	// Alert 在签发结果变化、已写进库之后调用，供告警（3.6）：failed 为真时是新的失败（c.LastError 是原因；
	// c.Status 为 issued 表示续签失败、旧证书仍可用，failed 表示从未签发成功），为假时是失败之后第一次成功。
	// "变化"与失败日志同一个判断（faillog）：certmagic 按退避重试同一个失败只报一次，原因变了再报。
	// 由 Run 的协程同步调用，必须立即返回（通知模块只把事件放进队列）。可选。
	Alert func(c Cert, failed bool)
	// DNSProviders 是可用的 DNS 提供商；零值取注册表（DNSProviders()），测试可以换成假的。
	DNSProviders []DNSProviderSpec
	Now          func() time.Time // 零值取 time.Now
	// CheckHTTPPort 在保存设置、HTTP-01 端口变了时调用，返回错误说明这个端口不能用（被面板或入站占着）；证书模块不认识这些，由装配的一方给。可选。
	CheckHTTPPort func(ctx context.Context, port int) error
}

// Service 是证书的增删改查与托管：增删在这里，签发结果由 Run 消费 Backend 的事件后写回。
type Service struct {
	cfg Config
	dir string // cfg.Dir 的绝对路径：落盘的路径要原样写进 sing-box 配置
	// failures 按域名各一个 faillog：certmagic 对同一个失败会按退避策略重试很多次，日志只在第一次出现与恢复时记。
	// 只在 Run 的协程里用，不需要锁。
	failures map[string]*faillog.Reporter
	// customMu 串行化上传、替换与删除：两次上传同一个域名不会都通过唯一性检查，替换与删除不会交错出孤儿文件。
	customMu sync.Mutex

	// mu 保护 renewing：正在手动续签的证书 id。续签在自己的协程里跑，结束后经 renewed 交给 Run 收尾。
	mu       sync.Mutex
	renewing map[int64]bool
	renewed  chan renewal
	stopped  chan struct{} // Run 退出时关闭，没人收尾了
}

// renewal 是一次手动续签的结果。
type renewal struct {
	id     int64
	domain string
	err    error
}

func NewService(cfg Config) (*Service, error) {
	if cfg.Store == nil || cfg.Backend == nil || cfg.Secrets == nil || cfg.Log == nil || cfg.Dir == "" {
		return nil, errors.New("cert: Store, Backend, Secrets, Dir and Log are required")
	}
	dir, err := filepath.Abs(cfg.Dir)
	if err != nil {
		return nil, fmt.Errorf("resolve cert dir: %w", err)
	}
	if cfg.DNSProviders == nil {
		cfg.DNSProviders = DNSProviders()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Service{
		cfg: cfg, dir: dir, failures: map[string]*faillog.Reporter{},
		renewing: map[int64]bool{}, renewed: make(chan renewal), stopped: make(chan struct{}),
	}, nil
}

func (s *Service) List(ctx context.Context) ([]Cert, error) {
	list, err := s.cfg.Store.List(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range list {
		list[i].Renewing = s.renewing[list[i].ID]
	}
	return list, err
}

func (s *Service) Get(ctx context.Context, id int64) (Cert, error) {
	c, err := s.cfg.Store.Get(ctx, id)
	s.mu.Lock()
	defer s.mu.Unlock()
	c.Renewing = err == nil && s.renewing[id]
	return c, err
}

// Settings 返回 ACME 设置，没保存过就是缺省值。
func (s *Service) Settings(ctx context.Context) (Settings, error) {
	v, ok, err := s.cfg.Store.Settings(ctx)
	if err != nil {
		return Settings{}, err
	}
	if !ok {
		return DefaultSettings(), nil
	}
	return v, nil
}

// UpdateSettings 整体替换 ACME 设置并让证书托管库立刻采用。
// ponytail: 换 CA 后，旧 CA 签出的证书文件留在原处、已缓存的证书续签时找不到新 CA 名下的记录；
// 换 CA 请删掉证书再重新申请，真有需要再做自动迁移。
func (s *Service) UpdateSettings(ctx context.Context, v Settings) (Settings, error) {
	if err := v.Normalize(); err != nil {
		return Settings{}, err
	}
	if s.cfg.CheckHTTPPort != nil {
		cur, err := s.Settings(ctx)
		if err != nil {
			return Settings{}, err
		}
		if v.HTTPPort != cur.HTTPPort {
			if err := s.cfg.CheckHTTPPort(ctx, v.HTTPPort); err != nil {
				return Settings{}, invalid("%v", err)
			}
		}
	}
	if err := s.configure(ctx, v); err != nil {
		return Settings{}, err
	}
	if err := s.cfg.Store.SaveSettings(ctx, v); err != nil {
		return Settings{}, err
	}
	return v, nil
}

// NewCert 是申请证书的请求。
type NewCert struct {
	Domain string
	// Challenge 缺省 http-01。
	Challenge Challenge
	// Provider 只用于 dns-01；缺省取第一家已配置的提供商。
	Provider string
}

// Create 登记证书并让 certmagic 异步申请，立即返回（状态 pending，之后随事件变化）。
// 没有 ACME 邮箱或没同意服务条款时拒绝：条款必须由用户显式同意。
func (s *Service) Create(ctx context.Context, n NewCert) (Cert, error) {
	d, err := NormalizeDomain(n.Domain)
	if err != nil {
		return Cert{}, err
	}
	ch, err := checkChallenge(d, n.Challenge, n.Provider)
	if err != nil {
		return Cert{}, err
	}
	settings, err := s.Settings(ctx)
	if err != nil {
		return Cert{}, err
	}
	if err := settings.Ready(); err != nil {
		return Cert{}, err
	}
	provider := ""
	if ch == ChallengeDNS01 {
		if provider, err = s.resolveProvider(ctx, n.Provider); err != nil {
			return Cert{}, err
		}
	}
	if _, err := s.cfg.Store.ByDomain(ctx, d); err == nil {
		return Cert{}, &ConflictError{Msg: fmt.Sprintf("a certificate for %q already exists", d)}
	} else if !errors.Is(err, ErrNotFound) {
		return Cert{}, err
	}
	c, err := s.cfg.Store.Create(ctx, Cert{Domain: d, Source: SourceACME, Names: []string{d}, Challenge: ch, Provider: provider, Status: StatusPending, CreatedAt: s.cfg.Now().UTC()})
	if err != nil {
		return Cert{}, err
	}
	if err := s.cfg.Backend.Manage(c); err != nil {
		// 没能开始托管就不留一条永远 pending 的记录。
		if derr := s.cfg.Store.Delete(context.WithoutCancel(ctx), c.ID); derr != nil {
			s.cfg.Log.Error("roll back certificate record", "domain", d, "err", derr)
		}
		return Cert{}, fmt.Errorf("start managing %s: %w", d, err)
	}
	return c, nil
}

// checkChallenge 校验验证方式与域名、提供商的组合，返回规整后的验证方式。
func checkChallenge(domain string, ch Challenge, provider string) (Challenge, error) {
	if ch == "" {
		ch = ChallengeHTTP01
	}
	switch ch {
	case ChallengeHTTP01:
		if IsWildcard(domain) {
			return "", invalid("wildcard certificates can only be validated with DNS-01")
		}
		if provider != "" {
			return "", invalid("a DNS provider only applies to DNS-01")
		}
	case ChallengeDNS01:
	default:
		return "", invalid("unknown validation method %q, use %q or %q", ch, ChallengeHTTP01, ChallengeDNS01)
	}
	return ch, nil
}

// resolveProvider 返回 DNS-01 要用的提供商 id，要求它的凭据已配置。没指定时取第一家已配置的。
func (s *Service) resolveProvider(ctx context.Context, id string) (string, error) {
	if id != "" {
		spec, ok := s.spec(id)
		if !ok {
			return "", invalid("unknown DNS provider %q", id)
		}
		if _, ok, err := s.credentials(ctx, spec); err != nil {
			return "", err
		} else if !ok {
			return "", ErrDNSProviderNotConfigured
		}
		return id, nil
	}
	for _, spec := range s.cfg.DNSProviders {
		if _, ok, err := s.credentials(ctx, spec); err != nil {
			return "", err
		} else if ok {
			return spec.ID, nil
		}
	}
	return "", ErrDNSProviderNotConfigured
}

// Delete 停止托管并删除记录与落盘的证书文件。先删记录：之后迟到的事件找不到它就丢弃，
// 不会把状态写回一条已经不存在的证书。还有入站绑定着它时拒绝：入站会悄悄失去证书，从配置里消失。
// 面板自己的 HTTPS 不拦：它按基础域名现找证书，找不到时面板端口仍可用明文访问。上传的证书不归 certmagic 管，只删它自己的 custom/<id>/。
func (s *Service) Delete(ctx context.Context, id int64) error {
	s.customMu.Lock()
	defer s.customMu.Unlock()
	c, err := s.cfg.Store.Get(ctx, id)
	if err != nil {
		return err
	}
	users, err := s.cfg.Store.InboundsUsing(ctx, id)
	if err != nil {
		return err
	}
	if len(users) > 0 {
		return &ConflictError{Msg: fmt.Sprintf("the certificate is used by inbound(s) %q; switch them to another certificate or delete them first", users)}
	}
	if err := s.cfg.Store.Delete(ctx, id); err != nil {
		return err
	}
	if c.Source == SourceCustom {
		if err := os.RemoveAll(s.customDir(id)); err != nil {
			return fmt.Errorf("remove files of %s: %w", c.Domain, err)
		}
		return nil
	}
	if err := s.cfg.Backend.Remove(c.Domain); err != nil {
		return fmt.Errorf("remove files of %s: %w", c.Domain, err)
	}
	return nil
}

// Renew 让管理员立即续签 ACME 证书 id，立即返回（续签在后台进行，结果由事件写回，与自动续签一样）：
//   - 已有证书（issued）：强制续签一次；进行中 Renewing 为 true，成功或失败都写进最近一次结果，失败时证书照常可用。
//   - 首次申请失败（failed）：certmagic 在退避等待下一次重试，这里让它立刻重来；状态回到 pending，随事件变化。
//
// 上传的证书不能续签（面板没有它的 CA），用 Replace；首次签发或续签已在进行中时 409。
// 与 Create 一样要求 ACME 设置就绪、DNS-01 的提供商已配置：续签用证书自己的验证方式。
func (s *Service) Renew(ctx context.Context, id int64) (Cert, error) {
	c, err := s.Get(ctx, id)
	if err != nil {
		return Cert{}, err
	}
	if c.Source == SourceCustom {
		return Cert{}, invalid("uploaded certificates are not renewed by the panel; upload the new certificate with replace")
	}
	if c.Status == StatusPending || c.Status == StatusIssuing {
		return Cert{}, &ConflictError{Msg: "the certificate is being issued right now"}
	}
	settings, err := s.Settings(ctx)
	if err != nil {
		return Cert{}, err
	}
	if err := settings.Ready(); err != nil {
		return Cert{}, err
	}
	if c.Challenge == ChallengeDNS01 {
		if _, err := s.resolveProvider(ctx, c.Provider); err != nil {
			return Cert{}, err
		}
	}
	if c.Status == StatusFailed {
		c.Status = StatusPending
		if err := s.cfg.Store.UpdateState(ctx, c); err != nil {
			return Cert{}, err
		}
		if err := s.cfg.Backend.Manage(c); err != nil {
			c.Status = StatusFailed
			if serr := s.cfg.Store.UpdateState(context.WithoutCancel(ctx), c); serr != nil {
				s.cfg.Log.Error("restore certificate state", "domain", c.Domain, "err", serr)
			}
			return Cert{}, fmt.Errorf("restart managing %s: %w", c.Domain, err)
		}
		return c, nil
	}

	s.mu.Lock()
	if s.renewing[id] {
		s.mu.Unlock()
		return Cert{}, &ConflictError{Msg: "a renewal of this certificate is already in progress"}
	}
	s.renewing[id] = true
	s.mu.Unlock()
	go func(c Cert) {
		r := renewal{id: id, domain: c.Domain, err: s.cfg.Backend.Renew(c)}
		select {
		case s.renewed <- r:
		case <-s.stopped:
		}
	}(c)
	c.Renewing = true
	return c, nil
}

// Run 恢复托管 certs 表里的全部域名，然后消费证书库的事件、把结果写回表里，直到 ctx 取消。
// 退出时关闭证书库（停止续签维护）。
func (s *Service) Run(ctx context.Context) {
	defer s.cfg.Backend.Close()
	defer close(s.stopped)
	if err := s.restore(ctx); err != nil {
		s.cfg.Log.Error("restore certificate management", "err", err)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-s.cfg.Backend.Events():
			s.handle(ctx, ev)
		case r := <-s.renewed:
			s.finishRenewal(ctx, r)
		}
	}
}

// finishRenewal 收尾一次手动续签。续签期间的事件在 Backend.Renew 返回之前就已同步放进事件缓冲，先把它们记下，
// 再清掉 Renewing：否则前端可能先看到"续签结束"、后看到结果，轮询在结果出来之前就停了。
// 失败时把返回的错误记成最近一次结果：有些失败（拿不到存储锁、超时）发生在 certmagic 发出任何事件之前。
func (s *Service) finishRenewal(ctx context.Context, r renewal) {
	for drained := false; !drained; {
		select {
		case ev := <-s.cfg.Backend.Events():
			s.handle(ctx, ev)
		default:
			drained = true
		}
	}
	if r.err != nil {
		s.handle(ctx, Event{Kind: EventFailed, Domain: r.domain, Renewal: true, Err: r.err.Error()})
	}
	s.mu.Lock()
	delete(s.renewing, r.id)
	s.mu.Unlock()
}

// restore 应用保存的 ACME 设置与 DNS 提供商，并对每个域名开始托管。证书文件已经在磁盘上、记录却还不是 issued 时
// （上次在写回结果之前退出了），先按磁盘上的现状补记，而不是等一个不会再来的 obtained 事件。
func (s *Service) restore(ctx context.Context) error {
	settings, err := s.Settings(ctx)
	if err != nil {
		return err
	}
	if err := s.configure(ctx, settings); err != nil {
		return err
	}
	certs, err := s.cfg.Store.List(ctx)
	if err != nil {
		return err
	}
	for _, c := range certs {
		if c.Source == SourceCustom {
			continue // 上传的证书不归 certmagic 管
		}
		if c.Status != StatusIssued {
			if files, ok, err := s.cfg.Backend.Locate(c.Domain); err != nil {
				s.cfg.Log.Warn("inspect certificate files", "domain", c.Domain, "err", err)
			} else if ok {
				s.saveObtained(ctx, c.apply(Event{Kind: EventObtained, Domain: c.Domain}, files, s.cfg.Now().UTC()))
			}
		}
		if err := s.cfg.Backend.Manage(c); err != nil {
			s.cfg.Log.Error("manage certificate", "domain", c.Domain, "err", err)
		}
	}
	return nil
}

// handle 把一个事件写进对应证书的记录。找不到记录（已被删除）就丢弃。
func (s *Service) handle(ctx context.Context, ev Event) {
	c, err := s.cfg.Store.ByDomain(ctx, ev.Domain)
	if errors.Is(err, ErrNotFound) {
		delete(s.failures, ev.Domain)
		return
	}
	if err != nil {
		s.cfg.Log.Error("load certificate for event", "domain", ev.Domain, "err", err)
		return
	}
	if c.Source == SourceCustom {
		return // ACME 证书删掉后又上传了同名证书：迟到的事件不属于它
	}
	var files Files
	if ev.Kind == EventObtained {
		f, ok, err := s.cfg.Backend.Locate(ev.Domain)
		if err != nil || !ok {
			// 刚签发成功却读不到文件：当作失败记下，别写一条没有路径的 issued。
			if err == nil {
				err = errors.New("certificate files not found after issuance")
			}
			ev = Event{Kind: EventFailed, Domain: ev.Domain, Renewal: ev.Renewal, Err: err.Error()}
		}
		files = f
	}
	changed := s.report(ev)
	c = c.apply(ev, files, s.cfg.Now().UTC())
	var saved bool
	if ev.Kind == EventObtained {
		saved = s.saveObtained(ctx, c)
	} else {
		saved = s.save(ctx, c)
	}
	if changed && saved && s.cfg.Alert != nil {
		s.cfg.Alert(c, ev.Kind == EventFailed)
	}
}

// report 记录失败与恢复的日志（同一域名同一原因一次），返回这次是否是变化：新的失败原因，或失败之后的成功。
func (s *Service) report(ev Event) bool {
	r, ok := s.failures[ev.Domain]
	if !ok {
		r = faillog.New(s.cfg.Log.With("domain", ev.Domain), "certificate issuance failed", "certificate issuance recovered")
		s.failures[ev.Domain] = r
	}
	switch ev.Kind {
	case EventObtained:
		return r.Report(nil)
	case EventFailed:
		return r.Report(errors.New(ev.Err))
	}
	return false
}

// save 写回状态，写成了返回 true；记录已被删除不算错误（迟到的事件）。
// 写库失败（多半是别的写事务占着锁超过了 busy_timeout）时隔几秒再试：这条事件不会重来，丢了记录就一直停在 issuing。
func (s *Service) save(ctx context.Context, c Cert) bool {
	var err error
retry:
	for i := 1; ; i++ {
		err = s.cfg.Store.UpdateState(ctx, c)
		if err == nil || errors.Is(err, ErrNotFound) || i == saveAttempts {
			break
		}
		select {
		case <-ctx.Done():
			break retry
		case <-time.After(saveRetryDelay):
		}
	}
	if err != nil && !errors.Is(err, ErrNotFound) {
		s.cfg.Log.Error("save certificate state", "domain", c.Domain, "err", err)
	}
	return err == nil
}

const (
	saveAttempts   = 3
	saveRetryDelay = 2 * time.Second
)

// saveObtained 写回签发成功的结果，写进库之后才通知 Observer：它会按库里的状态重新生成 sing-box 配置。
func (s *Service) saveObtained(ctx context.Context, c Cert) bool {
	if !s.save(ctx, c) {
		return false
	}
	if s.cfg.Observer != nil {
		s.cfg.Observer.CertObtained(c.ID)
	}
	return true
}
