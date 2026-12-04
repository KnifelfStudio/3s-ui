// Package logbuf 是日志页的缓冲：容量固定、带单调递增序号的环形缓冲区，订阅者的唤醒，
// 以及把面板自己的 slog 日志同时写进缓冲区的 Handler。sing-box 的输出与面板日志各用一个 Ring。
//
// 写入永远不阻塞：订阅者只收到"有新内容了"的唤醒（容量 1 的通道，满了就合并），
// 内容由它自己按序号从缓冲区取。跟不上的订阅者因此不会拖住写入方（核心的输出管道、slog 的调用方），
// 也不需要为它另存一份：落后超过缓冲区容量时，被覆盖的那些行只能告诉它"丢了多少"。
package logbuf

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrTooManySubscribers = errors.New("too many log streams are open")
	ErrClosed             = errors.New("the log buffer is closed")
)

// Entry 是一行日志。Seq 由 Ring 分配，从 1 开始逐条加一，同一个 Ring 内不重复、不跳号。
type Entry struct {
	Seq   uint64
	Time  time.Time
	Level Level
	Text  string // 不含时间与级别；已清洗（见 Clean）
}

// Ring 是有界的日志缓冲区，并发安全。内存上限约为容量 × MaxLineBytes。
type Ring struct {
	epoch   string // 每个 Ring 随机一个，事件 id 带着它：面板重启后旧页面带回来的序号不会被误当成新缓冲区里的
	maxSubs int

	mu     sync.Mutex
	buf    []Entry
	next   uint64 // 下一条的序号
	subs   map[chan struct{}]struct{}
	closed bool
}

// NewRing 返回保存最近 capacity 行、同时至多 maxSubs 个订阅者的缓冲区。
func NewRing(capacity, maxSubs int) *Ring {
	var b [4]byte
	_, _ = rand.Read(b[:]) // crypto/rand 在受支持的平台上不会失败
	return &Ring{epoch: hex.EncodeToString(b[:]), maxSubs: maxSubs, buf: make([]Entry, max(capacity, 1)), next: 1, subs: map[chan struct{}]struct{}{}}
}

// Add 追加一行并唤醒订阅者，缓冲区满时覆盖最旧的一行。Seq 由这里分配，Time 为零时取当前时间。
func (r *Ring) Add(e Entry) {
	e.Text = Clean(e.Text)
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	e.Seq = r.next
	r.buf[r.index(e.Seq)] = e
	r.next++
	for ch := range r.subs {
		select {
		case ch <- struct{}{}:
		default: // 已有一个没取走的唤醒，合并
		}
	}
}

func (r *Ring) index(seq uint64) uint64 { return (seq - 1) % uint64(len(r.buf)) }

// first 是缓冲区里最旧一条的序号；空时等于 next。
func (r *Ring) first() uint64 {
	if n := uint64(len(r.buf)); r.next-1 > n {
		return r.next - n
	}
	return 1
}

// After 返回序号大于 seq 的条目（旧到新，至多 limit 条），以及紧接 seq 之后、已被覆盖而再也给不出的条数。
func (r *Ring) After(seq uint64, limit int) (entries []Entry, missed uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	from := seq + 1
	if f := r.first(); from < f {
		missed, from = f-from, f
	}
	for s := from; s < r.next && len(entries) < limit; s++ {
		entries = append(entries, r.buf[r.index(s)])
	}
	return entries, missed
}

// Tail 返回最近的至多 n 条级别不低于 min 的条目（旧到新），以及此刻最新一条的序号：
// 之后从 After(last) 接着取，与这次的结果不重不漏。
func (r *Ring) Tail(n int, min Level) (entries []Entry, last uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	last = r.next - 1
	for s := last; s >= r.first() && len(entries) < n; s-- { // first() 至少是 1，s 不会绕回
		if e := r.buf[r.index(s)]; e.Level >= min {
			entries = append(entries, e)
		}
	}
	for i, j := 0, len(entries)-1; i < j; i, j = i+1, j-1 {
		entries[i], entries[j] = entries[j], entries[i]
	}
	return entries, last
}

// Subscribe 登记一个订阅者：每次 Add 之后返回的通道里会有一个唤醒（多次合并成一个），Close 时它被关闭。
// 用完必须调用 cancel；超过上限返回 ErrTooManySubscribers。
func (r *Ring) Subscribe() (wake <-chan struct{}, cancel func(), err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, nil, ErrClosed
	}
	if len(r.subs) >= r.maxSubs {
		return nil, nil, ErrTooManySubscribers
	}
	ch := make(chan struct{}, 1)
	r.subs[ch] = struct{}{}
	return ch, func() {
		r.mu.Lock()
		delete(r.subs, ch) // Close 已经删掉并关闭过时是空操作，不会重复关闭
		r.mu.Unlock()
	}, nil
}

// Close 关闭所有订阅者的通道并拒绝新的订阅，面板关闭时用它结束长连接（否则 http.Server.Shutdown 要等它们超时）。
// 之后 Add 照常可用：关闭过程中的日志仍然要记。
func (r *Ring) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	for ch := range r.subs {
		close(ch)
		delete(r.subs, ch)
	}
}

// ID 是序号对应的事件 id（SSE 的 id 字段，客户端断线重连时经 Last-Event-ID 带回来）。
func (r *Ring) ID(seq uint64) string { return r.epoch + "-" + strconv.FormatUint(seq, 10) }

// Resume 把客户端带回来的事件 id 换回序号。不是这个缓冲区发出的（面板重启过、格式不对、序号还没出现）时 ok 为 false，
// 调用方应当按新连接处理（回放最近的若干行）。
func (r *Ring) Resume(id string) (seq uint64, ok bool) {
	epoch, s, found := strings.Cut(id, "-")
	if !found || epoch != r.epoch {
		return 0, false
	}
	seq, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if seq >= r.next {
		return 0, false
	}
	return seq, true
}
