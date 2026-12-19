// Package sysinfo 采集服务器状态：CPU、内存、磁盘、网络、运行时间。
// 后台定时读一次原始读数，由相邻两次读数算出 CPU 占用与网络速率，缓存最新一份给 API；
// 请求不触发采样，所以多个页面同时刷新也不会缩短采样窗口。
package sysinfo

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/faillog"
)

var (
	// ErrNotReady 表示还没有两次读数可供相减（面板刚启动）。
	ErrNotReady = errors.New("sysinfo: no sample yet")
	// ErrUnavailable 表示最近一次读取失败。原因只在日志里（Sampler 已记过一次），API 不再逐个请求重复记录。
	ErrUnavailable = errors.New("sysinfo: host metrics unavailable")
)

// Metric 是一类指标。某一类读不出来只影响它自己（见 Reading.Failed），其余照常显示。
type Metric string

const (
	MetricCPU     Metric = "cpu"
	MetricMemory  Metric = "memory"
	MetricDisk    Metric = "disk"
	MetricNetwork Metric = "network"
	MetricUptime  Metric = "uptime"
)

// metrics 是全部指标，固定顺序：日志与 API 里的列表因此稳定。
var metrics = [...]Metric{MetricCPU, MetricMemory, MetricDisk, MetricNetwork, MetricUptime}

// NetCounter 是一块网卡的累计收发字节。
type NetCounter struct{ Rx, Tx uint64 }

// Reading 是一次原始读数：累计计数器（相减才有意义）与瞬时值。
type Reading struct {
	CPUBusy, CPUTotal   float64 // 累计 CPU 时间（秒）：忙碌的与全部的
	MemUsed, MemTotal   uint64
	DiskUsed, DiskTotal uint64
	// Net 是算作"服务器网络流量"的各网卡的累计字节，按网卡分开放：速率要逐块网卡相减再求和，
	// 先求和再相减的话，网卡增减会让总数跳变（见 compute）。
	Net    map[string]NetCounter
	Uptime time.Duration
	// Failed 是这次没读出来的指标及原因，对应的字段无效。全部指标都失败时 Source 直接返回错误，不会走到这里。
	Failed map[Metric]error
}

// failures 把没读出来的指标连同原因拼成一个错误（按 metrics 的顺序，同样的失败得到同样的文字），没有失败则为 nil。
func (r Reading) failures() error {
	var errs []error
	for _, m := range metrics {
		if err := r.Failed[m]; err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", m, err))
		}
	}
	if errs == nil {
		return nil
	}
	return errors.Join(errs...)
}

// Source 是读数的来源，生产环境见 HostSource，测试用假的。
type Source interface {
	Read(ctx context.Context) (Reading, error)
}

// Usage 是已用与总量。
type Usage struct{ Used, Total uint64 }

// Snapshot 是最近一次采样算出的状态。
type Snapshot struct {
	CPUPercent       float64 // 0–100，相邻两次采样之间
	Memory, Disk     Usage
	RxRate, TxRate   uint64 // 字节/秒，相邻两次采样之间
	RxTotal, TxTotal uint64 // 当前各网卡的累计字节（网卡随开机创建，所以约等于开机以来）
	Uptime           time.Duration
	// Unavailable 是这次读不出来的指标，对应的数字是零值、不能当真；全部可读时为 nil。
	// CPU 与网络要相邻两次读数相减，所以其中任何一次读不出来都算不可用。
	Unavailable []Metric
}

// compute 由相邻两次读数算出快照。纯函数，规则都在这里，由表驱动测试覆盖。
// 网络速率逐块网卡相减再求和：只在两次读数里都出现的网卡才有增量。累计值本该单调不减，
// 变小（网卡被重建、计数器回绕）就把这块网卡这一轮按零处理，宁可少报一个周期也不报出夸张的峰值；
// 网卡消失或新出现只影响它自己，不会拖偏其他网卡的速率。
func compute(prev, cur Reading, dt time.Duration) Snapshot {
	var s Snapshot
	for _, m := range metrics {
		// CPU 与网络是增量，两次读数都要有；其余只看这一次。
		bad := cur.Failed[m] != nil || (prev.Failed[m] != nil && (m == MetricCPU || m == MetricNetwork))
		if bad {
			s.Unavailable = append(s.Unavailable, m)
			continue
		}
		switch m {
		case MetricCPU:
			s.CPUPercent = cpuPercent(prev, cur)
		case MetricMemory:
			s.Memory = Usage{cur.MemUsed, cur.MemTotal}
		case MetricDisk:
			s.Disk = Usage{cur.DiskUsed, cur.DiskTotal}
		case MetricUptime:
			s.Uptime = cur.Uptime
		case MetricNetwork:
			for name, c := range cur.Net {
				s.RxTotal += c.Rx
				s.TxTotal += c.Tx
				if p, ok := prev.Net[name]; ok {
					s.RxRate += rate(p.Rx, c.Rx, dt)
					s.TxRate += rate(p.Tx, c.Tx, dt)
				}
			}
		}
	}
	return s
}

func cpuPercent(prev, cur Reading) float64 {
	total := cur.CPUTotal - prev.CPUTotal
	busy := cur.CPUBusy - prev.CPUBusy
	if total <= 0 || busy <= 0 {
		return 0
	}
	return min(100, busy/total*100)
}

func rate(prev, cur uint64, dt time.Duration) uint64 {
	if cur < prev || dt <= 0 {
		return 0
	}
	return uint64(float64(cur-prev) / dt.Seconds())
}

// SamplerConfig 是 Sampler 的依赖；Source 必填，其余取默认。
type SamplerConfig struct {
	Source Source
	Every  time.Duration // 采样间隔，默认 2 秒
	Now    func() time.Time
	Log    *slog.Logger
}

// Sampler 定时采样并缓存最新快照。
type Sampler struct {
	cfg SamplerConfig

	// 只被采样循环（Run 或测试里的 Tick）访问，不需要锁。
	prev    Reading
	prevAt  time.Time
	hasPrev bool
	fails   *faillog.Reporter // 同一种失败不在每个周期刷屏

	mu   sync.RWMutex
	snap Snapshot
	ok   bool
	err  error
}

func NewSampler(cfg SamplerConfig) (*Sampler, error) {
	if cfg.Source == nil {
		return nil, errors.New("sysinfo: Source is required")
	}
	if cfg.Every <= 0 {
		cfg.Every = 2 * time.Second
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Sampler{cfg: cfg, fails: faillog.New(cfg.Log, "read host metrics", "host metrics recovered")}, nil
}

// Tick 采样一次。全部读不出来时记下原因，Snapshot 随之返回 ErrUnavailable，而不是继续给出越来越旧的数字；
// 只有部分指标读不出来时快照照常更新（那几项标为不可用），返回的错误只用来记日志。
func (s *Sampler) Tick(ctx context.Context) error {
	cur, err := s.cfg.Source.Read(ctx)
	if err != nil {
		s.mu.Lock()
		s.err = err
		s.mu.Unlock()
		return err
	}
	now := s.cfg.Now()
	s.mu.Lock()
	s.err = nil
	if s.hasPrev {
		s.snap, s.ok = compute(s.prev, cur, now.Sub(s.prevAt)), true
	}
	s.mu.Unlock()
	s.prev, s.prevAt, s.hasPrev = cur, now, true
	return cur.failures()
}

// Snapshot 返回缓存的最新快照；还没有时是 ErrNotReady。
func (s *Sampler) Snapshot() (Snapshot, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	switch {
	case s.err != nil:
		return Snapshot{}, fmt.Errorf("%w: %w", ErrUnavailable, s.err)
	case !s.ok:
		return Snapshot{}, ErrNotReady
	}
	return s.snap, nil
}

// Run 立即采样一次，之后按间隔采样，直到 ctx 取消。
func (s *Sampler) Run(ctx context.Context) {
	t := time.NewTicker(s.cfg.Every)
	defer t.Stop()
	for {
		// 关闭时被取消的读取不是故障，不记日志。
		if err := s.Tick(ctx); ctx.Err() == nil {
			s.fails.Report(err)
		}
		select {
		case <-t.C:
		case <-ctx.Done():
			return
		}
	}
}
