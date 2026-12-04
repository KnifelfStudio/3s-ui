// Package traffic 采集每个用户的流量并持久化：定时从数据源读取核心的累计计数，换算成增量，累加进"当前周期"与"按天"两份记录。
// 数据源（怎样向 sing-box 要计数）由 core 实现，这里只有换算与累计的规则。
package traffic

import (
	"context"
	"errors"
	"time"
)

// Counter 是上行与下行的字节数。
type Counter struct {
	Up, Down int64
}

// Sample 是一个用户从核心本次启动以来的累计流量。
type Sample struct {
	UserID int64
	Counter
}

// Snapshot 是数据源在某一刻读到的所有用户的累计流量。
// 核心重启后计数器从零开始，Epoch 标识"核心的哪一次运行"：它变了，就说明累计值重新计起。
// 还没有产生过流量的用户可能不在 Samples 里，等同于 0。
type Snapshot struct {
	Epoch   int64
	Samples []Sample
}

// 数据源暂时读不到流量的原因，Source.Ready 返回它们。
var (
	// ErrUnsupported：核心没有编译统计接口（或还没分配统计端口），永远读不到，要换核心。
	ErrUnsupported = errors.New("traffic: the core has no statistics API")
	// ErrNotRunning：核心没在运行，等它起来就好。
	ErrNotRunning = errors.New("traffic: the core is not running")
)

// Source 是流量数据的来源，由 core 实现（只有它认识 sing-box）。
type Source interface {
	// Ready 说明现在能不能读：nil 表示可以，否则是上面两个错误之一。
	Ready(ctx context.Context) error
	Snapshot(ctx context.Context) (Snapshot, error)
}

// Delta 是一个用户在两次读取之间新增的流量。
type Delta struct {
	UserID int64
	Counter
}

// Total 是一个用户当前周期累计的流量。
type Total struct {
	UserID int64
	Counter
	UpdatedAt time.Time
}

// Daily 是一个用户在某一天的流量（日期按采集器的时区）。
type Daily struct {
	UserID int64
	Day    string // YYYY-MM-DD
	Counter
}

// Store 是采集器与查询需要的持久化能力，由 store.Traffic 实现。
type Store interface {
	// Record 在同一个事务里把 deltas 累加进各用户的"当前周期"总量与 day 这一天的汇总。已被删除的用户被忽略。
	Record(ctx context.Context, day string, at time.Time, deltas []Delta) error
	Totals(ctx context.Context) ([]Total, error)
	// DailyBetween 返回日期在 [from, to]（含，YYYY-MM-DD）内的全部按天记录，顺序不限。
	DailyBetween(ctx context.Context, from, to string) ([]Daily, error)
}
