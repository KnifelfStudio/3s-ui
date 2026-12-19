package core

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/logbuf"
)

// readyMarker 是 sing-box 完成启动后打印的日志行（INFO 级，无入站时也有；1.14.4 实测）。
// 启动失败（端口被占、配置项不可用）一律在这行之前以 FATAL 退出，所以"看到这行且进程还活着"就是启动成功。
// 它依赖日志级别不高于 info，所以 log.level 只许 trace/debug/info（见 LogLevels）；核心升级若改了措辞，就会表现为"不就绪"，
// 在应用配置或升级时立即暴露，而不是悄悄放过。
const readyMarker = "sing-box started"

// readyLine 匹配完整的就绪行 "… sing-box started (0.00s)"。比单纯包含子串严格：
// 管理员给入站起的名字、标签也会出现在日志里，不能因为它们碰巧含有这几个词就被当成就绪。
var readyLine = regexp.MustCompile(regexp.QuoteMeta(readyMarker) + `\s+\(\d+(?:\.\d+)?s\)\s*$`)

// State 是核心进程的状态。StateNotInstalled 由 Manager 根据二进制是否存在推导，Supervisor 不会产生它。
type State string

const (
	StateNotInstalled State = "not_installed"
	StateStopped      State = "stopped"
	StateStarting     State = "starting" // 已拉起但还没就绪，或崩溃后正在等待重启
	StateRunning      State = "running"
	StateFailed       State = "failed" // 崩溃重启次数用尽，或无法拉起；等待显式启动
)

var (
	ErrNotRunning     = errors.New("core is not running")
	ErrAlreadyRunning = errors.New("core is already running")
)

// StartupError 表示核心没能进入健康状态：启动即退出、就绪前退出、就绪后很快退出，或在限定时间内没有就绪。
type StartupError struct {
	Reason string
	Err    error // 因 context 取消/超时而中止时的原因，供 errors.Is 判断
}

func (e *StartupError) Error() string { return "sing-box did not become healthy: " + e.Reason }
func (e *StartupError) Unwrap() error { return e.Err }

// Spec 描述怎么拉起核心。Supervisor 在自动重启时复用同一份。
type Spec struct {
	Binary string
	Args   []string
	Dir    string // 工作目录。Binary 与 Dir 都应是绝对路径：设了 Dir 之后，相对的 Binary 会相对于 Dir 解析
}

// ProcStatus 是进程层面的状态快照。
type ProcStatus struct {
	State    State
	PID      int           // 进程不在运行时为 0
	Uptime   time.Duration // 仅 running 时有意义
	Restarts int           // 自上次显式启动以来的自动重启次数
	LastExit string        // 最近一次非预期退出的原因（含核心的最后一行输出）；从未崩溃为空
}

// SupervisorConfig 里的零值都有合理默认。Now 与 Sleep 可注入，测试用它们推进时间而不真的等待。
type SupervisorConfig struct {
	Log       *slog.Logger
	Restart   RestartPolicy
	StopGrace time.Duration // 优雅停止的等待上限，超过则强杀整个进程组
	Now       func() time.Time
	Sleep     func(ctx context.Context, d time.Duration) error // 重启前的退避等待
	// Logs 收核心的输出（日志页读它），跨多次重启保留；nil 时自己建一个（defaultLogLines 行）。
	Logs *logbuf.Ring
	// OnExit 在核心意外退出之后调用（Stop 造成的退出不算），供告警：gaveUp 为真表示重启次数用尽、已转为 failed。
	// 在监督协程里、不持锁地同步调用，必须立即返回（通知模块只把事件放进队列）。可以为 nil。
	OnExit func(reason string, gaveUp bool)
	// OnLine 收到核心输出的每一行（已去掉 sing-box 的时间与级别前缀、已清洗，与日志页看到的相同），
	// 在读输出的协程里同步调用，必须很快返回：慢了核心的输出管道会写满、核心随之卡住。在线连接靠它认出用户（见 ConnUsers）。可以为 nil。
	OnLine func(line string)
}

const defaultStopGrace = 3 * time.Second

// 核心输出缓冲区的缺省大小：行数有界、单行有界（logbuf.MaxLineBytes），sing-box 在 debug 级别下日志量很大，
// 没有上限的缓冲区会随运行时间无限增长。日志页同时打开的流也有上限。
const (
	defaultLogLines   = 2000
	defaultLogStreams = 10
)

// run 是核心进程的一次运行。
type run struct {
	pid        int
	ready      chan struct{} // 看到 readyMarker 时关闭
	readyOnce  sync.Once
	done       chan struct{} // 进程已退出、输出已读完时关闭
	last       string        // 最后一行非空输出，由读输出的 goroutine 写，done 之后才可读
	exitReason string        // done 之后才可读
}

func (r *run) markReady() { r.readyOnce.Do(func() { close(r.ready) }) }

func (r *run) exited() bool {
	select {
	case <-r.done:
		return true
	default:
		return false
	}
}

// Supervisor 在 os/exec 之上管理核心进程：启动、停止、崩溃后限频自动重启、捕获输出。
// 每次显式 Start 起一个监督 goroutine，直到 Stop 或重启次数用尽才结束；因此 Stop 返回之后
// 不会留下 goroutine 或子进程。
type Supervisor struct {
	cfg  SupervisorConfig
	logs *logbuf.Ring

	mu        sync.Mutex
	state     State
	cur       *run // 最近一次拉起的进程；进程已退出（等待重启中）时它是已结束的
	startedAt time.Time
	restarts  int
	lastExit  string
	history   []time.Time        // 窗口内的自动重启时间
	cancel    context.CancelFunc // 非 nil 表示监督 goroutine 在运行
	loopDone  chan struct{}
}

func NewSupervisor(cfg SupervisorConfig) *Supervisor {
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if cfg.Restart == (RestartPolicy{}) {
		cfg.Restart = defaultRestartPolicy
	}
	if cfg.StopGrace == 0 {
		cfg.StopGrace = defaultStopGrace
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Sleep == nil {
		cfg.Sleep = sleepCtx
	}
	if cfg.Logs == nil {
		cfg.Logs = logbuf.NewRing(defaultLogLines, defaultLogStreams)
	}
	return &Supervisor{cfg: cfg, logs: cfg.Logs, state: StateStopped}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Start 拉起进程并立刻返回（不等待就绪，见 WaitReady）。已在监督中则返回 ErrAlreadyRunning。
// 进程的生命周期不属于任何请求，所以监督用自己的根 context，只由 Stop 结束。
func (s *Supervisor) Start(spec Spec) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		return ErrAlreadyRunning
	}
	r, err := s.spawnLocked(spec)
	if err != nil {
		s.state, s.lastExit = StateFailed, err.Error()
		return fmt.Errorf("start %s: %w", spec.Binary, err)
	}
	s.restarts, s.history, s.lastExit = 0, nil, ""
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel, s.loopDone = cancel, make(chan struct{})
	go s.supervise(ctx, spec, r, s.loopDone)
	return nil
}

// Stop 先请求进程优雅退出，超过 StopGrace（或 ctx 结束）就杀掉整个进程组，返回时进程已经消失。
// 没有在监督时是空操作（failed 状态会被清成 stopped）。
func (s *Supervisor) Stop(ctx context.Context) error {
	s.mu.Lock()
	cancel, loopDone := s.cancel, s.loopDone
	if cancel == nil {
		if s.state == StateFailed {
			s.state = StateStopped
		}
		s.mu.Unlock()
		return nil
	}
	s.mu.Unlock()

	// 必须先 cancel 再读 cur：监督 goroutine 在持锁时检查 ctx 才会拉起新进程，
	// 所以 cancel 之后读到的 cur 就是最后一个会存在的进程，不会漏杀。
	cancel()
	s.mu.Lock()
	r := s.cur
	s.mu.Unlock()

	if !r.exited() {
		terminate(r.pid)
		t := time.NewTimer(s.cfg.StopGrace)
		defer t.Stop()
		select {
		case <-r.done:
		case <-t.C:
		case <-ctx.Done():
		}
		if !r.exited() {
			killGroup(r.pid)
			<-r.done // SIGKILL 不可忽略，很快就会返回
		}
	}
	<-loopDone
	return nil
}

// WaitReady 等到核心健康：打印了就绪标志，并且之后至少又存活了 settle。
// 进程先退出、ctx 先结束都算失败，返回 *StartupError。settle 用来抓住"刚就绪就崩"的情形，
// 代价是每次应用配置多等这么久（期间持有数据库写锁，所以要取得很短）。
func (s *Supervisor) WaitReady(ctx context.Context, settle time.Duration) error {
	s.mu.Lock()
	r := s.cur
	s.mu.Unlock()
	if r == nil {
		return ErrNotRunning
	}

	select {
	case <-r.ready:
	case <-r.done:
	case <-ctx.Done():
		return s.notReady(fmt.Sprintf("no ready signal: %v", ctx.Err()), ctx.Err())
	}
	if settle > 0 && !r.exited() {
		t := time.NewTimer(settle)
		defer t.Stop()
		select {
		case <-r.done:
		case <-t.C:
		case <-ctx.Done():
			return s.notReady(fmt.Sprintf("interrupted while settling: %v", ctx.Err()), ctx.Err())
		}
	}
	// 就绪标志和退出可能同时到达，以"已退出"为准。done 关闭意味着 watch 已写好 exitReason。
	if r.exited() {
		return &StartupError{Reason: r.exitReason}
	}
	return nil
}

func (s *Supervisor) notReady(reason string, err error) error {
	if tail := s.tail(3); tail != "" {
		reason += "; output: " + tail
	}
	return &StartupError{Reason: reason, Err: err}
}

func (s *Supervisor) tail(n int) string {
	entries, _ := s.logs.Tail(n, logbuf.LevelTrace)
	return strings.Join(entryTexts(entries), " | ")
}

func entryTexts(entries []logbuf.Entry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Text
	}
	return out
}

// Status 返回当前状态快照。
func (s *Supervisor) Status() ProcStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := ProcStatus{State: s.state, Restarts: s.restarts, LastExit: s.lastExit}
	if s.cur != nil && !s.cur.exited() {
		st.PID = s.cur.pid
		if s.state == StateRunning {
			st.Uptime = s.cfg.Now().Sub(s.startedAt)
		}
	}
	return st
}

// Logs 返回缓冲区里的核心输出（旧到新，不含 sing-box 的时间与级别前缀）。日志页直接读 SupervisorConfig.Logs。
func (s *Supervisor) Logs() []string {
	entries, _ := s.logs.Tail(math.MaxInt, logbuf.LevelTrace)
	return entryTexts(entries)
}

// supervise 等待进程退出并决定重启还是放弃，直到 ctx 被取消（Stop）或次数用尽。
func (s *Supervisor) supervise(ctx context.Context, spec Spec, r *run, done chan<- struct{}) {
	defer close(done)
	for {
		<-r.done

		s.mu.Lock()
		if ctx.Err() != nil {
			s.endLocked(StateStopped)
			s.mu.Unlock()
			return
		}
		s.lastExit = r.exitReason
		recent, delay, ok := s.cfg.Restart.next(s.history, s.cfg.Now())
		s.history = recent
		if !ok {
			s.lastExit = fmt.Sprintf("%s (giving up: more than %d restarts within %s)", r.exitReason, s.cfg.Restart.Max, s.cfg.Restart.Window)
			s.cfg.Log.Error("sing-box keeps crashing, not restarting again", "reason", r.exitReason)
			s.endLocked(StateFailed)
			reason := s.lastExit
			s.mu.Unlock()
			s.exited(reason, true)
			return
		}
		s.state = StateStarting
		s.cfg.Log.Warn("sing-box exited unexpectedly, restarting", "reason", r.exitReason, "in", delay)
		s.mu.Unlock()
		s.exited(r.exitReason, false)

		if err := s.cfg.Sleep(ctx, delay); err != nil {
			s.mu.Lock()
			s.endLocked(StateStopped)
			s.mu.Unlock()
			return
		}

		s.mu.Lock()
		if ctx.Err() != nil {
			s.endLocked(StateStopped)
			s.mu.Unlock()
			return
		}
		s.history = append(s.history, s.cfg.Now())
		s.restarts++
		nr, err := s.spawnLocked(spec)
		if err != nil {
			// 拉起失败（二进制被删了、权限变了）当作一次立即退出：同样走退避和次数上限。
			nr = &run{done: make(chan struct{}), exitReason: err.Error()}
			close(nr.done)
			s.cur = nr
		}
		r = nr
		s.mu.Unlock()
	}
}

func (s *Supervisor) exited(reason string, gaveUp bool) {
	if s.cfg.OnExit != nil {
		s.cfg.OnExit(reason, gaveUp)
	}
}

// endLocked 结束监督：之后只有显式 Start 才会再拉起进程。
func (s *Supervisor) endLocked(final State) {
	s.state = final
	s.cancel, s.loopDone = nil, nil
}

// spawnLocked 拉起一个新进程并开始读它的输出。
func (s *Supervisor) spawnLocked(spec Spec) (*run, error) {
	// stdout 与 stderr 合并进同一根管道：日志本来就是两路混在一起看的，合并后顺序也不会乱。
	pr, pw, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(spec.Binary, spec.Args...)
	cmd.Dir = spec.Dir
	cmd.Env = childEnv()
	cmd.Stdout, cmd.Stderr = pw, pw
	setProcessGroup(cmd)
	err = cmd.Start()
	_ = pw.Close() // 父进程这一端不再需要；子进程退出后读端才会 EOF
	if err != nil {
		_ = pr.Close()
		return nil, err
	}

	r := &run{pid: cmd.Process.Pid, ready: make(chan struct{}), done: make(chan struct{})}
	s.cur, s.state, s.startedAt = r, StateStarting, s.cfg.Now()
	s.cfg.Log.Info("sing-box started by supervisor", "pid", r.pid)
	pumped := make(chan struct{})
	go s.pump(r, pr, pumped)
	go s.watch(r, cmd, pumped)
	return r, nil
}

// pump 把进程输出逐行写进环形缓冲区，并识别就绪标志。
func (s *Supervisor) pump(r *run, pr *os.File, done chan<- struct{}) {
	defer close(done)
	defer pr.Close()

	br := bufio.NewReaderSize(pr, logbuf.MaxLineBytes)
	var line []byte
	level := logbuf.LevelInfo // 没有级别前缀的行（panic 的堆栈、续行）沿用上一行的级别
	for {
		chunk, isPrefix, err := br.ReadLine()
		if err != nil {
			return
		}
		// 超长行只保留开头，但必须读完，否则管道写满后核心会被阻塞。
		if room := logbuf.MaxLineBytes - len(line); room > 0 {
			line = append(line, chunk[:min(room, len(chunk))]...)
		}
		if isPrefix {
			continue
		}
		text := string(line)
		line = line[:0]
		var msg string
		level, msg = parseLogLine(logbuf.Clean(text), level)
		s.logs.Add(logbuf.Entry{Level: level, Text: msg})
		if s.cfg.OnLine != nil {
			s.cfg.OnLine(msg)
		}
		if strings.TrimSpace(text) != "" {
			r.last = text
		}
		if readyLine.MatchString(text) {
			// 先置状态再放行 WaitReady：反过来的话，WaitReady 的调用方被唤醒后读 Status 可能还看到 starting。
			s.setRunning(r)
			r.markReady()
		}
	}
}

func (s *Supervisor) setRunning(r *run) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cur == r && s.state == StateStarting {
		s.state = StateRunning
	}
}

// watch 回收进程，并清理它留在进程组里的残余。
func (s *Supervisor) watch(r *run, cmd *exec.Cmd, pumped <-chan struct{}) {
	err := cmd.Wait()
	// 组长退出后，同组的子进程不能继续存活（它们还握着输出管道，也会占着端口）。
	killGroup(r.pid)
	<-pumped // 先把输出读完，退出原因里才有核心最后说的话
	r.exitReason = describeExit(err, r.last)
	close(r.done)
}

// logPrefix 匹配 sing-box 日志行的开头：开着时间戳（Builder 总是开）时是 "+0800 2026-11-22 00:00:55 INFO …"，
// 关着时是 "INFO[0000] …"。连接日志在级别之后还有 "[1370520307 0ms]"，那是消息的一部分，不在这里吃掉。
var logPrefix = regexp.MustCompile(`^(?:[+-]\d{4} \d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2} )?(TRACE|DEBUG|INFO|WARN|ERROR|FATAL|PANIC)(?:\[\d+\])?(?: |$)`)

var coreLevels = map[string]logbuf.Level{
	"TRACE": logbuf.LevelTrace, "DEBUG": logbuf.LevelDebug, "INFO": logbuf.LevelInfo, "WARN": logbuf.LevelWarn,
	"ERROR": logbuf.LevelError, "FATAL": logbuf.LevelError, "PANIC": logbuf.LevelError,
}

// parseLogLine 取出一行核心输出的级别，并去掉 sing-box 自己的时间与级别前缀（日志页按 Entry 的时间与级别显示，
// 留着就重复了）。认不出前缀的行原样保留、沿用 prev 的级别。
func parseLogLine(line string, prev logbuf.Level) (logbuf.Level, string) {
	m := logPrefix.FindStringSubmatch(line)
	if m == nil {
		return prev, line
	}
	return coreLevels[m[1]], line[len(m[0]):]
}

func describeExit(err error, last string) string {
	reason := "exited with status 0"
	if err != nil {
		reason = err.Error() // "exit status 1"、"signal: killed"
	}
	// 进程自己选择退出时，它的最后一句话（FATAL 原因）就是线索；被信号杀死时最后一行只是无关的普通日志，会误导人。
	var exitErr *exec.ExitError
	if last != "" && !(errors.As(err, &exitErr) && !exitErr.Exited()) {
		reason += ": " + last
	}
	return reason
}

// childEnv 是核心进程的环境变量：只给它运行需要的几个，不把面板的环境（PANEL_*、将来可能放进去的凭据）整个交出去。
// TZ 与 LANG 影响日志时间与区域；ENABLE_DEPRECATED_* 是 sing-box 自己的开关，管理员在面板的环境里设了就要带上。
func childEnv() []string {
	var env []string
	for _, k := range []string{"PATH", "TZ", "LANG", "ZONEINFO", "SSL_CERT_FILE", "SSL_CERT_DIR"} {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "ENABLE_DEPRECATED_") {
			env = append(env, kv)
		}
	}
	return env
}
