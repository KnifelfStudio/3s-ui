// Package tgbot 是面板的 Telegram Bot：白名单里的管理员在与 Bot 的私聊里查询服务器、核心与用户流量，并停用、启用用户
// （要用一次性确认码再确认一次）。除此之外它什么也做不了：不重启核心、不碰凭据、订阅、设置。
//
// 收消息用长轮询 getUpdates，是面板主动连出去的，不用 webhook：webhook 要另开一个
// Telegram 能访问的公网 HTTPS 入口，多一个要防的端点。Bot Token 复用通知通道保存的那一个（同一个机器人，
// 只在一处保存），HTTP 这一层与通知共用 internal/telegram。
package tgbot

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/faillog"
	"github.com/KnifelfStudio/cantabox/internal/sysinfo"
	"github.com/KnifelfStudio/cantabox/internal/telegram"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

// Store 读写设置，由 store.TgBot 实现。
type Store interface {
	Settings(ctx context.Context) (Settings, bool, error) // 没保存过时 ok 为 false
	SaveSettings(ctx context.Context, s Settings) error
}

// Users 是 Bot 对用户的全部要求，由 *user.Service 实现。启停与网页走同一条路径：同一事务里改库并应用到 sing-box。
type Users interface {
	List(ctx context.Context) ([]user.User, error) // Used 与 State 已算好
	SetEnabled(ctx context.Context, id int64, enabled bool) (user.User, error)
}

// System 是服务器状态的缓存快照，由 *sysinfo.Sampler 实现（只读缓存，不触发采样）。
type System interface {
	Snapshot() (sysinfo.Snapshot, error)
}

// Core 是核心的状态，app 从 core.Manager 的状态转过来。tgbot 不引用 core：core 依赖 store，而 store 要实现这里的 Store。
type Core interface {
	Status(ctx context.Context) CoreStatus
}

// CoreStatus 是核心状态里 Bot 要显示的部分。
type CoreStatus struct {
	State     string // 与 core.State 的取值相同：running、starting、stopped、failed、not_installed
	Version   string // 空串表示没探测到
	Uptime    time.Duration
	Restarts  int
	LastError string
	Stats     bool // 核心带 with_v2ray_api，按用户的流量统计可用
}

// Config 是 Service 的依赖。
type Config struct {
	Store Store
	// Token 返回通知通道里保存的 Bot Token；没有时返回 ErrNoToken。每一轮轮询都重新取：通知里换了 Token，Bot 跟着换。
	Token  func(ctx context.Context) (string, error)
	Users  Users
	System System
	Core   Core
	API    string // Bot API 基址，缺省 telegram.API（本机联调换成回环地址上的假服务，见 config 的 PANEL_TELEGRAM_API）
	Log    *slog.Logger
	Now    func() time.Time // 缺省 time.Now
	Loc    *time.Location   // 回复里时间的时区，缺省本地时区
}

const (
	pollTimeout  = 25 * time.Second // 长轮询让 Telegram 至多等多久才回
	minBackoff   = time.Second
	maxBackoff   = time.Minute
	idleRecheck  = time.Minute // 没在轮询时多久重看一次：通知里保存了 Token 不会告诉这里
	replyTimeout = time.Minute // 一条回复，含重试
	// 白名单外的私聊只记 Debug 日志，同一个 chat 每 strangerEvery 至多一条；记过的 chat 至多 maxStrangers 个，满了清空重来。
	strangerEvery = 10 * time.Minute
	maxStrangers  = 256
)

// Service 保存设置并运行 Bot。
type Service struct {
	cfg     Config
	bot     *bot
	changed chan struct{} // 设置保存了：打断长轮询、结束等待，按新设置重新判断
	saveMu  sync.Mutex    // 串行化设置的读改写

	mu       sync.Mutex // 保护 status、rejected
	status   Status
	rejected string // Telegram 拒绝过的 Token：不再拿它轮询，直到通知里换了 Token 或这里重新保存

	// 以下只在 Run 的协程里用。
	strangers map[int64]time.Time
	pollFail  *faillog.Reporter
	sendFail  *faillog.Reporter

	// 时间参数，测试换成短的。
	pollTimeout, minBackoff, maxBackoff, idle time.Duration
}

// NewService 校验依赖并返回 Service。
func NewService(cfg Config) (*Service, error) {
	if cfg.Store == nil || cfg.Token == nil || cfg.Users == nil || cfg.System == nil || cfg.Core == nil || cfg.Log == nil {
		return nil, errors.New("tgbot: Store, Token, Users, System, Core and Log are required")
	}
	if cfg.API == "" {
		cfg.API = telegram.API
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Loc == nil {
		cfg.Loc = time.Local
	}
	return &Service{
		cfg:     cfg,
		bot:     &bot{users: cfg.Users, system: cfg.System, core: cfg.Core, now: cfg.Now, loc: cfg.Loc, code: newCode, log: cfg.Log, limit: limiter{}, confirms: confirms{}},
		changed: make(chan struct{}, 1),
		status:  Status{State: StateStarting},

		strangers: map[int64]time.Time{},
		pollFail:  faillog.New(cfg.Log, "telegram bot: polling failed", "telegram bot: polling works again"),
		sendFail:  faillog.New(cfg.Log, "telegram bot: reply failed", "telegram bot: replies are delivered again"),

		pollTimeout: pollTimeout, minBackoff: minBackoff, maxBackoff: maxBackoff, idle: idleRecheck,
	}, nil
}

// Get 返回设置与运行状态。没有 Token 的值，只有"是否可用"。
func (s *Service) Get(ctx context.Context) (View, error) {
	st, _, err := s.cfg.Store.Settings(ctx)
	if err != nil {
		return View{}, err
	}
	_, terr := s.cfg.Token(ctx)
	if terr != nil && !errors.Is(terr, ErrNoToken) {
		return View{}, terr
	}
	v := View{Settings: st, TokenReady: terr == nil}
	if v.AllowedChatIDs == nil {
		v.AllowedChatIDs = []int64{}
	}
	s.mu.Lock()
	v.Status = s.status
	s.mu.Unlock()
	if !st.Enabled {
		v.Status.State = StateOff
	}
	return v, nil
}

// Update 整体替换设置，保存即生效。顺序：校验（400，含"通知里还没有 Token"）→ 保存。
// 原样再保存一次也有用：Token 被 Telegram 拒绝而停下的轮询会重试一次。
func (s *Service) Update(ctx context.Context, in Input) (View, error) {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	ids, err := normalizeIDs(in.AllowedChatIDs)
	if err != nil {
		return View{}, err
	}
	if in.Enabled && len(ids) == 0 {
		return View{}, &InputError{Msg: "add at least one allowed chat id before enabling the bot"}
	}
	if in.Enabled {
		if _, err := s.cfg.Token(ctx); err != nil {
			return View{}, err
		}
	}
	next := Settings{Enabled: in.Enabled, AllowedChatIDs: ids}
	if err := s.cfg.Store.SaveSettings(ctx, next); err != nil {
		return View{}, err
	}
	s.mu.Lock()
	s.rejected = ""
	if next.Enabled && s.status.State != StateRunning {
		s.status.State = StateStarting
	}
	s.mu.Unlock()
	select {
	case s.changed <- struct{}{}:
	default:
	}
	return s.Get(ctx)
}

// Run 运行 Bot 直到 ctx 取消。它会经 Users.SetEnabled 应用配置，所以要在核心停止之前结束（app 里的关闭顺序）。
func (s *Service) Run(ctx context.Context) {
	for ctx.Err() == nil {
		if token, ok := s.ready(ctx); ok {
			s.poll(ctx, token)
			continue
		}
		s.wait(ctx, s.idle)
	}
}

// ready 判断现在该不该轮询，不该时把原因记进状态。
func (s *Service) ready(ctx context.Context) (string, bool) {
	st, token, err := s.current(ctx)
	switch {
	case err == nil && !st.Enabled:
		s.set(func(st *Status) { st.State, st.LastError, st.LastErrorAt = StateOff, "", time.Time{} })
		return "", false
	case err != nil:
		if ctx.Err() == nil {
			s.failed(StateError, err)
			s.pollFail.Report(err)
		}
		return "", false
	}
	s.mu.Lock()
	rejected := token == s.rejected
	if rejected {
		s.status.State = StateRejected // 原因还在 LastError 里
	}
	s.mu.Unlock()
	return token, !rejected
}

// current 读设置，Bot 开着时连同 Token。白名单为空按关着处理（Update 不会存出这种设置，这里只是兜底：谁都不放行）。
func (s *Service) current(ctx context.Context) (Settings, string, error) {
	st, _, err := s.cfg.Store.Settings(ctx)
	if err != nil {
		return Settings{}, "", err
	}
	if !st.Enabled || len(st.AllowedChatIDs) == 0 {
		return Settings{}, "", nil
	}
	token, err := s.cfg.Token(ctx)
	return st, token, err
}

// poll 是一次会话：先丢掉积压的更新，再长轮询、处理命令，直到 ctx 取消、Bot 被关掉、Token 换了或被 Telegram 拒绝。
//
// 丢掉积压（offset=-1 只取最后一条、之前的作废，再越过它）是有意的：面板停机、Bot 关着、刚换了机器人时攒下的命令
// 不该在之后某个时刻突然执行（比如几小时前发的 /disable）。offset 只在内存里，所以重启之后同样从最新开始。
func (s *Service) poll(ctx context.Context, token string) {
	c, err := telegram.New(s.cfg.API, token)
	if err != nil {
		s.reject(token, err)
		return
	}
	offset, skipping := int64(-1), true
	var backoff time.Duration
	for ctx.Err() == nil {
		timeout := s.pollTimeout
		if skipping {
			timeout = 0
		}
		updates, interrupted, err := s.getUpdates(ctx, c, offset, timeout)
		if ctx.Err() != nil {
			return
		}
		// 长轮询期间设置可能改了：这一批按改过之后的白名单处理。关掉、换了 Token 就结束这次会话，由 Run 重新判断。
		st, current, cerr := s.current(ctx)
		if cerr != nil || !st.Enabled || current != token {
			return
		}
		if err != nil {
			if interrupted {
				continue
			}
			var te *telegram.Error
			if errors.As(err, &te) && te.TokenRejected() {
				s.reject(token, err)
				return
			}
			s.failed(StateError, err)
			s.pollFail.Report(err)
			backoff = min(max(2*backoff, s.minBackoff), s.maxBackoff)
			wait := backoff
			if te != nil && te.RetryAfter > 0 {
				wait = max(wait, time.Duration(te.RetryAfter)*time.Second)
			}
			s.wait(ctx, wait)
			continue
		}
		backoff = 0
		s.pollFail.Report(nil)
		s.mu.Lock()
		s.rejected = "" // 这个 Token 能用：之前被拒的是别的 Token，换回它时再试一次
		s.status.State, s.status.LastPollAt, s.status.LastError, s.status.LastErrorAt = StateRunning, s.cfg.Now(), "", time.Time{}
		s.mu.Unlock()
		if skipping {
			offset, skipping = 0, false
			if n := len(updates); n > 0 {
				offset = updates[n-1].UpdateID + 1
			}
			continue
		}
		for _, u := range updates {
			offset = max(offset, u.UpdateID+1)
			s.dispatch(ctx, c, st.AllowedChatIDs, u)
		}
	}
}

// getUpdates 是一次长轮询；设置保存时被打断（interrupted），让新设置立即生效，而不是等到这次轮询结束。
func (s *Service) getUpdates(ctx context.Context, c *telegram.Client, offset int64, timeout time.Duration) ([]telegram.Update, bool, error) {
	pollCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done, interrupted := make(chan struct{}), make(chan bool, 1)
	go func() {
		select {
		case <-s.changed:
			cancel()
			interrupted <- true
		case <-done:
			interrupted <- false
		}
	}()
	updates, err := c.GetUpdates(pollCtx, offset, timeout)
	close(done)
	return updates, <-interrupted, err
}

// dispatch 处理一条更新：不放行的静默（见 screen），放行的交给 bot 并把回复发回去。回复失败只记日志与状态，不影响轮询。
func (s *Service) dispatch(ctx context.Context, c *telegram.Client, allowed []int64, u telegram.Update) {
	switch screen(u, allowed) {
	case stranger:
		s.noteStranger(u.Message.Chat.ID)
		return
	case ignore:
		return
	}
	chat := u.Message.Chat.ID
	reply := s.bot.handle(ctx, chat, u.Message.Text)
	if reply == "" {
		return // 超出限频
	}
	s.set(func(st *Status) { st.LastCommandAt = s.cfg.Now() })
	sendCtx, cancel := context.WithTimeout(ctx, replyTimeout)
	err := c.SendMessage(sendCtx, strconv.FormatInt(chat, 10), reply)
	cancel()
	s.sendFail.Report(err)
	if err != nil && ctx.Err() == nil {
		s.set(func(st *Status) { st.LastError, st.LastErrorAt = err.Error(), s.cfg.Now() })
	}
}

// noteStranger 为白名单外的私聊记一条 Debug 日志（只有 chat id，没有消息内容），同一个 chat 限频，免得被人刷日志。
func (s *Service) noteStranger(chat int64) {
	now := s.cfg.Now()
	if t, ok := s.strangers[chat]; ok && now.Sub(t) < strangerEvery && !now.Before(t) {
		return
	}
	if len(s.strangers) >= maxStrangers {
		clear(s.strangers)
	}
	s.strangers[chat] = now
	s.cfg.Log.Debug("telegram bot: ignored a private message from a chat that is not allowed", "chat_id", chat)
}

// reject 记下被 Telegram 拒绝的 Token：不再拿它轮询（重试也没用，只会一直被拒），直到 Token 换了或设置重新保存。
func (s *Service) reject(token string, err error) {
	s.mu.Lock()
	s.rejected = token
	s.mu.Unlock()
	s.failed(StateRejected, err)
	s.pollFail.Report(err)
}

func (s *Service) failed(state State, err error) {
	s.set(func(st *Status) { st.State, st.LastError, st.LastErrorAt = state, err.Error(), s.cfg.Now() })
}

func (s *Service) set(f func(*Status)) {
	s.mu.Lock()
	f(&s.status)
	s.mu.Unlock()
}

// wait 等 d、设置保存或 ctx 取消，先到为准。
func (s *Service) wait(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-s.changed:
	case <-t.C:
	}
}
