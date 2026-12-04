// Package faillog 记录周期性后台任务的失败：同一种失败只在第一次记一条警告，不在每个周期重复刷屏；
// 恢复时记一条信息。采集、配额判定、服务器状态采样这几个后台循环都需要它。
package faillog

import "log/slog"

// Reporter 属于一个后台循环，不是并发安全的。
type Reporter struct {
	log                 *slog.Logger
	failMsg, recoverMsg string
	failing             string // 最近一次已记过日志的失败原因
}

// New 返回的 Reporter 以 failMsg 记录失败（带 err 属性），以 recoverMsg 记录恢复。
func New(log *slog.Logger, failMsg, recoverMsg string) *Reporter {
	return &Reporter{log: log, failMsg: failMsg, recoverMsg: recoverMsg}
}

// Report 在每个周期结束时用该周期的结果调用。以错误文字区分"同一种失败"：文字变了就是新的失败，会再记一次。
// 返回这次有没有记日志（新的失败或恢复）：告警（证书续签失败）沿用同一个"只在变化时"的判断。
func (r *Reporter) Report(err error) (changed bool) {
	switch {
	case err == nil && r.failing != "":
		r.log.Info(r.recoverMsg)
		r.failing = ""
		return true
	case err != nil && err.Error() != r.failing:
		r.log.Warn(r.failMsg, "err", err)
		r.failing = err.Error()
		return true
	}
	return false
}
