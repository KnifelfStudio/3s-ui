package traffic

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/faillog"
)

// baseline 是上一次成功入账时各用户的累计值：下一次读取减去它就是增量。
type baseline struct {
	epoch int64
	seen  map[int64]Counter
	valid bool
}

// inc 是一个方向上的增量。累计值本该单调不减；变小说明计数被重置过（核心重启而 Epoch 没变，或数据源不可信），
// 此时从零重新计起，当前值全是新增的。
func inc(prev, cur int64) int64 {
	if cur < prev {
		return cur
	}
	return cur - prev
}

// diff 由上次的基线和这次的读数算出各用户的增量与新的基线。
//   - 第一次读（面板刚启动）：核心是面板的子进程，与面板同生共死，所以读到的全是新增。
//   - Epoch 变了：核心重启过，计数从零开始，当前值全是新增。
//   - Epoch 没变：当前值减去基线；基线里没有的用户（刚产生第一笔流量）整个算新增。
//
// 不返回增量为零的用户。它是纯函数，规则都在这里，由表驱动测试覆盖。
func diff(prev baseline, snap Snapshot) (deltas []Delta, next baseline) {
	sameRun := prev.valid && prev.epoch == snap.Epoch
	next = baseline{epoch: snap.Epoch, seen: make(map[int64]Counter, len(snap.Samples)), valid: true}
	if sameRun {
		// 这次没出现的用户保留基线：计数器在一次运行里不会消失，万一数据源漏报，
		// 之后再出现时不能把整个累计值当成新增（重复入账）。
		for id, c := range prev.seen {
			next.seen[id] = c
		}
	}
	for _, s := range snap.Samples {
		var d Counter
		if sameRun {
			before := prev.seen[s.UserID] // 没见过的用户是零值
			d = Counter{Up: inc(before.Up, s.Up), Down: inc(before.Down, s.Down)}
		} else {
			d = s.Counter
		}
		next.seen[s.UserID] = s.Counter
		if d != (Counter{}) {
			deltas = append(deltas, Delta{UserID: s.UserID, Counter: d})
		}
	}
	return deltas, next
}

// CollectorConfig 是 Collector 的依赖；Source 与 Store 必填，其余取默认。
type CollectorConfig struct {
	Source Source
	Store  Store
	Every  time.Duration  // 读取间隔，默认 10 秒
	Loc    *time.Location // "按天"的时区，默认本地时区
	Now    func() time.Time
	Log    *slog.Logger
}

// Collector 定时把核心的累计流量换算成增量并入账。
//
// ponytail: 增量只在读取时才知道，所以每次核心重启（改入站/用户、崩溃、升级）都会丢掉"上次读取到重启之间"的流量，
// 最多一个读取间隔。想不丢要在重启前先读一次，但那时 Apply 持有数据库写锁，入账会死锁；
// 等到流量精度比这几秒更重要时，再让 core 在停旧进程前、释放写锁之后通知这里补读一次。
type Collector struct {
	cfg  CollectorConfig
	base baseline
	// fails 让同一种失败不在每个周期重复刷屏，恢复时记一条。
	fails *faillog.Reporter
}

func NewCollector(cfg CollectorConfig) (*Collector, error) {
	if cfg.Source == nil || cfg.Store == nil {
		return nil, errors.New("traffic: Source and Store are required")
	}
	if cfg.Every <= 0 {
		cfg.Every = 10 * time.Second
	}
	if cfg.Loc == nil {
		cfg.Loc = time.Local
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Collector{cfg: cfg, fails: faillog.New(cfg.Log, "collect traffic", "traffic collection recovered")}, nil
}

// Tick 读取一次并入账。数据源暂时读不到（核心没运行、不支持统计）不是错误；入账失败则基线不前进，
// 累计值还在核心里，下一次读取会把这段增量连同新的一起补上。
func (c *Collector) Tick(ctx context.Context) error {
	if err := c.cfg.Source.Ready(ctx); err != nil {
		if errors.Is(err, ErrNotRunning) || errors.Is(err, ErrUnsupported) {
			return nil
		}
		return err
	}
	snap, err := c.cfg.Source.Snapshot(ctx)
	if err != nil {
		if errors.Is(err, ErrNotRunning) {
			return nil // 读的过程中核心被重启了
		}
		return err
	}
	deltas, next := diff(c.base, snap)
	if len(deltas) > 0 {
		now := c.cfg.Now()
		if err := c.cfg.Store.Record(ctx, now.In(c.cfg.Loc).Format(time.DateOnly), now, deltas); err != nil {
			return err
		}
	}
	c.base = next
	return nil
}

// Run 按间隔读取，直到 ctx 取消；取消时再读最后一次，留给调用方在停核心之前把尾巴入账。
func (c *Collector) Run(ctx context.Context) {
	t := time.NewTicker(c.cfg.Every)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			c.fails.Report(c.Tick(ctx))
		case <-ctx.Done():
			// 取消的 ctx 不能再用来读库，换一个带短超时的。
			last, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			c.fails.Report(c.Tick(last))
			return
		}
	}
}
