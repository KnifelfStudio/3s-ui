package user

import (
	"context"
	"log/slog"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/faillog"
)

// UsageStore 是用户当前周期的流量累计：配额判定读它，重置日清零它。数据归流量模块所有，
// 由 store.Usage 实现；user 只通过这个接口读与清零，不认识流量是怎么采集的。
type UsageStore interface {
	Periods(ctx context.Context) (map[int64]Period, error) // 用户 id → 累计；没有记录的用户不在其中
	Reset(ctx context.Context, userIDs []int64, at time.Time) error
}

// plan 是一次判定要做的改动。判定（plan）与执行（write）分开：先用只读查询看有没有事，没事就不拿写锁。
type plan struct {
	resets      []int64
	suspensions []suspension
}

type suspension struct {
	userID   int64
	name     string
	from, to Suspension
}

// SuspensionChange 是配额判定（Enforce）自动改变的一个用户的暂停状态，供告警：To 为 NotSuspended 表示恢复。
type SuspensionChange struct {
	UserID   int64
	Name     string
	From, To Suspension
}

func (p plan) empty() bool { return len(p.resets) == 0 && len(p.suspensions) == 0 }

func (s *Service) plan(ctx context.Context, users Store, usage UsageStore, now time.Time) (plan, error) {
	all, err := users.List(ctx)
	if err != nil {
		return plan{}, err
	}
	periods, err := usage.Periods(ctx)
	if err != nil {
		return plan{}, err
	}
	var p plan
	for _, u := range all {
		v := Evaluate(u, periods[u.ID], now, s.cfg.Loc)
		if v.Reset {
			p.resets = append(p.resets, u.ID)
		}
		if v.Suspension != u.Suspended {
			p.suspensions = append(p.suspensions, suspension{u.ID, u.Name, u.Suspended, v.Suspension})
		}
	}
	return p, nil
}

// reset 清零跨过重置日的周期。它只动流量累计，不改变 sing-box 配置。
func (p plan) reset(ctx context.Context, usage UsageStore, at time.Time) error {
	if len(p.resets) == 0 {
		return nil
	}
	return usage.Reset(ctx, p.resets, at)
}

// suspend 写入暂停状态的变化，返回有没有变化（只有它会改变 sing-box 配置）。
func (p plan) suspend(ctx context.Context, users Store) (changed bool, err error) {
	for _, sp := range p.suspensions {
		if err := users.SetSuspended(ctx, sp.userID, sp.to); err != nil {
			return false, err
		}
	}
	return len(p.suspensions) > 0, nil
}

// settle 在事务里重新判定并写入所有用户的重置与暂停状态，返回暂停状态是否有变化。
// 写用户的操作（创建、编辑）也走它：改了配额或到期日，暂停状态在同一个事务里就对了，不用等下一轮定时判定。
func (s *Service) settle(ctx context.Context, tx Tx, now time.Time) (suspensionsChanged bool, err error) {
	p, err := s.plan(ctx, tx.Users, tx.Usage, now)
	if err != nil {
		return false, err
	}
	if err := p.reset(ctx, tx.Usage, now); err != nil {
		return false, err
	}
	return p.suspend(ctx, tx.Users)
}

// Enforce 按当前时间与流量做一轮判定：跨过重置日的周期清零，超额或到期的用户暂停，不再满足条件的恢复。
// 暂停状态的变化在一个事务里提交，且只 Apply 一次（核心只重启一次）。没有变化时只做只读查询。
//
// 重置单独先提交：它不改配置，不该因为 Apply 失败（核心拒绝、起不来）而一起回滚，
// 否则核心出问题期间，该清零的周期会一直清不掉。暂停状态则必须与配置一起成败（数据库与运行中的配置不能分叉），
// 失败就整体回滚、下一轮重试。
//
// ponytail: 核心持续异常时每一轮都会重试一次 Apply（失败的重启会恢复旧配置）。想避免可以在 RunEnforcement 里对失败做退避。
func (s *Service) Enforce(ctx context.Context) error {
	now := s.cfg.Now()
	p, err := s.plan(ctx, s.cfg.Store, s.cfg.Usage, now)
	if err != nil || p.empty() {
		return err
	}
	if len(p.resets) > 0 {
		err := s.cfg.Tx.InTx(ctx, func(tx Tx, _ func(context.Context) error) error {
			// 事务外看到有事，进事务后重算：期间用户可能被改过，以事务里读到的为准。
			p, err := s.plan(ctx, tx.Users, tx.Usage, now)
			if err != nil {
				return err
			}
			return p.reset(ctx, tx.Usage, now)
		})
		if err != nil {
			return err
		}
	}
	var changes []suspension
	err = s.cfg.Tx.InTx(ctx, func(tx Tx, apply func(context.Context) error) error {
		p, err := s.plan(ctx, tx.Users, tx.Usage, now)
		if err != nil {
			return err
		}
		changed, err := p.suspend(ctx, tx.Users)
		if err != nil || !changed {
			return err
		}
		changes = p.suspensions
		return apply(ctx)
	})
	// 只报已经提交（配置也已生效）的变化；回滚的那一轮下一轮会重算、再报。
	if err == nil && len(changes) > 0 && s.cfg.OnSuspend != nil {
		out := make([]SuspensionChange, len(changes))
		for i, c := range changes {
			out[i] = SuspensionChange{UserID: c.userID, Name: c.name, From: c.from, To: c.to}
		}
		s.cfg.OnSuspend(out)
	}
	return err
}

// RunEnforcement 每隔 every 判定一次，直到 ctx 取消。
//
// ponytail: 定时轮询，超额最多晚 every 加上流量采集间隔才生效（核心不会替我们在超额时断开）。
// 想更及时可以让采集器入账之后直接触发一次 Enforce，目前不值得多一条依赖。
func (s *Service) RunEnforcement(ctx context.Context, every time.Duration, log *slog.Logger) {
	t := time.NewTicker(every)
	defer t.Stop()
	fails := faillog.New(log, "enforce quotas", "quota enforcement recovered") // 同一种失败不在每一轮重复刷屏
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		// 关闭时被取消的那一轮不是故障，不记日志。
		if err := s.Enforce(ctx); ctx.Err() == nil {
			fails.Report(err)
		}
	}
}
