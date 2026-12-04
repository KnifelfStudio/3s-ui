package traffic

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

func TestRangeBuckets(t *testing.T) {
	shanghai := time.FixedZone("CST", 8*3600)
	tests := []struct {
		name string
		rg   string
		now  time.Time
		loc  *time.Location
		want []string
	}{
		{"7 days across a month boundary", "7d", time.Date(2026, 3, 3, 10, 0, 0, 0, time.UTC), time.UTC,
			[]string{"2026-02-25", "2026-02-26", "2026-02-27", "2026-02-28", "2026-03-01", "2026-03-02", "2026-03-03"}},
		{"leap day", "7d", time.Date(2028, 3, 2, 10, 0, 0, 0, time.UTC), time.UTC,
			[]string{"2028-02-25", "2028-02-26", "2028-02-27", "2028-02-28", "2028-02-29", "2028-03-01", "2028-03-02"}},
		// 同一时刻在不同时区是不同的"今天"：UTC 16:30 在上海已是次日 0:30。
		{"timezone decides today", "7d", time.Date(2026, 1, 1, 16, 30, 0, 0, time.UTC), shanghai,
			[]string{"2025-12-27", "2025-12-28", "2025-12-29", "2025-12-30", "2025-12-31", "2026-01-01", "2026-01-02"}},
		{"12 months across a year boundary", "12m", time.Date(2026, 2, 28, 0, 0, 0, 0, time.UTC), time.UTC,
			[]string{"2025-03", "2025-04", "2025-05", "2025-06", "2025-07", "2025-08", "2025-09", "2025-10", "2025-11", "2025-12", "2026-01", "2026-02"}},
		{"month buckets on the 31st", "12m", time.Date(2026, 3, 31, 12, 0, 0, 0, time.UTC), time.UTC,
			[]string{"2025-04", "2025-05", "2025-06", "2025-07", "2025-08", "2025-09", "2025-10", "2025-11", "2025-12", "2026-01", "2026-02", "2026-03"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, ok := ParseRange(tt.rg)
			if !ok {
				t.Fatalf("ParseRange(%q) failed", tt.rg)
			}
			if got := r.buckets(tt.now, tt.loc); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("buckets = %v\nwant %v", got, tt.want)
			}
		})
	}
	if got := len(ranges["90d"].buckets(time.Now(), time.Local)); got != 90 {
		t.Errorf("90d has %d buckets", got)
	}
	for _, bad := range []string{"", "1d", "7D", "all"} {
		if _, ok := ParseRange(bad); ok {
			t.Errorf("ParseRange(%q) accepted", bad)
		}
	}
}

func TestAggregate(t *testing.T) {
	days := Range{UnitDay, 3}
	months := Range{UnitMonth, 3}
	dayBuckets := []string{"2026-01-30", "2026-01-31", "2026-02-01"}
	monthBuckets := []string{"2025-12", "2026-01", "2026-02"}
	z := func(n int) []int64 { return make([]int64, n) }
	row := func(u int64, day string, up, down int64) Daily {
		return Daily{UserID: u, Day: day, Counter: Counter{up, down}}
	}

	tests := []struct {
		name    string
		rg      Range
		buckets []string
		rows    []Daily
		want    History
	}{
		{"no rows: zero filled, users empty not nil", days, dayBuckets, nil,
			History{Unit: UnitDay, Buckets: dayBuckets, Total: Series{z(3), z(3)}, Users: []UserSeries{}}},
		{"days: sums users, fills gaps, ignores out-of-range", days, dayBuckets,
			[]Daily{row(2, "2026-02-01", 1, 10), row(1, "2026-01-30", 2, 20), row(1, "2026-02-01", 4, 40), row(1, "2026-01-29", 99, 99), row(3, "2026-02-02", 99, 99)},
			History{Unit: UnitDay, Buckets: dayBuckets,
				Total: Series{[]int64{2, 0, 5}, []int64{20, 0, 50}},
				Users: []UserSeries{
					{1, Series{[]int64{2, 0, 4}, []int64{20, 0, 40}}},
					{2, Series{[]int64{0, 0, 1}, []int64{0, 0, 10}}},
				}}},
		{"months: days fold into their month", months, monthBuckets,
			[]Daily{row(1, "2025-12-31", 1, 1), row(1, "2026-01-01", 2, 2), row(1, "2026-01-31", 3, 3), row(2, "2026-02-10", 5, 7), row(1, "2025-11-30", 9, 9)},
			History{Unit: UnitMonth, Buckets: monthBuckets,
				Total: Series{[]int64{1, 5, 5}, []int64{1, 5, 7}},
				Users: []UserSeries{
					{1, Series{[]int64{1, 5, 0}, []int64{1, 5, 0}}},
					{2, Series{[]int64{0, 0, 5}, []int64{0, 0, 7}}},
				}}},
		{"corrupt day is skipped", days, dayBuckets, []Daily{row(1, "bad", 1, 1)},
			History{Unit: UnitDay, Buckets: dayBuckets, Total: Series{z(3), z(3)}, Users: []UserSeries{}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := aggregate(tt.rg, tt.buckets, tt.rows); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("aggregate =\n%+v\nwant\n%+v", got, tt.want)
			}
		})
	}
}

func TestServiceHistory(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	// 上海 2026-02-01 03:00。入账时记的就是上海的日期，查询必须用同一个时区划分"今天"。
	now := time.Date(2026, 1, 31, 19, 0, 0, 0, time.UTC)
	st := &fakeStore{daily: []Daily{
		{UserID: 1, Day: "2026-02-01", Counter: Counter{1, 2}},
		{UserID: 1, Day: "2026-01-31", Counter: Counter{3, 4}},
		{UserID: 1, Day: "2026-02-02", Counter: Counter{100, 100}}, // 未来：不应出现
		{UserID: 1, Day: "2025-12-31", Counter: Counter{5, 6}},
	}}
	svc := NewService(&fakeSource{}, st)
	svc.Loc, svc.Now = loc, func() time.Time { return now }

	h, err := svc.History(context.Background(), Range{UnitDay, 2})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"2026-01-31", "2026-02-01"}; !reflect.DeepEqual(h.Buckets, want) {
		t.Fatalf("buckets = %v, want %v", h.Buckets, want)
	}
	if want := (Series{[]int64{3, 1}, []int64{4, 2}}); !reflect.DeepEqual(h.Total, want) {
		t.Errorf("total = %+v, want %+v", h.Total, want)
	}

	// 月范围从该月 1 号查起，所以 12-31 属于 2025-12。
	h, err = svc.History(context.Background(), Range{UnitMonth, 2})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"2026-01", "2026-02"}; !reflect.DeepEqual(h.Buckets, want) {
		t.Fatalf("month buckets = %v, want %v", h.Buckets, want)
	}
	if want := (Series{[]int64{3, 1}, []int64{4, 2}}); !reflect.DeepEqual(h.Total, want) {
		t.Errorf("month total = %+v, want %+v", h.Total, want)
	}

	st.err = errors.New("db down")
	if _, err := svc.History(context.Background(), Range{UnitDay, 2}); err == nil {
		t.Error("want the store error")
	}
}
