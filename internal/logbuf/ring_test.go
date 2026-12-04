package logbuf

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func texts(es []Entry) string {
	s := make([]string, len(es))
	for i, e := range es {
		s[i] = e.Text
	}
	return strings.Join(s, ",")
}

func fill(r *Ring, lines ...string) {
	for _, l := range lines {
		r.Add(Entry{Level: LevelInfo, Text: l})
	}
}

func TestRingCapacityAndSeq(t *testing.T) {
	tests := []struct {
		name       string
		capacity   int
		add        []string
		afterSeq   uint64
		wantAfter  string
		wantMissed uint64
	}{
		{"empty", 3, nil, 0, "", 0},
		{"not yet full", 3, []string{"a", "b"}, 0, "a,b", 0},
		{"exactly full", 3, []string{"a", "b", "c"}, 0, "a,b,c", 0},
		{"wrapped: oldest dropped, order kept", 3, []string{"a", "b", "c", "d", "e"}, 0, "c,d,e", 2},
		{"resume in the middle", 3, []string{"a", "b", "c", "d", "e"}, 3, "d,e", 0},
		{"resume right before the oldest kept", 3, []string{"a", "b", "c", "d", "e"}, 2, "c,d,e", 0},
		{"resume at the newest", 3, []string{"a", "b", "c"}, 3, "", 0},
		{"resume from the future", 3, []string{"a"}, 9, "", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := NewRing(tt.capacity, 1)
			fill(r, tt.add...)
			got, missed := r.After(tt.afterSeq, 100)
			if texts(got) != tt.wantAfter || missed != tt.wantMissed {
				t.Errorf("After(%d) = %q, missed %d; want %q, missed %d", tt.afterSeq, texts(got), missed, tt.wantAfter, tt.wantMissed)
			}
			for i := 1; i < len(got); i++ {
				if got[i].Seq != got[i-1].Seq+1 {
					t.Errorf("seqs not contiguous: %d then %d", got[i-1].Seq, got[i].Seq)
				}
			}
			if len(got) > 0 && got[len(got)-1].Seq != uint64(len(tt.add)) {
				t.Errorf("newest seq = %d, want %d (one per Add, starting at 1)", got[len(got)-1].Seq, len(tt.add))
			}
		})
	}
}

func TestRingAfterLimit(t *testing.T) {
	r := NewRing(10, 1)
	fill(r, "a", "b", "c", "d")
	got, _ := r.After(0, 2)
	if texts(got) != "a,b" {
		t.Fatalf("first batch = %q", texts(got))
	}
	got, _ = r.After(got[1].Seq, 2)
	if texts(got) != "c,d" {
		t.Errorf("second batch = %q", texts(got))
	}
}

func TestRingTail(t *testing.T) {
	r := NewRing(4, 1)
	for i, lvl := range []Level{LevelDebug, LevelInfo, LevelWarn, LevelDebug, LevelError, LevelInfo} {
		r.Add(Entry{Level: lvl, Text: fmt.Sprint(i)})
	} // 留下 2(warn) 3(debug) 4(error) 5(info)
	tests := []struct {
		n    int
		min  Level
		want string
	}{
		{10, LevelTrace, "2,3,4,5"},
		{2, LevelTrace, "4,5"},
		{10, LevelInfo, "2,4,5"},
		{2, LevelWarn, "2,4"},
		{10, LevelError, "4"},
		{0, LevelTrace, ""},
	}
	for _, tt := range tests {
		got, last := r.Tail(tt.n, tt.min)
		if texts(got) != tt.want || last != 6 {
			t.Errorf("Tail(%d, %v) = %q, last %d; want %q, last 6", tt.n, tt.min, texts(got), last, tt.want)
		}
	}
	// Tail 之后从 last 接着取，不重不漏。
	_, last := r.Tail(2, LevelTrace)
	fill(r, "6")
	if got, _ := r.After(last, 10); texts(got) != "6" {
		t.Errorf("After(Tail's last) = %q, want only the new line", texts(got))
	}
}

func TestRingCleansAndTruncates(t *testing.T) {
	r := NewRing(2, 1)
	r.Add(Entry{Text: "\x1b[31mred\x1b[0m"})
	r.Add(Entry{Text: strings.Repeat("z", MaxLineBytes+100)})
	got, _ := r.Tail(2, LevelTrace)
	if got[0].Text != "red" {
		t.Errorf("ANSI not stripped: %q", got[0].Text)
	}
	if len(got[1].Text) != MaxLineBytes {
		t.Errorf("long line kept %d bytes, want %d", len(got[1].Text), MaxLineBytes)
	}
	if got[0].Time.IsZero() {
		t.Error("zero Time not filled in")
	}
}

func TestRingResume(t *testing.T) {
	r := NewRing(3, 1)
	fill(r, "a", "b")
	other := NewRing(3, 1)
	tests := []struct {
		name string
		id   string
		want uint64
		ok   bool
	}{
		{"own id", r.ID(2), 2, true},
		{"older id", r.ID(1), 1, true},
		{"zero", r.ID(0), 0, true},
		{"not issued yet", r.ID(3), 0, false},
		{"another buffer (panel restarted)", other.ID(1), 0, false},
		{"garbage", "nope", 0, false},
		{"empty", "", 0, false},
		{"bad number", strings.Split(r.ID(1), "-")[0] + "-x", 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := r.Resume(tt.id)
			if got != tt.want || ok != tt.ok {
				t.Errorf("Resume(%q) = %d, %v; want %d, %v", tt.id, got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestRingSubscribe(t *testing.T) {
	r := NewRing(3, 2)
	wake1, cancel1, err := r.Subscribe()
	if err != nil {
		t.Fatal(err)
	}
	_, cancel2, err := r.Subscribe()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.Subscribe(); !errors.Is(err, ErrTooManySubscribers) {
		t.Fatalf("third Subscribe = %v, want ErrTooManySubscribers", err)
	}
	cancel2() // 取消即释放名额
	_, cancel3, err := r.Subscribe()
	if err != nil {
		t.Fatalf("Subscribe after cancel = %v", err)
	}
	defer cancel3()

	// 唤醒合并：没被取走之前再多的 Add 也只有一个。
	fill(r, "a", "b", "c")
	select {
	case <-wake1:
	default:
		t.Fatal("no wake-up after Add")
	}
	select {
	case <-wake1:
		t.Fatal("wake-ups were not coalesced")
	default:
	}

	r.Close()
	if _, ok := <-wake1; ok {
		t.Error("Close did not close the subscriber channel")
	}
	cancel1() // Close 之后再 cancel 不会重复关闭（panic）
	if _, _, err := r.Subscribe(); !errors.Is(err, ErrClosed) {
		t.Errorf("Subscribe after Close = %v, want ErrClosed", err)
	}
	fill(r, "d") // 关闭之后仍可写入
	if got, _ := r.Tail(1, LevelTrace); texts(got) != "d" {
		t.Errorf("Add after Close = %q", texts(got))
	}
}

// 订阅者一直不取唤醒、也不读：写入方照样不阻塞，订阅者回来时按序号取到还在的行，并知道丢了多少。
func TestRingSlowSubscriberDoesNotBlockWriters(t *testing.T) {
	r := NewRing(100, 1)
	wake, cancel, err := r.Subscribe()
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	done := make(chan struct{})
	go func() {
		for i := 0; i < 10000; i++ {
			r.Add(Entry{Text: "x"})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Add blocked on a subscriber that never reads")
	}
	<-wake
	got, missed := r.After(0, 1000)
	if missed != 9900 || len(got) != 100 || got[0].Seq != 9901 {
		t.Errorf("slow subscriber got %d lines from seq %d, missed %d; want 100 from 9901, missed 9900", len(got), got[0].Seq, missed)
	}
}

// 并发写与读（go test -race）：每个读者看到的序号严格递增、没有空洞（除非报告了 missed）。
func TestRingConcurrent(t *testing.T) {
	r := NewRing(64, 8)
	const writers, perWriter = 4, 2000
	var wg sync.WaitGroup
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < perWriter; i++ {
				r.Add(Entry{Level: LevelInfo, Text: "line"})
			}
		}()
	}
	stop := make(chan struct{})
	var readers sync.WaitGroup
	for i := 0; i < 4; i++ {
		readers.Add(1)
		go func() {
			defer readers.Done()
			wake, cancel, err := r.Subscribe()
			if err != nil {
				t.Error(err)
				return
			}
			defer cancel()
			var last uint64
			for {
				got, missed := r.After(last, 50)
				for _, e := range got {
					if e.Seq != last+missed+1 {
						t.Errorf("seq %d after %d (missed %d)", e.Seq, last, missed)
						return
					}
					last, missed = e.Seq, 0
				}
				if len(got) == 0 {
					select {
					case <-wake:
					case <-stop:
						return
					}
				}
			}
		}()
	}
	wg.Wait()
	close(stop)
	readers.Wait()
	if _, last := r.Tail(0, LevelTrace); last != writers*perWriter {
		t.Errorf("last seq = %d, want %d", last, writers*perWriter)
	}
}
