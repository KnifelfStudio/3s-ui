package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/auth"
	"github.com/KnifelfStudio/cantabox/internal/core"
	"github.com/KnifelfStudio/cantabox/internal/logbuf"
)

// LogService 是日志页需要的能力，由 app 实现：两个缓冲区在 app 里组装，改级别要同时碰设置、核心与面板的 LevelVar。
type LogService interface {
	Ring(source string) *logbuf.Ring // 认不出的来源返回 nil
	Levels(ctx context.Context) (panel, core logbuf.Level, err error)
	SetLevels(ctx context.Context, panel, core logbuf.Level) error
}

const (
	defaultLogTail = 200
	maxLogTail     = 1000
	// logBatch 是流里一次从缓冲区取的行数：落后很多时分批写，每批之后 Flush。
	logBatch = 500
	// logHeartbeat 是没有新日志时注释行（": ping"）的间隔，比常见反向代理 60 秒的空闲超时短得多。
	logHeartbeat = 20 * time.Second
	// logWriteTimeout 是每次写的期限：客户端不读了（TCP 窗口满）时这个连接在期限后被丢掉，占着的流名额随之释放。
	logWriteTimeout = 30 * time.Second
)

var panelLogLevels = []logbuf.Level{logbuf.LevelDebug, logbuf.LevelInfo, logbuf.LevelWarn, logbuf.LevelError}

type logEntryResponse struct {
	ID    string    `json:"id"`
	Seq   uint64    `json:"seq"`
	Time  time.Time `json:"time"`
	Level string    `json:"level"`
	Text  string    `json:"text"`
}

func newLogEntry(r *logbuf.Ring, e logbuf.Entry) logEntryResponse {
	return logEntryResponse{ID: r.ID(e.Seq), Seq: e.Seq, Time: e.Time, Level: e.Level.String(), Text: e.Text}
}

type logQuery struct {
	ring *logbuf.Ring
	min  logbuf.Level
	tail int
}

// parseLogQuery 读 source（core / panel）、level（只给不低于它的行，缺省全部）与 tail（回放的行数）。
func (s *server) parseLogQuery(r *http.Request) (logQuery, error) {
	q := r.URL.Query()
	lq := logQuery{ring: s.cfg.Logs.Ring(q.Get("source")), min: logbuf.LevelTrace, tail: defaultLogTail}
	if lq.ring == nil {
		return lq, &httpError{http.StatusBadRequest, "invalid_input", "source must be core or panel"}
	}
	if v := q.Get("level"); v != "" {
		l, err := logbuf.ParseLevel(v)
		if err != nil {
			return lq, err
		}
		lq.min = l
	}
	if v := q.Get("tail"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return lq, &httpError{http.StatusBadRequest, "invalid_input", "tail must be a non-negative integer"}
		}
		lq.tail = min(n, maxLogTail)
	}
	return lq, nil
}

// handleLogs 一次性返回最近的若干行（排障、脚本）。只认登录会话，理由见路由处。
func (s *server) handleLogs(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	q, err := s.parseLogQuery(r)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	entries, _ := q.ring.Tail(q.tail, q.min)
	out := make([]logEntryResponse, 0, len(entries))
	for _, e := range entries {
		out = append(out, newLogEntry(q.ring, e))
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"entries": out})
}

// handleLogStream 是 SSE：先回放最近的 tail 行，再推送新行。每行一个事件（id 是缓冲区给的事件 id，data 是 JSON），
// 带 Last-Event-ID 重连时从那一行之后接着发（不重不漏；中间被覆盖了的先发一个 missed 事件说明丢了几行）；
// 被级别过滤掉的行不发，但会补一个只有 id 的事件，让客户端的 Last-Event-ID 跟上，重连时不会把它们算成"丢了"。
// 没有新日志时每 logHeartbeat 发一行注释，免得代理把空闲连接断掉。
func (s *server) handleLogStream(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	q, err := s.parseLogQuery(r)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	wake, cancel, err := q.ring.Subscribe()
	switch {
	case errors.Is(err, logbuf.ErrTooManySubscribers):
		s.writeError(w, r, &httpError{http.StatusTooManyRequests, "too_many_streams", "too many log streams are open; close another log page first"})
		return
	case err != nil: // 面板正在关闭
		s.writeError(w, r, &httpError{http.StatusServiceUnavailable, "unavailable", "the panel is shutting down"})
		return
	}
	defer cancel()

	// 先订阅再定起点：起点之后写进来的行一定会唤醒我们，不会漏。
	var replay []logbuf.Entry
	last, resumed := q.ring.Resume(r.Header.Get("Last-Event-ID"))
	if !resumed {
		replay, last = q.ring.Tail(q.tail, q.min)
	}

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no") // nginx 一类的代理默认缓冲响应，SSE 就不"实时"了
	w.WriteHeader(http.StatusOK)

	st := &sseStream{w: w, rc: http.NewResponseController(w), ring: q.ring, min: q.min}
	if resumed {
		st.sent = last // 客户端已经有它
	}
	// 回放之后接着就是 last：它的 id 一定发出去（回放的最后一行不是它时补一个只有 id 的事件），
	// 否则还没收到新行就断线的客户端重连时会再回放一遍、显示重复的行。头部要立即发出，客户端才知道连上了。
	if err := st.write(replay, 0, last); err != nil || st.rc.Flush() != nil {
		return
	}
	st.follow(r.Context(), wake, last, logHeartbeat)
}

// follow 推送 last 之后的新行，直到 ctx 结束（客户端断开）、缓冲区关闭（面板在关闭）或写失败。
func (st *sseStream) follow(ctx context.Context, wake <-chan struct{}, last uint64, heartbeatEvery time.Duration) {
	heartbeat := time.NewTicker(heartbeatEvery)
	defer heartbeat.Stop()
	for {
		entries, missed := st.ring.After(last, logBatch)
		if len(entries) > 0 {
			last = entries[len(entries)-1].Seq
		}
		if err := st.write(entries, missed, last); err != nil {
			return
		}
		if len(entries) == logBatch {
			continue // 还有没取完的
		}
		select {
		case <-ctx.Done():
			return
		case _, ok := <-wake:
			if !ok {
				return
			}
		case <-heartbeat.C:
			if err := st.ping(); err != nil {
				return
			}
		}
	}
}

// sseStream 写 SSE 事件。每次写之前延长写期限，写完 Flush。
type sseStream struct {
	w    io.Writer
	rc   *http.ResponseController
	ring *logbuf.Ring
	min  logbuf.Level
	sent uint64 // 客户端最近收到的序号（它的 Last-Event-ID）
}

func (st *sseStream) write(entries []logbuf.Entry, missed, last uint64) error {
	if len(entries) == 0 && missed == 0 && last == st.sent {
		return nil
	}
	_ = st.rc.SetWriteDeadline(time.Now().Add(logWriteTimeout)) // 不支持时（测试里的 ResponseRecorder）忽略
	if missed > 0 {
		if _, err := fmt.Fprintf(st.w, "event: missed\ndata: {\"count\":%d}\n\n", missed); err != nil {
			return err
		}
	}
	for _, e := range entries {
		if e.Level < st.min {
			continue
		}
		data, err := json.Marshal(newLogEntry(st.ring, e)) // JSON 里没有换行，一个 data 字段就是一行
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(st.w, "id: %s\ndata: %s\n\n", st.ring.ID(e.Seq), data); err != nil {
			return err
		}
		st.sent = e.Seq
	}
	if last != st.sent {
		if _, err := fmt.Fprintf(st.w, "id: %s\n\n", st.ring.ID(last)); err != nil {
			return err
		}
		st.sent = last
	}
	return st.rc.Flush()
}

func (st *sseStream) ping() error {
	_ = st.rc.SetWriteDeadline(time.Now().Add(logWriteTimeout))
	if _, err := io.WriteString(st.w, ": ping\n\n"); err != nil {
		return err
	}
	return st.rc.Flush()
}

type logSettingsResponse struct {
	PanelLevel  string   `json:"panel_level"`
	CoreLevel   string   `json:"core_level"`
	PanelLevels []string `json:"panel_levels"` // 可选的值，从详细到简略
	CoreLevels  []string `json:"core_levels"`
}

func levelNames(ls []logbuf.Level) []string {
	out := make([]string, len(ls))
	for i, l := range ls {
		out[i] = l.String()
	}
	return out
}

func (s *server) writeLogSettings(w http.ResponseWriter, r *http.Request) {
	panel, coreLevel, err := s.cfg.Logs.Levels(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, logSettingsResponse{
		PanelLevel: panel.String(), CoreLevel: coreLevel.String(),
		PanelLevels: levelNames(panelLogLevels), CoreLevels: levelNames(core.LogLevels),
	})
}

func (s *server) handleGetLogSettings(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	s.writeLogSettings(w, r)
}

// handleUpdateLogSettings 整体替换两个级别。核心的级别变了会重启核心（见 LogService.SetLevels），错误与其他配置变更同一套。
func (s *server) handleUpdateLogSettings(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req struct {
		PanelLevel string `json:"panel_level"`
		CoreLevel  string `json:"core_level"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	panel, err := logbuf.ParseLevel(req.PanelLevel)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	coreLevel, err := logbuf.ParseLevel(req.CoreLevel)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	// 重启核心做到一半不能因为客户端断开而中止，与启停核心同理。
	if err := s.cfg.Logs.SetLevels(context.WithoutCancel(r.Context()), panel, coreLevel); err != nil {
		s.writeError(w, r, err)
		return
	}
	s.writeLogSettings(w, r)
}
