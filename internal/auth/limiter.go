package auth

import (
	"net/netip"
	"sync"
	"time"
)

// LimiterConfig 配置登录限速。零值字段取默认值。
type LimiterConfig struct {
	MaxFailures int           // 连续失败多少次后封禁，默认 5
	Lockout     time.Duration // 封禁时长，同时也是"失败记录保留多久"，默认 15 分钟
	MaxEntries  int           // 最多同时跟踪多少个来源，默认 4096
	Now         func() time.Time
}

// Limiter 按来源 IP 限制登录尝试：连续失败 MaxFailures 次后封禁 Lockout 时长。
// 状态只在内存里，重启即清零；单管理员面板不需要持久化。
//
// ponytail: 固定封禁时长，不做指数退避；分布式爆破本来也绕得过按 IP 的限速，
// 需要更强的防护时再加退避或全局上限。
type Limiter struct {
	cfg LimiterConfig

	mu      sync.Mutex
	entries map[netip.Addr]*limiterEntry
}

type limiterEntry struct {
	failures     int
	last         time.Time // 最近一次尝试
	blockedUntil time.Time
}

func NewLimiter(cfg LimiterConfig) *Limiter {
	if cfg.MaxFailures <= 0 {
		cfg.MaxFailures = 5
	}
	if cfg.Lockout <= 0 {
		cfg.Lockout = 15 * time.Minute
	}
	if cfg.MaxEntries <= 0 {
		cfg.MaxEntries = 4096
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Limiter{cfg: cfg, entries: make(map[netip.Addr]*limiterEntry)}
}

// Allow 在校验密码之前调用。来源被封禁时返回剩余封禁时长；否则返回 0，并把这次尝试
// 先记为一次失败，成功后由 Reset 清除。先记后验是为了挡住并发爆破：若等校验完才记失败，
// 一批并行请求会在第一批哈希算完之前全部越过限制。
func (l *Limiter) Allow(ip netip.Addr) time.Duration {
	key, now := limiterKey(ip), l.cfg.Now()

	l.mu.Lock()
	defer l.mu.Unlock()

	e := l.entries[key]
	if e != nil {
		if now.Before(e.blockedUntil) {
			return e.blockedUntil.Sub(now)
		}
		if now.Sub(e.last) >= l.cfg.Lockout { // 封禁已过或失败记录已陈旧：重新计数
			delete(l.entries, key)
			e = nil
		}
	}
	if e == nil {
		l.makeRoom(now)
		e = &limiterEntry{}
		l.entries[key] = e
	}

	e.last = now
	if e.failures >= l.cfg.MaxFailures {
		e.blockedUntil = now.Add(l.cfg.Lockout)
		e.failures = 0
		return l.cfg.Lockout
	}
	e.failures++
	return 0
}

// Reset 在登录成功后清除该来源的失败记录。
func (l *Limiter) Reset(ip netip.Addr) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, limiterKey(ip))
}

// makeRoom 在表满时腾出一个位置：先清陈旧条目，仍满则挤掉最久没有活动的来源，
// 且优先挤掉未被封禁的——否则拥有大量来源地址（如一整段 IPv6）的攻击者可以用新来源
// 冲掉自己的封禁记录。调用方必须持有 l.mu。
//
// ponytail: 满表时每个新来源都要 O(n) 扫描一次（n ≤ MaxEntries，微秒级）；
// 需要更高吞吐时换成按时间有序的结构。
func (l *Limiter) makeRoom(now time.Time) {
	if len(l.entries) < l.cfg.MaxEntries {
		return
	}
	var victim, blockedVictim netip.Addr
	var victimAt, blockedVictimAt time.Time
	for k, e := range l.entries {
		blocked := now.Before(e.blockedUntil)
		if !blocked && now.Sub(e.last) >= l.cfg.Lockout {
			delete(l.entries, k)
			continue
		}
		if blocked {
			if blockedVictimAt.IsZero() || e.last.Before(blockedVictimAt) {
				blockedVictim, blockedVictimAt = k, e.last
			}
		} else if victimAt.IsZero() || e.last.Before(victimAt) {
			victim, victimAt = k, e.last
		}
	}
	if len(l.entries) < l.cfg.MaxEntries {
		return
	}
	if !victimAt.IsZero() {
		delete(l.entries, victim)
	} else {
		delete(l.entries, blockedVictim)
	}
}

func (l *Limiter) size() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.entries)
}

// limiterKey 把地址归一成限速的粒度：IPv4 按单个地址，IPv6 按 /64
// （一个终端通常拿到整个 /64，只按完整地址计数的话换个后缀就能绕过）。
func limiterKey(ip netip.Addr) netip.Addr {
	ip = ip.Unmap()
	if ip.Is6() {
		return netip.PrefixFrom(ip, 64).Masked().Addr()
	}
	return ip
}
