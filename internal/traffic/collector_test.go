package traffic

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"sort"
	"testing"
	"time"
)

func snap(epoch int64, samples ...Sample) Snapshot { return Snapshot{Epoch: epoch, Samples: samples} }
func smp(id, up, down int64) Sample                { return Sample{UserID: id, Counter: Counter{Up: up, Down: down}} }
func dlt(id, up, down int64) Delta                 { return Delta{UserID: id, Counter: Counter{Up: up, Down: down}} }

func sorted(d []Delta) []Delta {
	sort.Slice(d, func(i, j int) bool { return d[i].UserID < d[j].UserID })
	return d
}

// 一连串读数依次喂给 diff，每一步对照应入账的增量。
func TestDiff(t *testing.T) {
	tests := []struct {
		name  string
		steps []struct {
			snap Snapshot
			want []Delta
		}
	}{
		{"first read counts everything", []struct {
			snap Snapshot
			want []Delta
		}{
			{snap(1, smp(1, 10, 100), smp(2, 0, 5)), []Delta{dlt(1, 10, 100), dlt(2, 0, 5)}},
		}},
		{"increments within one run", []struct {
			snap Snapshot
			want []Delta
		}{
			{snap(1, smp(1, 10, 100)), []Delta{dlt(1, 10, 100)}},
			{snap(1, smp(1, 15, 130)), []Delta{dlt(1, 5, 30)}},
			{snap(1, smp(1, 15, 130)), nil}, // 没有新流量：没有增量
			{snap(1, smp(1, 15, 131)), []Delta{dlt(1, 0, 1)}},
		}},
		{"core restart: new epoch counts the fresh counters in full", []struct {
			snap Snapshot
			want []Delta
		}{
			{snap(1, smp(1, 1000, 9000)), []Delta{dlt(1, 1000, 9000)}},
			{snap(2, smp(1, 7, 20)), []Delta{dlt(1, 7, 20)}}, // 比之前小，但是新进程：不是负数，也不是 0
			{snap(2, smp(1, 9, 25)), []Delta{dlt(1, 2, 5)}},
		}},
		{"restart whose counters already exceed the old ones is still a restart", []struct {
			snap Snapshot
			want []Delta
		}{
			{snap(1, smp(1, 10, 10)), []Delta{dlt(1, 10, 10)}},
			{snap(2, smp(1, 500, 500)), []Delta{dlt(1, 500, 500)}}, // 只比大小会误算成 490
		}},
		{"counter going backwards within a run is a reset", []struct {
			snap Snapshot
			want []Delta
		}{
			{snap(1, smp(1, 100, 100)), []Delta{dlt(1, 100, 100)}},
			{snap(1, smp(1, 30, 150)), []Delta{dlt(1, 30, 50)}}, // 上行回退按重置计，下行照常
		}},
		{"users appearing later", []struct {
			snap Snapshot
			want []Delta
		}{
			{snap(1, smp(1, 5, 5)), []Delta{dlt(1, 5, 5)}},
			{snap(1, smp(1, 5, 5), smp(2, 3, 4)), []Delta{dlt(2, 3, 4)}},
		}},
		{"a user missing from one read keeps its baseline", []struct {
			snap Snapshot
			want []Delta
		}{
			{snap(1, smp(1, 50, 50), smp(2, 5, 5)), []Delta{dlt(1, 50, 50), dlt(2, 5, 5)}},
			{snap(1, smp(2, 6, 6)), []Delta{dlt(2, 1, 1)}},
			{snap(1, smp(1, 52, 53), smp(2, 6, 6)), []Delta{dlt(1, 2, 3)}}, // 不会把 52 整个重复入账
		}},
		{"a user missing after a restart starts from zero", []struct {
			snap Snapshot
			want []Delta
		}{
			{snap(1, smp(1, 50, 50)), []Delta{dlt(1, 50, 50)}},
			{snap(2), nil},
			{snap(2, smp(1, 4, 4)), []Delta{dlt(1, 4, 4)}},
		}},
		{"empty snapshot", []struct {
			snap Snapshot
			want []Delta
		}{{snap(1), nil}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var b baseline
			for i, st := range tt.steps {
				var got []Delta
				got, b = diff(b, st.snap)
				if !reflect.DeepEqual(sorted(got), sorted(st.want)) {
					t.Fatalf("step %d: deltas = %+v, want %+v", i, got, st.want)
				}
			}
		})
	}
}

type fakeSource struct {
	ready   error
	snap    Snapshot
	snapErr error
}

func (f *fakeSource) Ready(context.Context) error                { return f.ready }
func (f *fakeSource) Snapshot(context.Context) (Snapshot, error) { return f.snap, f.snapErr }

type recorded struct {
	day    string
	at     time.Time
	deltas []Delta
}

type fakeStore struct {
	err   error
	rec   []recorded
	tots  []Total
	daily []Daily
}

func (f *fakeStore) Record(_ context.Context, day string, at time.Time, d []Delta) error {
	if f.err != nil {
		return f.err
	}
	f.rec = append(f.rec, recorded{day, at, d})
	return nil
}
func (f *fakeStore) Totals(context.Context) ([]Total, error) { return f.tots, nil }
func (f *fakeStore) DailyBetween(_ context.Context, from, to string) ([]Daily, error) {
	if f.err != nil {
		return nil, f.err
	}
	var out []Daily
	for _, d := range f.daily {
		if d.Day >= from && d.Day <= to {
			out = append(out, d)
		}
	}
	return out, nil
}

func newTestCollector(t *testing.T, src Source, st Store, now time.Time, loc *time.Location) *Collector {
	t.Helper()
	c, err := NewCollector(CollectorConfig{Source: src, Store: st, Now: func() time.Time { return now }, Loc: loc, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestCollectorTick(t *testing.T) {
	ctx := context.Background()
	// 同一时刻在 UTC 是 11-19，在东八区是 11-20：按天用的是配置的时区。
	now := time.Date(2026, 11, 19, 20, 0, 0, 0, time.UTC)
	src := &fakeSource{snap: snap(1, smp(1, 10, 100))}
	st := &fakeStore{}
	c := newTestCollector(t, src, st, now, time.FixedZone("UTC+8", 8*3600))

	if err := c.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	want := []recorded{{"2026-11-20", now, []Delta{dlt(1, 10, 100)}}}
	if !reflect.DeepEqual(st.rec, want) {
		t.Fatalf("recorded %+v, want %+v", st.rec, want)
	}

	// 没有新流量就不写库。
	if err := c.Tick(ctx); err != nil || len(st.rec) != 1 {
		t.Fatalf("idle tick: err %v, %d records, want 1", err, len(st.rec))
	}

	// 入账失败：基线不前进，下一次把这段增量补上。
	src.snap = snap(1, smp(1, 15, 130))
	st.err = errors.New("database is locked")
	if err := c.Tick(ctx); err == nil {
		t.Fatal("Tick swallowed the store error")
	}
	st.err = nil
	src.snap = snap(1, smp(1, 16, 131))
	if err := c.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if got := st.rec[len(st.rec)-1].deltas; !reflect.DeepEqual(got, []Delta{dlt(1, 6, 31)}) {
		t.Errorf("after a failed write the next record = %+v, want the whole gap {6 31}", got)
	}
}

func TestCollectorTickSkipsWhenNotReady(t *testing.T) {
	ctx := context.Background()
	for name, tt := range map[string]struct {
		src     *fakeSource
		wantErr bool
	}{
		"core not running":       {&fakeSource{ready: ErrNotRunning}, false},
		"core without the API":   {&fakeSource{ready: ErrUnsupported}, false},
		"restarted mid-read":     {&fakeSource{snapErr: ErrNotRunning}, false},
		"unexpected ready error": {&fakeSource{ready: errors.New("db down")}, true},
		"query failed":           {&fakeSource{snapErr: errors.New("connection refused")}, true},
	} {
		t.Run(name, func(t *testing.T) {
			st := &fakeStore{}
			err := newTestCollector(t, tt.src, st, time.Now(), time.UTC).Tick(ctx)
			if (err != nil) != tt.wantErr || len(st.rec) != 0 {
				t.Errorf("err = %v, records = %d", err, len(st.rec))
			}
		})
	}
}

// 面板停止时 Run 会再读一次，核心停掉之前的尾巴不丢。
func TestCollectorRunFlushesOnCancel(t *testing.T) {
	src := &fakeSource{snap: snap(1, smp(1, 3, 4))}
	st := &fakeStore{}
	c := newTestCollector(t, src, st, time.Now(), time.UTC)
	c.cfg.Every = time.Hour // 只靠取消时的那一次

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if len(st.rec) != 1 || !reflect.DeepEqual(st.rec[0].deltas, []Delta{dlt(1, 3, 4)}) {
		t.Errorf("records after cancel = %+v, want the final read", st.rec)
	}
}

func TestNewCollectorValidates(t *testing.T) {
	if _, err := NewCollector(CollectorConfig{}); err == nil {
		t.Error("want an error without Source and Store")
	}
}

func TestServiceReport(t *testing.T) {
	ctx := context.Background()
	tot := []Total{{UserID: 1, Counter: Counter{Up: 1, Down: 2}}}
	tests := []struct {
		name    string
		ready   error
		want    Report
		wantErr bool
	}{
		{"available", nil, Report{Available: true, Users: tot}, false},
		{"unsupported", ErrUnsupported, Report{Reason: ReasonUnsupported, Users: tot}, false},
		{"not running", ErrNotRunning, Report{Reason: ReasonNotRunning, Users: tot}, false},
		{"other error", errors.New("db down"), Report{}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NewService(&fakeSource{ready: tt.ready}, &fakeStore{tots: tot}).Report(ctx)
			if (err != nil) != tt.wantErr || !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Report = %+v, %v; want %+v (err %v)", got, err, tt.want, tt.wantErr)
			}
		})
	}
	// 还没有任何记录：Users 是空切片而不是 nil。
	r, _ := NewService(&fakeSource{}, &fakeStore{}).Report(ctx)
	if r.Users == nil {
		t.Error("Users is nil, want an empty slice")
	}
}
