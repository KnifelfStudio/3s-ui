package traffic

import (
	"context"
	"fmt"
	"slices"
	"time"
)

// Unit 是图表一个点的粒度。
type Unit string

const (
	UnitDay   Unit = "day"   // 桶名 YYYY-MM-DD
	UnitMonth Unit = "month" // 桶名 YYYY-MM
)

// Range 是历史查询的范围：最近 Count 个 Unit（含当前这一天/这一月）。
type Range struct {
	Unit  Unit
	Count int
}

// ranges 是允许的范围，键就是 API 的 range 参数。只开放几个固定档位：任意范围没有用处，还会让一次请求扫整张表。
var ranges = map[string]Range{
	"7d":  {UnitDay, 7},
	"30d": {UnitDay, 30},
	"90d": {UnitDay, 90},
	"12m": {UnitMonth, 12},
}

// DefaultRange 是没指定范围时用的档位。
const DefaultRange = "30d"

// ParseRange 把 API 的范围参数换成 Range；认不出返回 false。
func ParseRange(s string) (Range, bool) {
	r, ok := ranges[s]
	return r, ok
}

// Series 是与 History.Buckets 逐项对应的上行、下行字节数，没有流量的桶是 0。
type Series struct {
	Up, Down []int64
}

// UserSeries 是一个用户的序列。
type UserSeries struct {
	UserID int64
	Series
}

// History 是按桶汇总的流量历史。
type History struct {
	Unit    Unit
	Buckets []string // 升序，补齐了没有数据的日子
	Total   Series
	// Users 只含范围内有过流量的用户，按 id 升序。
	Users []UserSeries
}

// buckets 列出 now 所在时区里 r 范围内的全部桶名（升序）。用中午而不是 0 点构造日期：
// 个别时区的夏令时恰好跳过 0 点，那一天的日期会被规整到前一天或后一天。
func (r Range) buckets(now time.Time, loc *time.Location) []string {
	n := now.In(loc)
	out := make([]string, r.Count)
	for i := range out {
		back := r.Count - 1 - i
		switch r.Unit {
		case UnitMonth:
			out[i] = time.Date(n.Year(), n.Month()-time.Month(back), 1, 12, 0, 0, 0, loc).Format("2006-01")
		default:
			out[i] = time.Date(n.Year(), n.Month(), n.Day()-back, 12, 0, 0, 0, loc).Format(time.DateOnly)
		}
	}
	return out
}

// bucketOf 是某一天（YYYY-MM-DD）所属的桶。
func (r Range) bucketOf(day string) string {
	if r.Unit == UnitMonth {
		return day[:7]
	}
	return day
}

// aggregate 把按天的记录汇总进 buckets，补零，范围之外的记录忽略。纯函数，规则都在这里。
func aggregate(r Range, buckets []string, rows []Daily) History {
	idx := make(map[string]int, len(buckets))
	for i, b := range buckets {
		idx[b] = i
	}
	newSeries := func() Series { return Series{Up: make([]int64, len(buckets)), Down: make([]int64, len(buckets))} }
	h := History{Unit: r.Unit, Buckets: buckets, Total: newSeries(), Users: []UserSeries{}}
	byUser := map[int64]*UserSeries{}
	for _, d := range rows {
		if len(d.Day) < 10 { // 库里的日期总是 YYYY-MM-DD；防御损坏的行，免得下面切片越界
			continue
		}
		i, ok := idx[r.bucketOf(d.Day)]
		if !ok {
			continue
		}
		h.Total.Up[i] += d.Up
		h.Total.Down[i] += d.Down
		us := byUser[d.UserID]
		if us == nil {
			us = &UserSeries{UserID: d.UserID, Series: newSeries()}
			byUser[d.UserID] = us
		}
		us.Up[i] += d.Up
		us.Down[i] += d.Down
	}
	for _, us := range byUser {
		h.Users = append(h.Users, *us)
	}
	slices.SortFunc(h.Users, func(a, b UserSeries) int { return int(a.UserID - b.UserID) })
	return h
}

// History 返回 r 范围内的流量历史。日期边界用采集器入账时同一个时区（Service.Loc），否则"今天"与记录的日期对不上。
// 历史只含现存用户：用户删除时他的按天记录随之级联删除。
func (s *Service) History(ctx context.Context, r Range) (History, error) {
	now := s.Now()
	buckets := r.buckets(now, s.Loc)
	// 月桶的起点是该月 1 号；日期字符串按字典序比较就是按时间比较。
	from := buckets[0]
	if r.Unit == UnitMonth {
		from += "-01"
	}
	rows, err := s.store.DailyBetween(ctx, from, now.In(s.Loc).Format(time.DateOnly))
	if err != nil {
		return History{}, fmt.Errorf("traffic history: %w", err)
	}
	return aggregate(r, buckets, rows), nil
}
