package health

// tracker 数每个入站连续失败了几次，决定何时告警、何时恢复。纯逻辑，不依赖时间与网络。
// unknown 既不算失败也不算恢复：没法判断时不该因此发告警，也不该把已有的告警当成好了。
type tracker struct {
	threshold int
	m         map[int64]*track
}

type track struct {
	fails   int
	alerted bool
}

func newTracker(threshold int) *tracker { return &tracker{threshold: threshold, m: map[int64]*track{}} }

// step 记录一次检查，返回这次是否该告警（失败刚好够次数，之后同一次故障不再报）或恢复（告警过的入站好了）。
func (t *tracker) step(id int64, s State) (alert, recovered bool) {
	tr := t.m[id]
	if tr == nil {
		tr = &track{}
		t.m[id] = tr
	}
	switch {
	case s == StateOK:
		tr.fails = 0
		recovered, tr.alerted = tr.alerted, false
	case s.bad():
		tr.fails++
		if tr.fails >= t.threshold && !tr.alerted {
			alert, tr.alerted = true, true
		}
	}
	return alert, recovered
}

func (t *tracker) failures(id int64) int {
	if tr := t.m[id]; tr != nil {
		return tr.fails
	}
	return 0
}

// pause 在核心不适合检查的间隙调用：失败次数清零，已发出的告警保留，等核心回来端口确实好了才恢复。
func (t *tracker) pause() {
	for _, tr := range t.m {
		tr.fails = 0
	}
}

// retain 丢掉已经不在检查范围内的入站（被停用、删除）。它们的告警不再有"恢复"可报，入站已经不存在了。
func (t *tracker) retain(ids []int64) {
	keep := make(map[int64]bool, len(ids))
	for _, id := range ids {
		keep[id] = true
	}
	for id := range t.m {
		if !keep[id] {
			delete(t.m, id)
		}
	}
}
