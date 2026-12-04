package auth

import (
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeClock 让限速测试不用 sleep：时间只在测试里手动推进。
type fakeClock struct{ t time.Time }

func newFakeClock() *fakeClock { return &fakeClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)} }

func (c *fakeClock) Now() time.Time          { return c.t }
func (c *fakeClock) Advance(d time.Duration) { c.t = c.t.Add(d) }

func newTestLimiter(c *fakeClock) *Limiter {
	return NewLimiter(LimiterConfig{MaxFailures: 3, Lockout: 10 * time.Minute, MaxEntries: 4, Now: c.Now})
}

var (
	ipA = netip.MustParseAddr("203.0.113.1")
	ipB = netip.MustParseAddr("203.0.113.2")
)

func TestLimiterLocksOutAfterMaxFailures(t *testing.T) {
	c := newFakeClock()
	l := newTestLimiter(c)

	// 前 3 次尝试都放行（失败也不封），第 4 次起封禁。
	for i := 1; i <= 3; i++ {
		if wait := l.Allow(ipA); wait != 0 {
			t.Fatalf("attempt %d: blocked for %v, want allowed", i, wait)
		}
	}
	if wait := l.Allow(ipA); wait != 10*time.Minute {
		t.Fatalf("attempt 4: wait = %v, want the full lockout", wait)
	}

	// 封禁期间剩余时间递减；其他来源不受影响。
	c.Advance(4 * time.Minute)
	if wait := l.Allow(ipA); wait != 6*time.Minute {
		t.Errorf("after 4m: wait = %v, want 6m", wait)
	}
	if wait := l.Allow(ipB); wait != 0 {
		t.Errorf("other IP: wait = %v, want allowed", wait)
	}
}

func TestLimiterLockoutExpires(t *testing.T) {
	c := newFakeClock()
	l := newTestLimiter(c)
	for i := 0; i < 4; i++ {
		l.Allow(ipA)
	}

	c.Advance(10*time.Minute - time.Second)
	if wait := l.Allow(ipA); wait == 0 {
		t.Fatal("allowed one second before the lockout ends")
	}
	c.Advance(time.Second)
	if wait := l.Allow(ipA); wait != 0 {
		t.Fatalf("still blocked for %v after the lockout ended", wait)
	}
	// 上面解封后的那次探测是新一轮的第 1 次；重新计数，所以第 2、3 次仍被放行。
	l.Allow(ipA)
	if wait := l.Allow(ipA); wait != 0 {
		t.Errorf("failures from before the lockout were not forgotten: wait = %v", wait)
	}
}

func TestLimiterResetOnSuccess(t *testing.T) {
	c := newFakeClock()
	l := newTestLimiter(c)

	l.Allow(ipA)
	l.Allow(ipA)
	l.Reset(ipA) // 第三次尝试成功
	for i := 1; i <= 3; i++ {
		if wait := l.Allow(ipA); wait != 0 {
			t.Fatalf("attempt %d after reset: blocked for %v", i, wait)
		}
	}
}

// 隔了足够久的零星失败不累计，否则一年里输错几次密码的人迟早被封。
func TestLimiterForgetsOldFailures(t *testing.T) {
	c := newFakeClock()
	l := newTestLimiter(c)

	l.Allow(ipA)
	l.Allow(ipA)
	c.Advance(10 * time.Minute)
	for i := 1; i <= 3; i++ {
		if wait := l.Allow(ipA); wait != 0 {
			t.Fatalf("attempt %d: blocked for %v, want old failures forgotten", i, wait)
		}
	}
}

func TestLimiterKeyNormalisation(t *testing.T) {
	tests := []struct {
		name     string
		a, b     string
		sameHost bool
	}{
		{"different IPv4", "203.0.113.1", "203.0.113.2", false},
		{"same IPv6 /64 is one source", "2001:db8:1:2::1", "2001:db8:1:2:ffff::9", true},
		{"different IPv6 /64", "2001:db8:1:2::1", "2001:db8:1:3::1", false},
		{"IPv4-mapped IPv6 equals IPv4", "::ffff:203.0.113.1", "203.0.113.1", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newFakeClock()
			l := newTestLimiter(c)
			a, b := netip.MustParseAddr(tt.a), netip.MustParseAddr(tt.b)
			for i := 0; i < 4; i++ { // 用掉 a 的全部机会并触发封禁
				l.Allow(a)
			}
			blocked := l.Allow(b) != 0
			if blocked != tt.sameHost {
				t.Errorf("b blocked = %v, want %v", blocked, tt.sameHost)
			}
		})
	}
}

func TestLimiterBoundedMemory(t *testing.T) {
	c := newFakeClock()
	l := newTestLimiter(c) // MaxEntries = 4

	// 先让 ipA 被封，再用大量新来源冲击。
	for i := 0; i < 4; i++ {
		l.Allow(ipA)
	}
	for i := 0; i < 50; i++ {
		c.Advance(time.Second)
		l.Allow(netip.AddrFrom4([4]byte{198, 51, 100, byte(i)}))
		if n := l.size(); n > 4 {
			t.Fatalf("after %d sources: %d entries, want at most 4", i+1, n)
		}
	}

	// 过期条目会被清掉而不是一直占着位置。
	c.Advance(time.Hour)
	l.Allow(ipB)
	if n := l.size(); n != 1 {
		t.Errorf("after everything expired: %d entries, want 1", n)
	}
}

func TestLimiterEvictsOldestWhenFull(t *testing.T) {
	c := newFakeClock()
	l := newTestLimiter(c)

	// 四个来源各记一次失败，ipA 最早。
	srcs := []netip.Addr{ipA, ipB, netip.MustParseAddr("203.0.113.3"), netip.MustParseAddr("203.0.113.4")}
	for _, ip := range srcs {
		c.Advance(time.Second)
		l.Allow(ip)
	}
	// 第五个来源进来，挤掉最早的 ipA。
	c.Advance(time.Second)
	l.Allow(netip.MustParseAddr("203.0.113.5"))
	if _, ok := l.entries[limiterKey(ipA)]; ok {
		t.Error("oldest entry survived eviction")
	}
	if _, ok := l.entries[limiterKey(ipB)]; !ok {
		t.Error("newer entry was evicted instead of the oldest")
	}
}

// 表被新来源塞满时，已被封禁的来源不能被先挤掉，否则封禁形同虚设。
func TestLimiterKeepsBlockedEntriesWhenFull(t *testing.T) {
	c := newFakeClock()
	l := newTestLimiter(c)
	for i := 0; i < 4; i++ {
		l.Allow(ipA) // 封禁 ipA，其 last 是所有条目里最早的
	}
	for i := 0; i < 20; i++ {
		c.Advance(time.Second)
		l.Allow(netip.AddrFrom4([4]byte{198, 51, 100, byte(i)}))
	}
	if wait := l.Allow(ipA); wait == 0 {
		t.Fatal("blocked entry was evicted by a flood of new sources")
	}
}

// 并行的一批猜测里，放行的数量也不能超过上限：这正是"先记后验"的意义。
func TestLimiterConcurrentBurst(t *testing.T) {
	l := newTestLimiter(newFakeClock()) // MaxFailures = 3

	const attempts = 100
	var allowed atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if l.Allow(ipA) == 0 {
				allowed.Add(1)
			}
		}()
	}
	wg.Wait()
	if got := allowed.Load(); got != 3 {
		t.Fatalf("%d of %d parallel attempts were allowed, want exactly 3", got, attempts)
	}
}
