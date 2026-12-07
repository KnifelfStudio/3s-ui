// Package panelhttps 让面板自己的端口同时说 HTTPS：同一个端口上按第一个字节区分 TLS 与明文（listener.go），
// 面板基础域名有已签发的证书时就出示它。
//
// 证书不单独选：按基础域名从证书表里现找（覆盖它的、已签发的那张，见 Store.CertFor），所以域名改了、证书签发或续签了都立即生效，
// 不用重启。没有证书时 TLS 握手失败，而明文照常可用：首次登录、申请证书这条路不会被锁住，证书过期或配错也不会把管理员锁在外面。
// 有证书时，用基础域名访问的明文请求被重定向到 HTTPS（Handler）；用 IP 访问不受影响。
package panelhttps

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
)

// Cert 是面板该出示的证书（certs 表里的一条），由 Store 查出。
type Cert struct {
	Domain            string // 证书记录的域名，可能是泛域名
	CertFile, KeyFile string
}

// Store 是 Service 需要的持久化能力，由 store.PanelHTTPS 实现。
type Store interface {
	// CertFor 返回覆盖 host（小写）且已签发、有文件的证书；没有时 ok 为 false。
	CertFor(ctx context.Context, host string) (c Cert, ok bool, err error)
}

// Config 是 Service 的依赖。
type Config struct {
	Store Store
	// Domain 返回设置里的面板基础域名，没设置时为空串。每次握手与重定向都现读，改了立即生效。
	Domain func(ctx context.Context) (string, error)
	Log    *slog.Logger
}

// Service 管面板 HTTPS：给监听器配证书，给明文请求做重定向，报告状态。并发安全。
type Service struct {
	cfg Config

	mu    sync.Mutex
	pairs map[[2]string]*keyPair // 按文件路径缓存，续签后文件内容变了由 keyPair 自己发现
}

func NewService(cfg Config) (*Service, error) {
	if cfg.Store == nil || cfg.Domain == nil || cfg.Log == nil {
		return nil, errors.New("panelhttps: Store, Domain and Log are required")
	}
	return &Service{cfg: cfg, pairs: map[[2]string]*keyPair{}}, nil
}

// State 是面板 HTTPS 此刻的状态。
type State string

const (
	StateOff    State = "off"     // 没设置基础域名
	StateNoCert State = "no_cert" // 设置了基础域名，但证书页里没有覆盖它的已签发证书，只有明文可用
	StateOn     State = "on"      // 在用证书
	StateError  State = "error"   // 找到了证书，但文件读不出来，只有明文可用
)

// Status 是设置页显示的面板 HTTPS 状态。
type Status struct {
	State State
	// CertDomain 是在用（或读不出）的证书记录的域名，可能是泛域名。
	CertDomain string
	// Error 在 StateError 时是读不出的原因；在 StateOn 时非空表示证书文件最近一次重新读取失败，出示的仍是上一份。
	Error string
}

// Status 现查基础域名与证书。
func (s *Service) Status(ctx context.Context) (Status, error) {
	domain, err := s.cfg.Domain(ctx)
	if err != nil {
		return Status{}, err
	}
	if domain == "" {
		return Status{State: StateOff}, nil
	}
	c, ok, err := s.cfg.Store.CertFor(ctx, strings.ToLower(domain))
	switch {
	case err != nil:
		return Status{}, err
	case !ok:
		return Status{State: StateNoCert}, nil
	}
	k, err := s.keys(c)
	if err != nil {
		return Status{State: StateError, CertDomain: c.Domain, Error: err.Error()}, nil
	}
	st := Status{State: StateOn, CertDomain: c.Domain}
	if _, err := k.get(); err != nil {
		st.Error = err.Error()
	}
	return st, nil
}

// keys 返回 c 的文件对。读不出时不缓存失败，下次再试。
func (s *Service) keys(c Cert) (*keyPair, error) {
	id := [2]string{c.CertFile, c.KeyFile}
	s.mu.Lock()
	defer s.mu.Unlock()
	if k := s.pairs[id]; k != nil {
		return k, nil
	}
	k, err := loadKeyPair(c.CertFile, c.KeyFile, s.cfg.Log)
	if err != nil {
		return nil, err
	}
	s.pairs[id] = k
	return k, nil
}

// Listener 把面板端口上的监听器 ln 变成同时接受明文与 TLS 的监听器。
func (s *Service) Listener(ln net.Listener) net.Listener {
	return newSniffListener(ln, &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: s.certificate})
}

// certificate 是握手时出示的证书：基础域名对应的那张。没有时握手失败（客户端看到 TLS 错误，明文不受影响）。
// SNI 不是基础域名（别的域名指过来、直接用 IP、不带 SNI）也直接拒绝，不出示证书：否则浏览器只弹个证书不匹配的警告，
// 点"继续访问"就进了面板，"只有基础域名能访问面板"就成了空话。
func (s *Service) certificate(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	ctx := hello.Context()
	domain, err := s.cfg.Domain(ctx)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(strings.TrimSuffix(hello.ServerName, "."), domain) {
		return nil, errors.New("panel HTTPS: SNI is not the panel domain")
	}
	c, ok, err := s.cfg.Store.CertFor(ctx, strings.ToLower(domain))
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("panel HTTPS has no certificate for the panel domain")
	}
	k, err := s.keys(c)
	if err != nil {
		return nil, err
	}
	cert, _ := k.get() // 读不出新文件时照样出示上一份
	return cert, nil
}

// Handler 在 h 前面加一道：有证书时，用基础域名访问的明文请求重定向到同一个主机与端口的 HTTPS。
// 用 IP 或别的主机名访问的不动（明文是证书过期、配错时的退路；它们的 TLS 握手在 certificate 里已被拒绝）。用 307 而不是 301：浏览器不缓存它，
// 证书没了之后不会还被带去一个打不开的地址。前置代理已经终止了 TLS 的（带 X-Forwarded-Proto）也不重定向，免得循环。
func (s *Service) Handler(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil && r.Header.Get("X-Forwarded-Proto") == "" && s.redirect(w, r) {
			return
		}
		h.ServeHTTP(w, r)
	})
}

func (s *Service) redirect(w http.ResponseWriter, r *http.Request) bool {
	ctx := r.Context()
	domain, err := s.cfg.Domain(ctx)
	if err != nil || domain == "" {
		return false
	}
	if u, err := url.Parse("//" + r.Host); err != nil || !strings.EqualFold(u.Hostname(), domain) {
		return false
	}
	c, ok, err := s.cfg.Store.CertFor(ctx, strings.ToLower(domain))
	if err != nil || !ok {
		return false
	}
	if _, err := s.keys(c); err != nil {
		return false // 证书文件读不出时握手也会失败，别把人带过去
	}
	http.Redirect(w, r, "https://"+r.Host+r.URL.RequestURI(), http.StatusTemporaryRedirect)
	return true
}
