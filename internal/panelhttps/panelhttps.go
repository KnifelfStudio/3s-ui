// Package panelhttps 是面板自身的 HTTPS（3.4）：在 HTTP 监听之外另开一个 HTTPS 端口（缺省 443），出示一张面板托管（certmagic 签发）的证书。
// HTTP 监听始终保留，所以 HTTPS 配错了（证书不对、端口被占）也不会把管理员锁在外面。
// 两个监听用同一个 handler，面板路径隔离与订阅端点的例外完全一致。
//
// 设置（证书、端口）保存后在面板重启时生效：开关与换端口会改变面板的访问地址，放在重启这一步，
// 前端就能在重启后把页面带到新地址，而不是让正在用的这个连接半路断掉。证书文件续签照旧热替换，不用重启。
package panelhttps

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"sync"
)

// settings 表里的键。
const (
	SettingCert = "panel.https_cert" // 选用的证书 id（certs 表）；缺失或 "0" 表示关
	SettingPort = "panel.https_port" // HTTPS 监听端口；缺失为 DefaultPort
)

// DefaultPort 是没设置过端口时的 HTTPS 端口。入站不许用 443（留给这里与前置的 HTTPS 入口），不会撞上。
const DefaultPort = 443

// Cert 是可以选用的面板证书（certs 表里的一条），由 Store 查出。
type Cert struct {
	Domain            string
	Issued            bool // 已签发且有文件
	CertFile, KeyFile string
}

// Store 是 Service 需要的持久化能力，由 store.PanelHTTPS 实现。
type Store interface {
	CertID(ctx context.Context) (int64, error) // 0 表示关
	SetCertID(ctx context.Context, id int64) error
	Port(ctx context.Context) (int, error) // 没设置过为 DefaultPort
	SetPort(ctx context.Context, port int) error
	Cert(ctx context.Context, id int64) (c Cert, ok bool, err error)
}

// Settings 是保存的设置，面板启动时按它开启 HTTPS。
type Settings struct {
	CertID int64 // 0 表示关
	Port   int
}

func load(ctx context.Context, st Store) (Settings, error) {
	id, err := st.CertID(ctx)
	if err != nil {
		return Settings{}, err
	}
	port, err := st.Port(ctx)
	if err != nil {
		return Settings{}, err
	}
	return Settings{CertID: id, Port: port}, nil
}

// TxRunner 在一个数据库事务里运行 fn（st 绑定这个事务）：设置的写入与监听的变化一起成败。
type TxRunner interface {
	InTx(ctx context.Context, fn func(st Store) error) error
}

// InputError 表示提交的内容不合法，Msg 可以直接给用户看。httpapi 映射成 400。
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }

func invalid(format string, args ...any) error { return &InputError{Msg: fmt.Sprintf(format, args...)} }

// ConflictError 表示与现状冲突（HTTPS 端口此刻监听不了：被别的程序占了、没有权限）。httpapi 映射成 409。
type ConflictError struct{ Msg string }

func (e *ConflictError) Error() string { return e.Msg }

// State 是面板 HTTPS 此刻（按启动时的设置）的状态。
type State string

const (
	StateOff   State = "off"   // 启动时没选证书
	StateOn    State = "on"    // 在监听
	StateError State = "error" // 启动时选了证书却没在监听（证书不可用、端口被占），面板只有 HTTP
)

// Status 是设置页显示的面板 HTTPS 状态。
type Status struct {
	Settings        // 保存的设置
	Domain   string // 保存的证书的域名，关着时为空
	// ActivePort 是这次启动时用的端口（State 说的就是它）。
	ActivePort int
	// RestartRequired 表示保存的设置与这次启动时用的不同，重启面板后才生效。
	RestartRequired bool
	State           State
	// Error 在 StateError 时是没能开启的原因；在 StateOn 时非空表示证书文件最近一次读取失败，出示的仍是上一份。
	Error string
}

// Config 是 Service 的依赖。
type Config struct {
	Store Store // 读已提交的状态
	Tx    TxRunner
	// Listen 打开 HTTPS 端口上的监听（与 HTTP 监听同一个主机）；面板要求 PROXY protocol 时由它包装（先剥 PROXY 头，再做 TLS）。
	Listen func(port int) (net.Listener, error)
	// Taken 列出 HTTPS 不能用的端口：面板自己的 HTTP、证书验证、核心接口端口，以及入站的端口。
	Taken func(ctx context.Context) ([]int, error)
	Log   *slog.Logger
}

// Service 管面板 HTTPS 的设置与监听：保存的设置在面板下次启动时生效。
type Service struct {
	cfg Config
	srv *server

	mu      sync.Mutex
	active  Settings // Start 读到并采用的设置
	problem string   // 选了证书却没在监听的原因（Start 失败时记下）
}

func NewService(cfg Config) (*Service, error) {
	if cfg.Store == nil || cfg.Tx == nil || cfg.Listen == nil || cfg.Taken == nil || cfg.Log == nil {
		return nil, errors.New("panelhttps: Store, Tx, Listen, Taken and Log are required")
	}
	return &Service{cfg: cfg, srv: &server{log: cfg.Log}}, nil
}

// Start 按保存的设置开启 HTTPS，handler 与 HTTP 监听是同一个。面板启动时、任何请求到来之前调用一次。
// 返回错误表示选了证书却开不起来（证书不可用、端口被占）：面板照常只用 HTTP，原因显示在设置页，由调用方记日志。
//
// ponytail: 启动时证书不可用就一直关着，证书恢复（重新签发）后要重启面板；
// 想自动恢复可以像 certLink 那样接 cert.Observer。
func (s *Service) Start(ctx context.Context, h http.Handler) error {
	set, err := load(ctx, s.cfg.Store)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.active = set
	s.mu.Unlock()
	if set.CertID == 0 {
		return nil
	}
	k, err := s.keyPair(ctx, s.cfg.Store, set.CertID)
	if err == nil {
		var ln net.Listener
		if ln, err = s.cfg.Listen(set.Port); err != nil {
			err = fmt.Errorf("cannot listen on panel HTTPS port %d: %w", set.Port, err)
		} else {
			err = s.srv.serve(h, ln, k)
		}
	}
	if err != nil {
		s.mu.Lock()
		s.problem = err.Error()
		s.mu.Unlock()
	}
	return err
}

// Close 在面板退出时停止 HTTPS 监听，至多等到 ctx 截止。
func (s *Service) Close(ctx context.Context) error { return s.srv.close(ctx) }

// Get 返回保存的设置与此刻的监听状态。
func (s *Service) Get(ctx context.Context) (Status, error) {
	set, err := load(ctx, s.cfg.Store)
	if err != nil {
		return Status{}, err
	}
	s.mu.Lock()
	active, problem := s.active, s.problem
	s.mu.Unlock()
	st := Status{Settings: set, ActivePort: active.Port, State: StateOff}
	// 关着时端口不起作用：只改端口不算要重启。
	st.RestartRequired = set.CertID != active.CertID || (set.CertID != 0 && set.Port != active.Port)
	if set.CertID != 0 {
		c, _, err := s.cfg.Store.Cert(ctx, set.CertID)
		if err != nil {
			return Status{}, fmt.Errorf("look up certificate: %w", err)
		}
		st.Domain = c.Domain
	}
	if active.CertID == 0 {
		return st, nil
	}
	listening, certErr := s.srv.status()
	if listening {
		st.State = StateOn
		if certErr != nil {
			st.Error = certErr.Error()
		}
		return st, nil
	}
	st.State, st.Error = StateError, problem
	return st, nil
}

// Update 保存设置（CertID 为 0 表示关闭 HTTPS），面板重启后生效。开启时先检查：证书存在、已签发、文件能读出且配对；
// 端口不是面板自己或入站在用的，且此刻能监听（被别的程序占了、没有权限绑定低端口都在这里报出来，而不是重启之后才发现）。
// 关闭时端口照样保存，不做检查：下次开启时再查。
func (s *Service) Update(ctx context.Context, set Settings) (Status, error) {
	if set.CertID < 0 {
		return Status{}, invalid("cert_id must be a certificate id, or 0 to turn panel HTTPS off")
	}
	if set.Port < 1 || set.Port > 65535 {
		return Status{}, invalid("port must be between 1 and 65535")
	}
	if set.CertID != 0 {
		if _, err := s.keyPair(ctx, s.cfg.Store, set.CertID); err != nil {
			return Status{}, err
		}
		if err := s.checkPort(ctx, set.Port); err != nil {
			return Status{}, err
		}
	}
	err := s.cfg.Tx.InTx(ctx, func(st Store) error {
		if err := st.SetCertID(ctx, set.CertID); err != nil {
			return err
		}
		return st.SetPort(ctx, set.Port)
	})
	if err != nil {
		return Status{}, err
	}
	return s.Get(ctx)
}

// checkPort 确认 HTTPS 能在 port 上监听。正在这个端口上提供 HTTPS 的就是面板自己，不必再试。
//
// ponytail: 只在保存时检查。保存之后、重启之前有入站占了这个端口（入站的保留端口在启动时定下），
// 重启后 HTTPS 起不来，原因显示在设置页，面板仍可经 HTTP 访问。
func (s *Service) checkPort(ctx context.Context, port int) error {
	taken, err := s.cfg.Taken(ctx)
	if err != nil {
		return err
	}
	if slices.Contains(taken, port) {
		return invalid("port %d is already used by the panel or an inbound", port)
	}
	s.mu.Lock()
	active := s.active
	s.mu.Unlock()
	if listening, _ := s.srv.status(); listening && active.Port == port {
		return nil
	}
	ln, err := s.cfg.Listen(port)
	if err != nil {
		return &ConflictError{Msg: fmt.Sprintf("cannot listen on port %d: %v", port, err)}
	}
	return ln.Close()
}

// keyPair 查出证书 id 并读出它的文件。与入站绑定证书同一套规则：只许用已签发、文件可读的证书。
func (s *Service) keyPair(ctx context.Context, st Store, id int64) (*keyPair, error) {
	c, ok, err := st.Cert(ctx, id)
	switch {
	case err != nil:
		return nil, fmt.Errorf("look up certificate: %w", err)
	case !ok:
		return nil, invalid("certificate %d does not exist", id)
	case !c.Issued:
		return nil, invalid("the certificate for %s has not been issued yet; pick it once it is issued", c.Domain)
	}
	k, err := loadKeyPair(c.CertFile, c.KeyFile, s.cfg.Log)
	if err != nil {
		return nil, invalid("the certificate files for %s are not usable: %v", c.Domain, err)
	}
	return k, nil
}
