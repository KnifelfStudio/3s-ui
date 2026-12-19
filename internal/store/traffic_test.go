package store

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/traffic"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

func d(id, up, down int64) traffic.Delta {
	return traffic.Delta{UserID: id, Counter: traffic.Counter{Up: up, Down: down}}
}

func TestTrafficRecordAccumulates(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	users := NewUsers(db)
	a, err := users.Create(ctx, sampleUser("a"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := users.Create(ctx, sampleUser("b"))
	if err != nil {
		t.Fatal(err)
	}
	repo := NewTraffic(db)
	t1 := time.Unix(1_700_000_000, 0)
	t2 := time.Unix(1_700_000_100, 0)

	steps := []struct {
		day    string
		at     time.Time
		deltas []traffic.Delta
	}{
		{"2026-11-19", t1, []traffic.Delta{d(a.ID, 10, 100), d(b.ID, 1, 2)}},
		{"2026-11-19", t2, []traffic.Delta{d(a.ID, 5, 50)}}, // 同一天累加
		{"2026-11-20", t2, []traffic.Delta{d(a.ID, 1, 1)}},  // 换一天另起一行，总量继续累加
	}
	for _, s := range steps {
		if err := repo.Record(ctx, s.day, s.at, s.deltas); err != nil {
			t.Fatal(err)
		}
	}

	totals, err := repo.Totals(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []traffic.Total{
		{UserID: a.ID, Counter: traffic.Counter{Up: 16, Down: 151}, UpdatedAt: t2.UTC()},
		{UserID: b.ID, Counter: traffic.Counter{Up: 1, Down: 2}, UpdatedAt: t1.UTC()},
	}
	if !reflect.DeepEqual(totals, want) {
		t.Errorf("Totals =\n%+v\nwant\n%+v", totals, want)
	}

	daily, err := repo.Daily(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantDaily := []traffic.Daily{
		{UserID: a.ID, Day: "2026-11-19", Counter: traffic.Counter{Up: 15, Down: 150}},
		{UserID: a.ID, Day: "2026-11-20", Counter: traffic.Counter{Up: 1, Down: 1}},
	}
	if !reflect.DeepEqual(daily, wantDaily) {
		t.Errorf("Daily =\n%+v\nwant\n%+v", daily, wantDaily)
	}
}

// 用户在两次采集之间被删除：他的增量被跳过，其他用户的照常入账，而不是整个事务失败。
func TestTrafficRecordIgnoresDeletedUsers(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	users := NewUsers(db)
	a, _ := users.Create(ctx, sampleUser("a"))
	repo := NewTraffic(db)

	if err := repo.Record(ctx, "2026-11-20", time.Unix(1, 0), []traffic.Delta{d(9999, 1, 1), d(a.ID, 2, 3)}); err != nil {
		t.Fatalf("Record with a vanished user: %v", err)
	}
	totals, _ := repo.Totals(ctx)
	if len(totals) != 1 || totals[0].UserID != a.ID || totals[0].Down != 3 {
		t.Errorf("Totals = %+v, want only user %d", totals, a.ID)
	}
}

func TestTrafficCascadesOnUserDelete(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	users := NewUsers(db)
	a, _ := users.Create(ctx, sampleUser("a"))
	repo := NewTraffic(db)
	if err := repo.Record(ctx, "2026-11-20", time.Unix(1, 0), []traffic.Delta{d(a.ID, 1, 1)}); err != nil {
		t.Fatal(err)
	}
	if err := users.Delete(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if totals, _ := repo.Totals(ctx); len(totals) != 0 {
		t.Errorf("Totals after deleting the user = %+v", totals)
	}
	if daily, _ := repo.Daily(ctx, a.ID); len(daily) != 0 {
		t.Errorf("Daily after deleting the user = %+v", daily)
	}
}

func TestTrafficRecordEmptyIsNoop(t *testing.T) {
	if err := NewTraffic(newTestDB(t)).Record(context.Background(), "2026-11-20", time.Now(), nil); err != nil {
		t.Fatal(err)
	}
}

func TestUsagePeriodsAndReset(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	users := NewUsers(db)
	a, _ := users.Create(ctx, sampleUser("a"))
	b, _ := users.Create(ctx, sampleUser("b"))
	tr, usage := NewTraffic(db), NewUsage(db)
	t1, t2 := time.Unix(1_700_000_000, 0), time.Unix(1_700_050_000, 0)

	if p, err := usage.Periods(ctx); err != nil || len(p) != 0 {
		t.Fatalf("Periods with no records = %v, %v", p, err)
	}
	if err := tr.Record(ctx, "2026-11-19", t1, []traffic.Delta{d(a.ID, 10, 100), d(b.ID, 1, 2)}); err != nil {
		t.Fatal(err)
	}
	// 起点是行首次创建的时间，之后继续入账不会改它。
	if err := tr.Record(ctx, "2026-11-20", t2, []traffic.Delta{d(a.ID, 5, 50)}); err != nil {
		t.Fatal(err)
	}
	got, err := usage.Periods(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := map[int64]user.Period{
		a.ID: {Used: 165, Up: 15, Down: 150, Since: t1.UTC()},
		b.ID: {Used: 3, Up: 1, Down: 2, Since: t1.UTC()},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Periods = %+v, want %+v", got, want)
	}

	// 只清零指定的用户：起点记为重置时刻；按天的历史不动。
	if err := usage.Reset(ctx, []int64{a.ID}, t2.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, _ = usage.Periods(ctx)
	if got[a.ID].Used != 0 || !got[a.ID].Since.Equal(t2.Add(time.Hour)) || got[b.ID] != want[b.ID] {
		t.Errorf("after Reset(a) = %+v", got)
	}
	if daily, _ := tr.Daily(ctx, a.ID); len(daily) != 2 {
		t.Errorf("Reset touched the daily history: %+v", daily)
	}
	// 重置之后再入账，从零累加，起点仍是重置时刻。
	if err := tr.Record(ctx, "2026-11-21", t2.Add(2*time.Hour), []traffic.Delta{d(a.ID, 1, 1)}); err != nil {
		t.Fatal(err)
	}
	if got, _ = usage.Periods(ctx); got[a.ID].Used != 2 || !got[a.ID].Since.Equal(t2.Add(time.Hour)) {
		t.Errorf("after recording post-reset = %+v", got[a.ID])
	}
}

// DailyBetween 两端都含，且返回所有用户的记录。
func TestTrafficDailyBetween(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	users := NewUsers(db)
	a, _ := users.Create(ctx, sampleUser("a"))
	b, _ := users.Create(ctx, sampleUser("b"))
	repo := NewTraffic(db)
	at := time.Unix(1, 0)
	for _, day := range []string{"2026-10-31", "2026-11-01", "2026-11-15", "2026-11-30", "2026-12-01"} {
		if err := repo.Record(ctx, day, at, []traffic.Delta{d(a.ID, 1, 2), d(b.ID, 3, 4)}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := repo.DailyBetween(ctx, "2026-11-01", "2026-11-30")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 6 { // 3 天 × 2 个用户
		t.Fatalf("got %d rows, want 6: %+v", len(got), got)
	}
	for _, r := range got {
		if r.Day < "2026-11-01" || r.Day > "2026-11-30" {
			t.Errorf("row outside the range: %+v", r)
		}
	}
	if none, err := repo.DailyBetween(ctx, "2027-01-01", "2027-01-31"); err != nil || len(none) != 0 {
		t.Errorf("empty range = %+v, %v", none, err)
	}
}
