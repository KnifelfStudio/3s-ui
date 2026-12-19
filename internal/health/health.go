// Package health 是入站端口的健康检查（6.3）：后台定时确认每个启用的入站，sing-box 是不是真的在监听它的端口，
// 连续失败才告警。只做本机检查：外部能不能连上（防火墙、云厂商安全组、运营商封锁）要从别的机器上看，
// 不依赖第三方探测服务，所以由页面给出验证方法，不在这里猜。
//
// 判断"谁在监听"读核心进程自己的 socket 表（gopsutil），不去连接端口：向代理端口发一个空连接会让 sing-box
// 在日志里每 30 秒记一条握手失败。只有读不出 socket 表（权限）或核心没有持有这个端口时，才补一次拨号（TCP）
// 或试绑（UDP）去区分"没人监听"与"被别的程序占了"。
package health

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/faillog"
)

// State 是一个入站端口的检查结果。
type State string

const (
	StateOK           State = "ok"                // sing-box 在监听
	StateNotListening State = "not_listening"     // 核心在运行，但没有进程监听这个端口
	StateOccupied     State = "occupied_by_other" // 端口被别的程序占着，sing-box 没能监听
	StateUnknown      State = "unknown"           // 没能判断（读不出 socket 表、探测出错），不算失败也不算恢复
)

// bad 是算作"端口不可用"的状态，连续失败的计数只看它们。
func (s State) bad() bool { return s == StateNotListening || s == StateOccupied }

// Target 是要检查的一个入站。Network 是 tcp 或 udp：QUIC 协议（Hysteria2、TUIC）只监听 UDP，其余只检查 TCP。
type Target struct {
	ID       int64
	Name     string
	Protocol string
	Port     int
	Network  string
	// Host 是入站绑定的 IP；空表示 ::（所有地址），探测时试本机回环。
	Host string
}

// Result 是一个入站的检查结果。Detail 是给人看的原因，ok 时为空。
type Result struct {
	Target
	State  State
	Detail string
}

// 此刻没有检查结果的原因（Report.Reason）。
const (
	ReasonPending      = "pending"       // 面板刚启动，还没检查过
	ReasonNotInstalled = "not_installed" // 没装核心
	ReasonNotRunning   = "not_running"   // 核心停了或崩溃了：它自己有告警，这里不重复
	ReasonStarting     = "starting"      // 核心刚（重）启动，给它一点时间绑定端口
)

// Report 是最近一次检查。Available 为 false 时 Results 为空，Reason 说明原因（上面的常量）。
type Report struct {
	Available bool
	Reason    string
	CheckedAt time.Time // 零值：还没检查过
	Results   []Result
}

// CoreState 是核心进程的状态，由 app 从 core.Status 换来（health 不依赖 core）。
type CoreState string

const (
	CoreNotInstalled CoreState = "not_installed"
	CoreStopped      CoreState = "stopped" // 含失败
	CoreStarting     CoreState = "starting"
	CoreRunning      CoreState = "running"
)

// CoreInfo 是检查需要知道的核心状态：只有运行了一段时间的核心才值得检查。
type CoreInfo struct {
	State  CoreState
	PID    int
	Uptime time.Duration
}

// Socket 是核心进程持有的一个监听 socket。
type Socket struct {
	Network string // tcp / udp
	Port    int
}

// Net 是对本机网络的探测，生产实现见 HostNet，测试用假的或真实的回环监听。
type Net interface {
	// Owned 返回 pid 这个进程持有的监听 socket。读不出来（权限、平台不支持）时返回错误。
	Owned(ctx context.Context, pid int) ([]Socket, error)
	// Taken 判断某个端口此刻有没有被任何进程占着：TCP 拨本机，UDP 试着绑定。只在 Owned 不能确认时才会调用。
	// host 是入站绑定的 IP，空或未指定地址（0.0.0.0、::）表示所有地址。
	Taken(ctx context.Context, network, host string, port int) (bool, error)
}

// Change 是一个入站的告警或恢复：连续失败够了才有 Alert，之后第一次恢复才有 Recovered。
type Change struct {
	Result
	Recovered bool
	Failures  int // 告警时是连续失败的次数
}

// 默认值。检查间隔与连续次数合起来约 1.5 分钟才告警：核心被重启、配置被改都会有几秒的空窗。
const (
	DefaultEvery     = 30 * time.Second
	DefaultGrace     = 15 * time.Second // 核心运行不足这么久不检查
	DefaultFailures  = 3
	DefaultMinManual = 5 * time.Second // 手动重查的最小间隔
)

// Config 是 Service 的依赖。
type Config struct {
	// Targets 返回此刻应当在监听的入站（启用的、会写进配置的）。
	Targets func(ctx context.Context) ([]Target, error)
	// Core 返回核心的当前状态。
	Core func(ctx context.Context) CoreInfo
	Net  Net
	// OnChange 在告警与恢复时被调用（检查协程里同步调用，不能阻塞）。nil 表示不通知。
	OnChange func(Change)

	Every, Grace, MinManual time.Duration // 缺省见上
	Failures                int
	Now                     func() time.Time
	Log                     *slog.Logger
}

// TooSoonError 表示手动重查太频繁。
type TooSoonError struct{ RetryAfter time.Duration }

func (e *TooSoonError) Error() string {
	return fmt.Sprintf("health: checked a moment ago, retry in %s", e.RetryAfter.Round(time.Second))
}

// Service 后台定时检查并缓存最新结果，API 只读缓存（同 sysinfo.Sampler）。
type Service struct {
	cfg Config

	// 一次检查（定时或手动）整个串行，保护下面这些只在检查里访问的状态。
	chk        sync.Mutex
	trk        *tracker
	fails      *faillog.Reporter // 读不出核心的 socket 表：同一种失败只记一次
	lastManual time.Time

	mu  sync.RWMutex
	rep Report
}

func New(cfg Config) (*Service, error) {
	if cfg.Targets == nil || cfg.Core == nil || cfg.Net == nil {
		return nil, errors.New("health: Targets, Core and Net are required")
	}
	if cfg.Every <= 0 {
		cfg.Every = DefaultEvery
	}
	if cfg.Grace <= 0 {
		cfg.Grace = DefaultGrace
	}
	if cfg.MinManual <= 0 {
		cfg.MinManual = DefaultMinManual
	}
	if cfg.Failures <= 0 {
		cfg.Failures = DefaultFailures
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Service{
		cfg:   cfg,
		trk:   newTracker(cfg.Failures),
		fails: faillog.New(cfg.Log, "read the sing-box sockets for the port health check; falling back to probing", "reading the sing-box sockets works again"),
		rep:   Report{Reason: ReasonPending, Results: []Result{}},
	}, nil
}

// Report 返回缓存的最新结果。
func (s *Service) Report() Report {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.rep
}

// Run 立即检查一次，之后按间隔检查，直到 ctx 取消。
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(s.cfg.Every)
	defer t.Stop()
	for {
		s.check(ctx, true)
		select {
		case <-t.C:
		case <-ctx.Done():
			return
		}
	}
}

// Refresh 立即重查一次并返回结果，限频。它只更新页面看到的结果，不计入连续失败：
// 否则有人在核心重启时连点几下，就能把"连续 3 次"凑齐、发出一条假告警。
func (s *Service) Refresh(ctx context.Context) (Report, error) {
	s.chk.Lock()
	defer s.chk.Unlock()
	now := s.cfg.Now()
	if wait := s.cfg.MinManual - now.Sub(s.lastManual); wait > 0 {
		return Report{}, &TooSoonError{RetryAfter: wait}
	}
	s.lastManual = now
	s.checkLocked(ctx, false)
	return s.Report(), nil
}

func (s *Service) check(ctx context.Context, count bool) {
	s.chk.Lock()
	defer s.chk.Unlock()
	s.checkLocked(ctx, count)
}

// reasonFor 是核心此刻不适合检查的原因，适合则为空。
func reasonFor(c CoreInfo, grace time.Duration) string {
	switch {
	case c.State == CoreNotInstalled:
		return ReasonNotInstalled
	case c.State == CoreStarting || (c.State == CoreRunning && c.Uptime < grace):
		return ReasonStarting
	case c.State != CoreRunning || c.PID <= 0:
		return ReasonNotRunning
	}
	return ""
}

func (s *Service) checkLocked(ctx context.Context, count bool) {
	now := s.cfg.Now()
	core := s.cfg.Core(ctx)
	if reason := reasonFor(core, s.cfg.Grace); reason != "" {
		// 没有检查就没有结论：连续失败的计数重新数（核心重启前后的失败不能连在一起），已发出的告警保留，
		// 等核心回来、端口确实好了才发恢复。
		if count {
			s.trk.pause()
		}
		s.store(Report{Reason: reason, CheckedAt: now, Results: []Result{}})
		return
	}
	targets, err := s.cfg.Targets(ctx)
	if err != nil {
		if ctx.Err() == nil {
			s.cfg.Log.Warn("list the inbounds for the port health check", "err", err)
		}
		return // 保留上一次的结果
	}
	owned, ownedErr := s.cfg.Net.Owned(ctx, core.PID)
	if ctx.Err() == nil {
		s.fails.Report(ownedErr)
	}
	results := make([]Result, 0, len(targets))
	ids := make([]int64, 0, len(targets))
	for _, t := range targets {
		st, detail := s.judge(ctx, t, owned, ownedErr == nil)
		results = append(results, Result{Target: t, State: st, Detail: detail})
		ids = append(ids, t.ID)
	}
	if ctx.Err() != nil { // 关闭时被打断的探测不是结论
		return
	}
	if count {
		s.trk.retain(ids)
		for _, r := range results {
			alert, recovered := s.trk.step(r.ID, r.State)
			if (alert || recovered) && s.cfg.OnChange != nil {
				s.cfg.OnChange(Change{Result: r, Recovered: recovered, Failures: s.trk.failures(r.ID)})
			}
		}
	}
	s.store(Report{Available: true, CheckedAt: now, Results: results})
}

func (s *Service) store(r Report) {
	s.mu.Lock()
	s.rep = r
	s.mu.Unlock()
}

// judge 观察一个入站并交给 decide。核心持有这个端口就不必再探测。
func (s *Service) judge(ctx context.Context, t Target, owned []Socket, ownerKnown bool) (State, string) {
	o := observation{Target: t, OwnerKnown: ownerKnown}
	for _, sk := range owned {
		if sk.Network == t.Network && sk.Port == t.Port {
			o.Owned = true
		}
	}
	if !o.Owned {
		o.Taken, o.TakenErr = s.cfg.Net.Taken(ctx, t.Network, t.Host, t.Port)
	}
	return decide(o)
}

// observation 是对一个入站的全部观察；decide 是纯函数，规则都在这里，由表驱动测试覆盖。
type observation struct {
	Target
	OwnerKnown bool // 读到了核心进程的 socket 表
	Owned      bool // 其中有这个端口
	Taken      bool // 端口被某个进程占着（只在 !Owned 时探测）
	TakenErr   error
}

func decide(o observation) (State, string) {
	proto := strings.ToUpper(o.Network)
	switch {
	case o.Owned:
		return StateOK, ""
	case o.TakenErr != nil:
		return StateUnknown, fmt.Sprintf("探测 %s 端口 %d 失败：%v", proto, o.Port, o.TakenErr)
	case !o.Taken:
		return StateNotListening, fmt.Sprintf("sing-box 在运行，但没有进程监听 %s 端口 %d。常见原因：入站引用的证书还没签发或文件读不到（核心会略去这个入站），详见日志页。", proto, o.Port)
	case o.OwnerKnown:
		return StateOccupied, fmt.Sprintf("%s 端口 %d 被别的程序占着，sing-box 没能监听。用 ss -lnp 或 lsof -i 找出是谁，停掉它或换一个入站端口。", proto, o.Port)
	default:
		return StateUnknown, fmt.Sprintf("%s 端口 %d 有程序在监听，但读不出它是不是 sing-box（面板没有权限查看核心的 socket）。", proto, o.Port)
	}
}
