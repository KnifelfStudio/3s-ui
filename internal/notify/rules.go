package notify

import (
	"strconv"
	"time"
)

// 告警的判定都是纯函数（时间由调用方给），由表驱动测试覆盖。

// gate 是去重与冷却：同一个 Key 的告警在冷却时间内只发一次；恢复通知只在这个 Key 发出过告警之后才发，
// 发了就清掉记录，下一次出事立即能再告警。记录只在内存里：重启后冷却从头算（重启本身不频繁）。只在 Run 的协程里用。
type gate map[string]time.Time

// pass 报告事件该不该发。时钟被调回（now 早于记录）时放行，否则要等到时钟追上。
func (g gate) pass(key string, recovered bool, now time.Time, cooldown time.Duration) bool {
	last, ok := g[key]
	if recovered {
		return ok
	}
	return !ok || now.Sub(last) >= cooldown || now.Before(last)
}

// done 记下处理过的事件。告警只在真的发出去之后记（发送失败的，下一次同类事件还会试）；恢复不论发没发成都清掉记录。
func (g gate) done(key string, recovered bool, now time.Time) {
	if recovered {
		delete(g, key)
	} else {
		g[key] = now
	}
}

// sustain 是资源超标（或回落）要持续多久才算数：采样每 2 秒一次，一次尖峰不该告警，也不该一回落就报恢复。
const sustain = time.Minute

// level 是一类资源的告警状态：防抖（持续 sustain 才转换）加回差（不低于阈值触发，低于阈值减 margin 才恢复）。
type level struct {
	alerting bool
	since    time.Time // 开始处于"要转换的那一侧"的时刻；零值表示不在那一侧
}

// recoverBelow 是回差的下沿：阈值减 10 个百分点；阈值很低时（如联调时设 1%）减一半，免得下沿到零以下永远恢复不了。
func recoverBelow(threshold float64) float64 { return threshold - min(10, threshold/2) }

// step 用一次读数推进状态，返回是否刚进入告警、是否刚恢复。ok 为假（这次读不出来）不算任何一侧，持续计时从头开始。
func (l *level) step(v float64, ok bool, threshold float64, now time.Time) (fired, recovered bool) {
	across := ok && ((!l.alerting && v >= threshold) || (l.alerting && v < recoverBelow(threshold)))
	if !across {
		l.since = time.Time{}
		return false, false
	}
	if l.since.IsZero() {
		l.since = now
	}
	if now.Sub(l.since) < sustain {
		return false, false
	}
	l.alerting, l.since = !l.alerting, time.Time{}
	return l.alerting, !l.alerting
}

// Reminder 记着一个对象已经提醒到哪一级（剩余天数，0 是已过期）；到期时间变了（续签、续期）就作废重新算。
// 存库（settings 键 notify.reminders），重启后不重复提醒。
type Reminder struct {
	At   time.Time `json:"at"`
	Days int       `json:"days"`
}

// due 是一条该发的到期提醒：对象与这次越过的那一级。
type due struct {
	Deadline
	Days int
}

const day = 24 * time.Hour

// remind 对每个对象找出剩余时间已经不超过的最小一级（days 给出各类的提前天数，外加"已过期"一级 0），
// 比已经提醒过的那一级更小才提醒；一次越过几级（第一次检查时已经只剩 5 天）只提醒一次。
// days 对某一类返回空表示这类不提醒（关掉了），它的记录随之丢掉。
// 返回该发的提醒与新的记录：不在 items 里的对象（已删除、不再有到期时间）的记录被丢掉。
func remind(items []Deadline, days func(Kind) []int, sent map[string]Reminder, now time.Time) ([]due, map[string]Reminder) {
	var out []due
	next := map[string]Reminder{}
	for _, it := range items {
		levels := days(it.Kind)
		if len(levels) == 0 {
			continue
		}
		reached := -1
		for _, d := range append(levels, 0) {
			if !it.At.After(now.Add(time.Duration(d)*day)) && (reached < 0 || d < reached) {
				reached = d
			}
		}
		if reached < 0 {
			continue // 还没到任何一级
		}
		key := string(it.Kind) + ":" + it.ID
		if prev, ok := sent[key]; ok && prev.At.Equal(it.At) && prev.Days <= reached {
			next[key] = prev
			continue
		}
		next[key] = Reminder{At: it.At, Days: reached}
		out = append(out, due{it, reached})
	}
	return out, next
}

// remaining 是给人看的剩余时间。带上零头的小时：提醒恰在越过阈值时发出，只说天数会把"1 天 23 小时"说成"1 天"。
func remaining(d time.Duration) string {
	days, hours := int(d/day), int(d%day/time.Hour)
	switch {
	case days > 0 && hours > 0:
		return "还剩 " + strconv.Itoa(days) + " 天 " + strconv.Itoa(hours) + " 小时"
	case days > 0:
		return "还剩 " + strconv.Itoa(days) + " 天"
	case hours > 0:
		return "还剩 " + strconv.Itoa(hours) + " 小时"
	default:
		return "还剩不到 1 小时"
	}
}
