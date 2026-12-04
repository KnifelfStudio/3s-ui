package notify

import (
	"slices"
	"testing"
	"time"
)

var t0 = time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)

func TestGate(t *testing.T) {
	const cd = 30 * time.Minute
	type step struct {
		at        time.Duration // 相对 t0
		key       string
		recovered bool
		sent      bool // 发送是否成功（只在 pass 时有意义）
		want      bool // pass
	}
	tests := []struct {
		name  string
		steps []step
	}{
		{"same key within cooldown is merged", []step{{0, "a", false, true, true}, {10 * time.Minute, "a", false, true, false}, {29 * time.Minute, "a", false, true, false}}},
		{"after cooldown it alerts again", []step{{0, "a", false, true, true}, {30 * time.Minute, "a", false, true, true}, {40 * time.Minute, "a", false, true, false}}},
		{"keys are independent", []step{{0, "a", false, true, true}, {time.Minute, "b", false, true, true}}},
		{"recovery only after an alert", []step{{0, "a", true, true, false}, {time.Minute, "a", false, true, true}, {2 * time.Minute, "a", true, true, true}, {3 * time.Minute, "a", true, true, false}}},
		{"recovery resets the cooldown", []step{{0, "a", false, true, true}, {time.Minute, "a", true, true, true}, {2 * time.Minute, "a", false, true, true}}},
		{"a failed alert does not start the cooldown", []step{{0, "a", false, false, true}, {time.Minute, "a", false, true, true}, {2 * time.Minute, "a", false, true, false}}},
		{"a failed alert has nothing to recover", []step{{0, "a", false, false, true}, {time.Minute, "a", true, true, false}}},
		{"clock set back", []step{{time.Hour, "a", false, true, true}, {0, "a", false, true, true}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := gate{}
			for i, s := range tt.steps {
				now := t0.Add(s.at)
				got := g.pass(s.key, s.recovered, now, cd)
				if got != s.want {
					t.Fatalf("step %d: pass = %v, want %v", i, got, s.want)
				}
				if got && (s.sent || s.recovered) {
					g.done(s.key, s.recovered, now)
				}
			}
		})
	}
}

func TestLevel(t *testing.T) {
	type sample struct {
		at time.Duration
		v  float64
		ok bool
	}
	const th = 90
	tests := []struct {
		name      string
		samples   []sample
		fired     []int // 第几个样本触发告警
		recovered []int
	}{
		{"short spike does not alert", []sample{{0, 95, true}, {30 * time.Second, 95, true}, {50 * time.Second, 50, true}, {70 * time.Second, 95, true}}, nil, nil},
		{"sustained for a minute alerts once", []sample{{0, 95, true}, {30 * time.Second, 92, true}, {60 * time.Second, 99, true}, {90 * time.Second, 99, true}}, []int{2}, nil},
		{"exactly the threshold counts", []sample{{0, 90, true}, {60 * time.Second, 90, true}}, []int{1}, nil},
		{"unreadable sample restarts the timer", []sample{{0, 95, true}, {30 * time.Second, 0, false}, {60 * time.Second, 95, true}, {100 * time.Second, 95, true}, {120 * time.Second, 95, true}}, []int{4}, nil},
		{"hysteresis: 85 is not a recovery", []sample{{0, 95, true}, {60 * time.Second, 95, true}, {70 * time.Second, 85, true}, {200 * time.Second, 85, true}}, []int{1}, nil},
		{"below 80 for a minute recovers", []sample{{0, 95, true}, {60 * time.Second, 95, true}, {70 * time.Second, 70, true}, {100 * time.Second, 79, true}, {130 * time.Second, 60, true}}, []int{1}, []int{4}},
		{"a dip back above the band restarts the recovery timer", []sample{{0, 95, true}, {60 * time.Second, 95, true}, {70 * time.Second, 70, true}, {100 * time.Second, 85, true}, {130 * time.Second, 70, true}, {170 * time.Second, 70, true}, {190 * time.Second, 70, true}}, []int{1}, []int{6}},
		{"alert again after recovering", []sample{{0, 95, true}, {60 * time.Second, 95, true}, {70 * time.Second, 10, true}, {130 * time.Second, 10, true}, {140 * time.Second, 95, true}, {200 * time.Second, 95, true}}, []int{1, 5}, []int{3}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var l level
			var fired, recovered []int
			for i, s := range tt.samples {
				f, r := l.step(s.v, s.ok, th, t0.Add(s.at))
				if f {
					fired = append(fired, i)
				}
				if r {
					recovered = append(recovered, i)
				}
			}
			if !slices.Equal(fired, tt.fired) || !slices.Equal(recovered, tt.recovered) {
				t.Errorf("fired %v recovered %v, want %v %v", fired, recovered, tt.fired, tt.recovered)
			}
		})
	}
	// 阈值很低（联调）时回差减一半，下沿不会到零以下。
	if got := recoverBelow(1); got != 0.5 {
		t.Errorf("recoverBelow(1) = %v", got)
	}
	if got := recoverBelow(90); got != 80 {
		t.Errorf("recoverBelow(90) = %v", got)
	}
}

func TestRemind(t *testing.T) {
	days := func(k Kind) []int {
		switch k {
		case KindCertExpiring:
			return []int{14, 7, 3}
		case KindUserExpiring:
			return []int{3}
		}
		return nil
	}
	cert := func(id string, in time.Duration) Deadline {
		return Deadline{Kind: KindCertExpiring, ID: id, Name: "证书 " + id, At: t0.Add(in)}
	}
	tests := []struct {
		name     string
		items    []Deadline
		sent     map[string]Reminder
		wantDays []int // 该发的提醒（按 items 顺序）
		wantSent map[string]Reminder
	}{
		{"far away: nothing", []Deadline{cert("1", 30*day)}, nil, nil, map[string]Reminder{}},
		{"crossing 14 days", []Deadline{cert("1", 13*day)}, nil, []int{14}, map[string]Reminder{"cert.expiring:1": {t0.Add(13 * day), 14}}},
		{"already reminded at 14", []Deadline{cert("1", 10*day)}, map[string]Reminder{"cert.expiring:1": {t0.Add(10 * day), 14}}, nil, map[string]Reminder{"cert.expiring:1": {t0.Add(10 * day), 14}}},
		{"next level", []Deadline{cert("1", 6*day)}, map[string]Reminder{"cert.expiring:1": {t0.Add(6 * day), 14}}, []int{7}, map[string]Reminder{"cert.expiring:1": {t0.Add(6 * day), 7}}},
		{"several levels at once remind once", []Deadline{cert("1", 2*day)}, nil, []int{3}, map[string]Reminder{"cert.expiring:1": {t0.Add(2 * day), 3}}},
		{"exactly on the boundary", []Deadline{cert("1", 7*day)}, map[string]Reminder{"cert.expiring:1": {t0.Add(7 * day), 14}}, []int{7}, map[string]Reminder{"cert.expiring:1": {t0.Add(7 * day), 7}}},
		{"expired", []Deadline{cert("1", -time.Hour)}, map[string]Reminder{"cert.expiring:1": {t0.Add(-time.Hour), 3}}, []int{0}, map[string]Reminder{"cert.expiring:1": {t0.Add(-time.Hour), 0}}},
		{"expired is reminded once", []Deadline{cert("1", -time.Hour)}, map[string]Reminder{"cert.expiring:1": {t0.Add(-time.Hour), 0}}, nil, map[string]Reminder{"cert.expiring:1": {t0.Add(-time.Hour), 0}}},
		{"renewed: the old record is void", []Deadline{cert("1", 80*day)}, map[string]Reminder{"cert.expiring:1": {t0.Add(5 * day), 7}}, nil, map[string]Reminder{}},
		{"renewed but already close: remind again", []Deadline{cert("1", 2*day)}, map[string]Reminder{"cert.expiring:1": {t0.Add(time.Hour), 3}}, []int{3}, map[string]Reminder{"cert.expiring:1": {t0.Add(2 * day), 3}}},
		{"deleted objects drop their record", nil, map[string]Reminder{"cert.expiring:9": {t0, 3}}, nil, map[string]Reminder{}},
		{"kinds are separate", []Deadline{cert("1", 2*day), {Kind: KindUserExpiring, ID: "1", Name: "用户 a", At: t0.Add(2 * day)}}, nil, []int{3, 3},
			map[string]Reminder{"cert.expiring:1": {t0.Add(2 * day), 3}, "user.expiring:1": {t0.Add(2 * day), 3}}},
		{"user 5 days away: not yet", []Deadline{{Kind: KindUserExpiring, ID: "1", At: t0.Add(5 * day)}}, nil, nil, map[string]Reminder{}},
		{"disabled kind: nothing, record dropped", []Deadline{{Kind: KindBackupFailed, ID: "1", At: t0}}, map[string]Reminder{"backup.failed:1": {t0, 0}}, nil, map[string]Reminder{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dues, next := remind(tt.items, days, tt.sent, t0)
			var got []int
			for _, d := range dues {
				got = append(got, d.Days)
			}
			if !slices.Equal(got, tt.wantDays) {
				t.Errorf("due = %v, want %v", got, tt.wantDays)
			}
			if len(next) != len(tt.wantSent) {
				t.Fatalf("records = %v, want %v", next, tt.wantSent)
			}
			for k, w := range tt.wantSent {
				if g, ok := next[k]; !ok || !g.At.Equal(w.At) || g.Days != w.Days {
					t.Errorf("record %s = %+v, want %+v", k, g, w)
				}
			}
		})
	}
}

func TestRemaining(t *testing.T) {
	for d, want := range map[time.Duration]string{
		10*day + 5*time.Hour: "还剩 10 天 5 小时", day + 59*time.Minute: "还剩 1 天", 2*day - time.Second: "还剩 1 天 23 小时",
		23 * time.Hour: "还剩 23 小时", time.Hour: "还剩 1 小时", 59 * time.Minute: "还剩不到 1 小时",
	} {
		if got := remaining(d); got != want {
			t.Errorf("remaining(%v) = %q, want %q", d, got, want)
		}
	}
}
