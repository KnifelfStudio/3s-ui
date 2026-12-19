package core

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/store"
)

// 这组测试守住 manager.go 开头写明的加锁顺序（SQLite 写锁 → sem）。
// 它保证的性质是：数据库与核心运行的配置永不分叉，哪怕 Start/Restart 与 Apply 交错。

const markerKey = "test.marker"

// markerFixture 的 Builder 从"传给它的 Querier"里读设置 test.marker 并据此生成配置，
// 所以配置内容就反映了 Builder 看到的是哪个数据库状态（已提交的，还是调用方事务里未提交的）。
type markerFixture struct {
	*fixture
	built chan string // Builder 每次看到的值
}

func newMarkerFixture(t *testing.T) *markerFixture {
	t.Helper()
	ctx := context.Background()
	f := newFixture(t, testHealth, nil)
	if err := store.NewSettings(f.db).Set(ctx, markerKey, "v1"); err != nil {
		t.Fatal(err)
	}
	mf := &markerFixture{fixture: f, built: make(chan string, 256)}
	f.mgr.opts.Builder = builderFunc(func(ctx context.Context, q store.Querier, _ Features) ([]byte, error) {
		v, err := store.NewSettings(q).Get(ctx, markerKey)
		if err != nil {
			return nil, err
		}
		select {
		case mf.built <- v:
		default:
		}
		return fakeConfig(fakeOpts{Marker: v}), nil
	})
	return mf
}

func (mf *markerFixture) committed() string {
	mf.t.Helper()
	v, err := store.NewSettings(mf.db).Get(context.Background(), markerKey)
	if err != nil {
		mf.t.Fatal(err)
	}
	return v
}

func drain[T any](ch chan T) {
	for {
		select {
		case <-ch:
		default:
			return
		}
	}
}

// spyDB 包住真实的 *store.DB，记录 WithTx 的调用并在每次调用时发信号。
type spyDB struct {
	*store.DB
	withTx  atomic.Int32
	entered chan struct{}
}

func newSpyDB(db *store.DB) *spyDB { return &spyDB{DB: db, entered: make(chan struct{}, 64)} }

func (s *spyDB) WithTx(ctx context.Context, fn func(store.Querier) error) error {
	s.withTx.Add(1)
	select {
	case s.entered <- struct{}{}:
	default:
	}
	return s.DB.WithTx(ctx, fn)
}

// 复现评审指出的交错：Apply 已经返回（释放了 sem），但调用方事务还没 COMMIT。
// 此时排队的 Start/Restart 若从连接池读库，读到的是 Apply 之前的快照，会把旧配置装回去，
// 随后事务提交新状态——数据库与运行配置悄悄分叉。
func TestStartRestartQueuedBehindApplyNeverInstallPreApplyState(t *testing.T) {
	tests := []struct {
		name      string
		stopFirst bool // 核心先被管理员停掉：此时 Apply 只写文件、不启动
		op        func(*Manager, context.Context) error
	}{
		{"Restart on a running core", false, (*Manager).Restart},
		{"Start on a stopped core", true, (*Manager).Start},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			f := newMarkerFixture(t)
			spy := newSpyDB(f.db)
			f.mgr.opts.DB = spy
			if err := f.mgr.Start(ctx); err != nil {
				t.Fatal(err)
			}
			if tt.stopFirst {
				if err := f.mgr.Stop(ctx); err != nil {
					t.Fatal(err)
				}
			}

			applied, release, txDone := make(chan error, 1), make(chan struct{}), make(chan error, 1)
			go func() {
				txDone <- f.db.WithTx(ctx, func(tx store.Querier) error {
					if err := store.NewSettings(tx).Set(ctx, markerKey, "v2"); err != nil {
						return err
					}
					err := f.mgr.Apply(ctx, tx)
					applied <- err
					<-release // 事务被拖在 Apply 返回之后、COMMIT 之前
					return err
				})
			}()
			if err := <-applied; err != nil {
				t.Fatalf("Apply: %v", err)
			}

			drain(f.built)
			drain(spy.entered)
			opDone := make(chan error, 1)
			go func() { opDone <- tt.op(f.mgr, ctx) }()
			// 等排队的操作"表态"：要么它去开自己的事务（修复后：随即在 BEGIN 上等我们的写锁），
			// 要么它已经读过库（有缺陷的实现：读的是提交前的快照）。之后才放行事务的 COMMIT。
			select {
			case <-spy.entered:
			case <-f.built:
			}
			close(release)
			if err := <-txDone; err != nil {
				t.Fatalf("transaction: %v", err)
			}
			if err := <-opDone; err != nil {
				t.Fatalf("queued operation: %v", err)
			}

			want := string(fakeConfig(fakeOpts{Marker: "v2"}))
			if got := f.committed(); got != "v2" {
				t.Fatalf("committed marker = %q, want v2", got)
			}
			if got := string(f.file(liveName)); got != want {
				t.Errorf("live config = %s, want the committed state %s (the pre-Apply state was installed over it)", got, want)
			}
			if st := f.mgr.Status(ctx); st.State != StateRunning || f.lastMarker() != "v2" {
				t.Errorf("status %+v running marker %q, want the committed state v2 running", st, f.lastMarker())
			}
		})
	}
}

// Start/Restart 在调用方事务之外也能用：它们自己开事务（拿写锁）；Stop 不读库，Status 只经连接池读设置，两者都不开事务。
func TestStartRestartOpenTheirOwnTransaction(t *testing.T) {
	ctx := context.Background()
	f := newMarkerFixture(t)
	spy := newSpyDB(f.db)
	f.mgr.opts.DB = spy

	steps := []struct {
		name     string
		do       func() error
		wantTxs  int32 // 累计的 WithTx 次数
		wantMark string
	}{
		{"Start from stopped", func() error { return f.mgr.Start(ctx) }, 1, "v1"},
		{"Start while running", func() error { return f.mgr.Start(ctx) }, 2, "v1"},
		{"Status", func() error { f.mgr.Status(ctx); return nil }, 2, "v1"},
		{"Stop", func() error { return f.mgr.Stop(ctx) }, 2, "v1"},
		{"Restart from stopped", func() error { return f.mgr.Restart(ctx) }, 3, "v1"},
		{"Restart while running", func() error { return f.mgr.Restart(ctx) }, 4, "v1"},
	}
	for _, s := range steps {
		if err := s.do(); err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		if got := spy.withTx.Load(); got != s.wantTxs {
			t.Fatalf("after %s: %d WithTx calls, want %d", s.name, got, s.wantTxs)
		}
	}
	if st := f.mgr.Status(ctx); st.State != StateRunning || f.lastMarker() != "v1" {
		t.Errorf("status %+v marker %q, want v1 running", st, f.lastMarker())
	}
}

// 各种操作并发交错也不会死锁，并且结束后磁盘上的配置恰好是已提交数据库状态对应的那份。
func TestConcurrentLifecycleOperationsDoNotDeadlock(t *testing.T) {
	ctx := context.Background()
	f := newMarkerFixture(t)
	if err := f.mgr.Start(ctx); err != nil {
		t.Fatal(err)
	}

	errs := make(chan error, 64)
	var wg sync.WaitGroup
	run := func(name string, fn func() error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := fn(); err != nil && !strings.Contains(err.Error(), "database is locked") {
				// 写事务排队超过 busy_timeout 是竞争的正常结果（race 版假核心启动慢）；其它错误都不该有。
				errs <- fmt.Errorf("%s: %w", name, err)
			}
		}()
	}
	for i := range 2 {
		v := fmt.Sprintf("a%d", i)
		run("Apply "+v, func() error {
			return f.db.WithTx(ctx, func(tx store.Querier) error {
				if err := store.NewSettings(tx).Set(ctx, markerKey, v); err != nil {
					return err
				}
				return f.mgr.Apply(ctx, tx)
			})
		})
		run("Restart", func() error { return f.mgr.Restart(ctx) })
		run("Start", func() error { return f.mgr.Start(ctx) })
		run("Stop", func() error { return f.mgr.Stop(ctx) })
		run("Status", func() error { f.mgr.Status(ctx); return nil })
	}

	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(90 * time.Second): // 只是死锁探测器；正常情况下几秒内结束
		t.Fatal("operations did not finish: lock-order deadlock")
	}
	close(errs)
	for err := range errs {
		t.Error(err)
	}

	want := string(fakeConfig(fakeOpts{Marker: f.committed()}))
	if got := string(f.file(liveName)); got != want {
		t.Errorf("live config = %s, want %s (the database and the on-disk config diverged)", got, want)
	}
}
