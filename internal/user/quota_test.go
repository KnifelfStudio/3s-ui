package user_test

import (
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/user"
)

func at(t *testing.T, loc *time.Location, s string) time.Time {
	t.Helper()
	v, err := time.ParseInLocation("2006-01-02 15:04:05", s, loc)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestPeriodStart(t *testing.T) {
	utc := time.UTC
	cst := time.FixedZone("UTC+8", 8*3600)
	la, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Skipf("no tzdata: %v", err)
	}
	tests := []struct {
		name     string
		resetDay int
		now      time.Time
		loc      *time.Location
		want     string // 在 loc 里的 "2006-01-02 15:04:05"；空串表示零值
	}{
		{"never resets", 0, at(t, utc, "2026-11-20 10:00:00"), utc, ""},
		{"later in the month than the reset day", 15, at(t, utc, "2026-11-20 10:00:00"), utc, "2026-11-15 00:00:00"},
		{"before the reset day: the previous month's", 15, at(t, utc, "2026-11-10 10:00:00"), utc, "2026-10-15 00:00:00"},
		{"exactly at the boundary counts as the new period", 15, at(t, utc, "2026-11-15 00:00:00"), utc, "2026-11-15 00:00:00"},
		{"one second before the boundary", 15, at(t, utc, "2026-11-14 23:59:59"), utc, "2026-10-15 00:00:00"},
		{"reset day 1 on the 1st", 1, at(t, utc, "2026-11-01 00:00:01"), utc, "2026-11-01 00:00:00"},
		{"year rollover", 15, at(t, utc, "2026-01-10 00:00:00"), utc, "2025-12-15 00:00:00"},
		// 月末：重置日大于当月天数时取当月最后一天。
		{"31st in a 30-day month, on its last day", 31, at(t, utc, "2026-04-30 12:00:00"), utc, "2026-04-30 00:00:00"},
		{"31st in a 30-day month, the day before", 31, at(t, utc, "2026-04-29 12:00:00"), utc, "2026-03-31 00:00:00"},
		{"31st in a non-leap February", 31, at(t, utc, "2026-03-05 12:00:00"), utc, "2026-02-28 00:00:00"},
		{"30th in a leap February", 30, at(t, utc, "2028-03-05 12:00:00"), utc, "2028-02-29 00:00:00"},
		{"29th in a non-leap February clamps to the 28th", 29, at(t, utc, "2026-02-28 00:00:00"), utc, "2026-02-28 00:00:00"},
		{"29th in a non-leap February, the day before", 29, at(t, utc, "2026-02-27 23:00:00"), utc, "2026-01-29 00:00:00"},
		{"the month after a short month still uses the full day", 31, at(t, utc, "2026-05-31 08:00:00"), utc, "2026-05-31 00:00:00"},
		{"31st in December rolls back from January", 31, at(t, utc, "2026-01-15 00:00:00"), utc, "2025-12-31 00:00:00"},
		// 时区：同一时刻在不同时区可能跨过边界。
		{"in UTC+8 the boundary has passed", 15, at(t, utc, "2026-11-14 17:00:00"), cst, "2026-11-15 00:00:00"},
		{"in UTC it has not", 15, at(t, utc, "2026-11-14 17:00:00"), utc, "2026-10-15 00:00:00"},
		{"Los Angeles, before local midnight", 15, at(t, utc, "2026-11-15 07:00:00"), la, "2026-10-15 00:00:00"},
		{"Los Angeles, after local midnight", 15, at(t, utc, "2026-11-15 08:00:01"), la, "2026-11-15 00:00:00"},
		{"across the DST change (PDT -> PST on 2026-11-01)", 1, at(t, la, "2026-11-01 12:00:00"), la, "2026-11-01 00:00:00"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := user.PeriodStart(tt.resetDay, tt.now, tt.loc)
			if tt.want == "" {
				if !got.IsZero() {
					t.Errorf("got %v, want the zero time", got)
				}
				return
			}
			if want := at(t, tt.loc, tt.want); !got.Equal(want) {
				t.Errorf("got %v, want %v", got.In(tt.loc), want)
			}
		})
	}
}

func TestEvaluate(t *testing.T) {
	utc := time.UTC
	now := at(t, utc, "2026-11-20 12:00:00")
	exp := func(s string) *time.Time { v := at(t, utc, s); return &v }
	const gb = int64(1 << 30)

	tests := []struct {
		name string
		u    user.User
		p    user.Period
		want user.Verdict
	}{
		{"unlimited and never expires",
			user.User{Enabled: true}, user.Period{Used: 99 * gb, Since: at(t, utc, "2026-11-01 00:00:00")},
			user.Verdict{Used: 99 * gb, State: user.StateActive}},
		{"under quota",
			user.User{Enabled: true, QuotaBytes: 5 * gb}, user.Period{Used: 4 * gb},
			user.Verdict{Used: 4 * gb, State: user.StateActive}},
		{"exactly at quota is exhausted",
			user.User{Enabled: true, QuotaBytes: 5 * gb}, user.Period{Used: 5 * gb},
			user.Verdict{Used: 5 * gb, Suspension: user.SuspendedQuota, State: user.StateExhausted}},
		{"over quota",
			user.User{Enabled: true, QuotaBytes: 5 * gb}, user.Period{Used: 6 * gb},
			user.Verdict{Used: 6 * gb, Suspension: user.SuspendedQuota, State: user.StateExhausted}},
		{"expired",
			user.User{Enabled: true, ExpiresAt: exp("2026-11-19 23:59:59")}, user.Period{},
			user.Verdict{Suspension: user.SuspendedExpired, State: user.StateExpired}},
		{"expires exactly now",
			user.User{Enabled: true, ExpiresAt: &now}, user.Period{},
			user.Verdict{Suspension: user.SuspendedExpired, State: user.StateExpired}},
		{"one second before expiry is still expiring, not expired",
			user.User{Enabled: true, ExpiresAt: exp("2026-11-20 12:00:01")}, user.Period{},
			user.Verdict{State: user.StateExpiring}},
		{"expiring within the window",
			user.User{Enabled: true, ExpiresAt: exp("2026-11-23 12:00:00")}, user.Period{},
			user.Verdict{State: user.StateExpiring}},
		{"just outside the window",
			user.User{Enabled: true, ExpiresAt: exp("2026-11-23 12:00:01")}, user.Period{},
			user.Verdict{State: user.StateActive}},
		{"expired wins over exhausted",
			user.User{Enabled: true, QuotaBytes: gb, ExpiresAt: exp("2026-11-01 00:00:00")}, user.Period{Used: 2 * gb},
			user.Verdict{Used: 2 * gb, Suspension: user.SuspendedExpired, State: user.StateExpired}},
		{"exhausted wins over expiring",
			user.User{Enabled: true, QuotaBytes: gb, ExpiresAt: exp("2026-11-21 00:00:00")}, user.Period{Used: 2 * gb},
			user.Verdict{Used: 2 * gb, Suspension: user.SuspendedQuota, State: user.StateExhausted}},
		{"disabled by the admin still gets its suspension computed",
			user.User{Enabled: false, QuotaBytes: gb}, user.Period{Used: 2 * gb},
			user.Verdict{Used: 2 * gb, Suspension: user.SuspendedQuota, State: user.StateDisabled}},
		// 重置：累计的起点早于最近一次重置时刻就清零，超额随之解除。
		{"period crossed the reset day: usage is cleared and the quota suspension lifts",
			user.User{Enabled: true, QuotaBytes: gb, ResetDay: 15}, user.Period{Used: 3 * gb, Since: at(t, utc, "2026-11-10 08:00:00")},
			user.Verdict{Reset: true, State: user.StateActive}},
		{"period started after the reset day: kept",
			user.User{Enabled: true, QuotaBytes: gb, ResetDay: 15}, user.Period{Used: 3 * gb, Since: at(t, utc, "2026-11-16 08:00:00")},
			user.Verdict{Used: 3 * gb, Suspension: user.SuspendedQuota, State: user.StateExhausted}},
		{"started exactly at the boundary: kept",
			user.User{Enabled: true, ResetDay: 15}, user.Period{Used: 7, Since: at(t, utc, "2026-11-15 00:00:00")},
			user.Verdict{Used: 7, State: user.StateActive}},
		{"no reset day: never cleared however old",
			user.User{Enabled: true, QuotaBytes: gb}, user.Period{Used: 3 * gb, Since: at(t, utc, "2020-01-01 00:00:00")},
			user.Verdict{Used: 3 * gb, Suspension: user.SuspendedQuota, State: user.StateExhausted}},
		{"no record yet: nothing to reset even past a boundary",
			user.User{Enabled: true, ResetDay: 15}, user.Period{},
			user.Verdict{State: user.StateActive}},
		{"a reset does not revive an expired user",
			user.User{Enabled: true, QuotaBytes: gb, ResetDay: 15, ExpiresAt: exp("2026-11-18 00:00:00")}, user.Period{Used: 3 * gb, Since: at(t, utc, "2026-11-10 08:00:00")},
			user.Verdict{Reset: true, Suspension: user.SuspendedExpired, State: user.StateExpired}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := user.Evaluate(tt.u, tt.p, now, utc); got != tt.want {
				t.Errorf("Evaluate = %+v, want %+v", got, tt.want)
			}
		})
	}
}
