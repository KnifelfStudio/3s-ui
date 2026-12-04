package traffic

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Reason 说明为什么此刻没有新的流量数据。
const (
	ReasonUnsupported = "unsupported" // 核心没编译统计接口：要换核心
	ReasonNotRunning  = "not_running" // 核心没在运行：等它起来
)

// Report 是流量的当前状态：已累计的数据始终有，Available 说明它还会不会继续增长。
type Report struct {
	Available bool
	// Reason 在 Available 为 false 时给出原因，取值见上面的常量。
	Reason string
	Users  []Total
}

// Service 提供给 API：累计的流量加上数据源现在是否可用。
type Service struct {
	src   Source
	store Store
	// Loc 与 Now 供历史查询划分日期，缺省本地时区与当前时间（与采集器的缺省一致）；测试里改它们。
	Loc *time.Location
	Now func() time.Time
}

func NewService(src Source, store Store) *Service {
	return &Service{src: src, store: store, Loc: time.Local, Now: time.Now}
}

func (s *Service) Report(ctx context.Context) (Report, error) {
	totals, err := s.store.Totals(ctx)
	if err != nil {
		return Report{}, err
	}
	if totals == nil {
		totals = []Total{} // 编码成 []，不是 null
	}
	r := Report{Users: totals}
	switch err := s.src.Ready(ctx); {
	case err == nil:
		r.Available = true
	case errors.Is(err, ErrUnsupported):
		r.Reason = ReasonUnsupported
	case errors.Is(err, ErrNotRunning):
		r.Reason = ReasonNotRunning
	default:
		return Report{}, fmt.Errorf("traffic source: %w", err)
	}
	return r, nil
}
