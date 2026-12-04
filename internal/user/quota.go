package user

import "time"

// Suspension 是用户被自动暂停的原因，存在 users.suspended。它不同于管理员的启用开关：
// 条件消失（重置日到了、配额调高、续期）时自动恢复，管理员停用的用户则不会。
type Suspension string

const (
	NotSuspended     Suspension = ""
	SuspendedQuota   Suspension = "quota"
	SuspendedExpired Suspension = "expired"
)

// State 是给人看的用户状态，随时间与流量变化，由 Evaluate 算出，不存库。
type State string

const (
	StateActive    State = "active"
	StateExpiring  State = "expiring"  // 即将到期，仍可用
	StateExhausted State = "exhausted" // 本周期流量用尽
	StateExpired   State = "expired"
	StateDisabled  State = "disabled" // 管理员停用
)

// ExpiringSoon 是"即将到期"标记提前的时间。
const ExpiringSoon = 72 * time.Hour

// Period 是一个用户当前周期的流量累计，由流量模块维护。
type Period struct {
	Used int64 // 上行 + 下行
	// Up、Down 是 Used 的两个分量（Used == Up + Down）：配额判定只要总量，订阅响应头要分开报。
	Up, Down int64
	// Since 是这份累计的起点：首次记录或最近一次重置的时刻。零值表示还没有任何记录。
	Since time.Time
}

// Verdict 是对一个用户在某一刻的判定。
type Verdict struct {
	Reset      bool       // 累计已跨过重置日，需要清零（Used 已按清零后算）
	Used       int64      // 本周期已用，重置之后的值
	Suspension Suspension // 应有的暂停原因
	State      State
}

// PeriodStart 返回不晚于 now 的最近一次流量重置时刻：loc 时区里重置日当天的 0 点。
// resetDay 为 0 表示不重置，返回零值。重置日大于当月天数时取当月最后一天，
// 所以 31 日重置在 4 月是 30 日、在平年的 2 月是 28 日。
func PeriodStart(resetDay int, now time.Time, loc *time.Location) time.Time {
	if resetDay == 0 {
		return time.Time{}
	}
	n := now.In(loc)
	t := resetMoment(n.Year(), n.Month(), resetDay, loc)
	if t.After(n) {
		// 本月的重置时刻还没到：周期从上个月的重置时刻起。time.Date 会把 0 月折算成上一年 12 月。
		t = resetMoment(n.Year(), n.Month()-1, resetDay, loc)
	}
	return t
}

func resetMoment(year int, month time.Month, day int, loc *time.Location) time.Time {
	last := time.Date(year, month+1, 0, 0, 0, 0, 0, loc).Day() // 第 0 天 = 上月最后一天
	return time.Date(year, month, min(day, last), 0, 0, 0, 0, loc)
}

// Evaluate 判定用户在 now 的状态，是一个纯函数：配额、到期与重置的全部规则都在这里。
//   - 到期：到了 ExpiresAt 这一刻就算（界面选的"某天"存成当天 23:59:59）。
//   - 超额：本周期已用 >= 配额（配额为 0 表示不限）。同时到期与超额时，原因记为到期。
//   - 重置：累计的起点早于最近一次重置时刻，累计按零算，并要求清零。
//
// 管理员停用的用户 State 是 disabled，但 Suspension 照常算：恢复启用时立刻是对的。
func Evaluate(u User, p Period, now time.Time, loc *time.Location) Verdict {
	v := Verdict{Used: p.Used}
	if !p.Since.IsZero() && p.Since.Before(PeriodStart(u.ResetDay, now, loc)) {
		v.Reset, v.Used = true, 0
	}
	expired := u.ExpiresAt != nil && !now.Before(*u.ExpiresAt)
	exhausted := u.QuotaBytes > 0 && v.Used >= u.QuotaBytes
	switch {
	case expired:
		v.Suspension = SuspendedExpired
	case exhausted:
		v.Suspension = SuspendedQuota
	}

	switch {
	case !u.Enabled:
		v.State = StateDisabled
	case expired:
		v.State = StateExpired
	case exhausted:
		v.State = StateExhausted
	case u.ExpiresAt != nil && u.ExpiresAt.Sub(now) <= ExpiringSoon:
		v.State = StateExpiring
	default:
		v.State = StateActive
	}
	return v
}
