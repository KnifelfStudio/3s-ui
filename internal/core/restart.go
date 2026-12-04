package core

import "time"

// RestartPolicy 约束崩溃后的自动重启：指数退避，且窗口内次数有上限。
// 没有上限的话，坏配置或缺失的依赖会让进程以退避间隔无休止地崩溃重启，既刷屏日志又掩盖了真正的故障；
// 到达上限后进入 failed，等管理员显式启动。
type RestartPolicy struct {
	Max       int           // Window 内允许的自动重启次数
	Window    time.Duration // 统计重启次数的滑动窗口；进程稳定运行超过窗口后，计数自然清零
	BaseDelay time.Duration // 第一次重启前的等待，之后每次翻倍
	MaxDelay  time.Duration
}

var defaultRestartPolicy = RestartPolicy{Max: 5, Window: 10 * time.Minute, BaseDelay: time.Second, MaxDelay: 30 * time.Second}

// next 根据此前的自动重启时间 history 决定这次崩溃后怎么办：
// 返回仍在窗口内的历史、重启前应等待的时间，以及是否还允许重启。
func (p RestartPolicy) next(history []time.Time, now time.Time) (recent []time.Time, delay time.Duration, ok bool) {
	for _, t := range history {
		if now.Sub(t) < p.Window {
			recent = append(recent, t)
		}
	}
	if len(recent) >= p.Max {
		return recent, 0, false
	}
	// 逐次翻倍并在到顶时停止，而不是 BaseDelay << n：n 较大时移位会溢出成负数。
	delay = p.BaseDelay
	for i := 0; i < len(recent) && delay < p.MaxDelay; i++ {
		delay *= 2
	}
	return recent, min(delay, p.MaxDelay), true
}
