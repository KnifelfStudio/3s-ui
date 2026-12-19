package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/faillog"
)

// Store 读写设置与到期提醒的记录，由 store.Notify 实现。
type Store interface {
	Settings(ctx context.Context) (Settings, bool, error) // 没保存过时 ok 为 false
	SaveSettings(ctx context.Context, s Settings) error
	Reminders(ctx context.Context) (map[string]Reminder, error) // 没有记录时是空
	SaveReminders(ctx context.Context, r map[string]Reminder) error
}

// Sealer 加解密存库的通道凭据，由 *secret.Box 实现。
type Sealer interface {
	Seal(plaintext, aad []byte) ([]byte, error)
	Open(sealed, aad []byte) ([]byte, error)
}

// Config 是 Service 的依赖。
type Config struct {
	Store    Store
	Secrets  Sealer
	Channels []ChannelSpec // 缺省为注册表
	// Usage 返回 CPU、内存、磁盘的当前占用百分比（键是 KindCPU/KindMemory/KindDisk），读不出来的一项不在其中。
	// 只读缓存、不能阻塞（Run 每 resourceEvery 调一次）。nil 表示不检查资源。
	Usage func() map[Kind]float64
	// Deadlines 返回有到期时间的对象（已签发的证书、有到期日的启用用户）。nil 表示不做到期提醒。
	Deadlines func(ctx context.Context) ([]Deadline, error)
	Log       *slog.Logger
	Now       func() time.Time // 缺省 time.Now
	Loc       *time.Location   // 消息里时间的时区，缺省本地时区
}

const (
	queueSize     = 64
	resourceEvery = 10 * time.Second
	// 到期提醒按天计，一小时看一次足够；启动后稍等再看第一次，不与核心拉起、证书恢复托管抢。
	deadlineDelay = time.Minute
	deadlineEvery = time.Hour
	sendTimeout   = time.Minute     // 一条消息，含通道自己的重试
	flushTimeout  = 3 * time.Second // 面板关闭时尽力发完队列里剩下的
	testEvery     = time.Minute     // 测试消息的频率上限
	// 告警发送失败（通道临时不通）后的重试：第 n 次失败后等 n*retryStep，最多失败 maxTries 次就放弃。
	// 告警大多是"一次性"的（资源越线、到期提醒已记录、证书续签失败），丢了就再也不会有，所以值得多试几次。
	retryStep = 30 * time.Second
	maxTries  = 5
)

// Service 保存设置、接收事件并发送。
type Service struct {
	cfg Config

	mu       sync.Mutex // 保护 queue、status、lastTest
	queue    []Event
	retry    []Event // 发送失败、等下一轮 resourceEvery 再试的告警
	status   Status
	lastTest time.Time // 最近一次测试消息
	kick     chan struct{}
	changed  chan struct{} // 设置改了：重新检查到期提醒
	saveMu   sync.Mutex    // 串行化设置的读改写

	// 以下只在 Run 的协程里用。
	gate   gate
	levels map[Kind]*level
}

// NewService 校验依赖并返回 Service。
func NewService(cfg Config) (*Service, error) {
	if cfg.Store == nil || cfg.Secrets == nil || cfg.Log == nil {
		return nil, errors.New("notify: Store, Secrets and Log are required")
	}
	if cfg.Channels == nil {
		cfg.Channels = Channels()
	}
	if len(cfg.Channels) == 0 {
		return nil, errors.New("notify: no channels")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Loc == nil {
		cfg.Loc = time.Local
	}
	return &Service{cfg: cfg, kick: make(chan struct{}, 1), changed: make(chan struct{}, 1), gate: gate{}, levels: map[Kind]*level{}}, nil
}

// Emit 把事件放进队列并立即返回，不碰数据库与网络：调用方可能在核心的监督协程、证书事件的消费协程里。
// 队列满时丢掉最旧的一条（计入 Status.Dropped）：积压说明通道一直发不出去，新的事更值得看。
func (s *Service) Emit(ev Event) {
	if ev.At.IsZero() {
		ev.At = s.cfg.Now()
	}
	s.mu.Lock()
	if len(s.queue) >= queueSize {
		s.queue = slices.Delete(s.queue, 0, 1)
		s.status.Dropped++
	}
	s.queue = append(s.queue, ev)
	s.mu.Unlock()
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// Run 发送队列里的事件、定期检查资源与到期，直到 ctx 取消；之后至多 flushTimeout 尽力发完剩下的。
func (s *Service) Run(ctx context.Context) {
	sendFail := faillog.New(s.cfg.Log, "send notification failed", "notifications are being delivered again")
	checkFail := faillog.New(s.cfg.Log, "check expiry reminders", "expiry reminders are working again")
	res := time.NewTicker(resourceEvery)
	defer res.Stop()
	dl := time.NewTimer(deadlineDelay)
	defer dl.Stop()
	for {
		select {
		case <-ctx.Done():
			flushCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), flushTimeout)
			s.flush(flushCtx, sendFail)
			cancel()
			return
		case <-s.kick:
			s.flush(ctx, sendFail)
		case <-res.C:
			s.checkResources(ctx)
			if s.requeueDue() {
				s.flush(ctx, sendFail)
			}
		case <-s.changed:
			dl.Reset(0)
		case <-dl.C:
			if err := s.checkDeadlines(ctx); ctx.Err() == nil {
				checkFail.Report(err)
			}
			dl.Reset(deadlineEvery)
		}
	}
}

// flush 发送队列里的全部事件。设置与通道每一批读一次。
func (s *Service) flush(ctx context.Context, fail *faillog.Reporter) {
	for ctx.Err() == nil {
		s.mu.Lock()
		batch := s.queue
		s.queue = nil
		s.mu.Unlock()
		if len(batch) == 0 {
			return
		}
		st, ch, chErr := s.channel(ctx)
		for _, ev := range batch {
			if ctx.Err() != nil {
				return
			}
			if !st.Enabled || !st.on(ev.Kind) {
				continue // 关着时不发、也不记冷却：打开之后的第一次就该告警
			}
			key, now := ev.key(), s.cfg.Now()
			if !s.gate.pass(key, ev.Recovered, now, st.cooldown()) {
				if !ev.Recovered {
					s.count(func(st *Status) { st.Suppressed++ })
				}
				continue
			}
			if ev.Recovered && !st.Recovery {
				s.gate.done(key, true, now) // 不发恢复通知，但冷却照样清掉：下一次出事是新的事
				continue
			}
			err := chErr
			if err == nil {
				sendCtx, cancel := context.WithTimeout(ctx, sendTimeout)
				err = ch.Send(sendCtx, s.message(ev))
				cancel()
			}
			if err == nil || ev.Recovered {
				s.gate.done(key, ev.Recovered, now)
			}
			if err != nil && !ev.Recovered {
				s.scheduleRetry(ev, now)
			}
			s.record(err)
			fail.Report(err)
		}
	}
}

// scheduleRetry 把发送失败的告警放进重试队列，次数用完就放弃（计入 Dropped）。恢复通知不重试：它只是"事情过去了"，晚了没有意义。
func (s *Service) scheduleRetry(ev Event, now time.Time) {
	ev.tries++
	ev.retryAt = now.Add(time.Duration(ev.tries) * retryStep)
	s.mu.Lock()
	defer s.mu.Unlock()
	if ev.tries >= maxTries || len(s.retry) >= queueSize {
		s.status.Dropped++
		return
	}
	s.retry = append(s.retry, ev)
}

// requeueDue 把到时间的重试放回发送队列，报告有没有放回。
func (s *Service) requeueDue() bool {
	now := s.cfg.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	moved := false
	s.retry = slices.DeleteFunc(s.retry, func(ev Event) bool {
		if ev.retryAt.After(now) {
			return false
		}
		s.queue = append(s.queue, ev)
		moved = true
		return true
	})
	return moved
}

// message 排版：前缀标出轻重与恢复，末尾是事件发生的时间。
func (s *Service) message(ev Event) Message {
	prefix := "【告警】"
	switch {
	case ev.Recovered:
		prefix = "【恢复】"
	case ev.Severity == SeverityCritical:
		prefix = "【严重】"
	}
	body := ev.Body
	if body != "" {
		body += "\n\n"
	}
	return Message{Title: prefix + ev.Title, Body: body + ev.At.In(s.cfg.Loc).Format("2006-01-02 15:04:05")}
}

func (s *Service) count(f func(*Status)) {
	s.mu.Lock()
	f(&s.status)
	s.mu.Unlock()
}

func (s *Service) record(err error) {
	now := s.cfg.Now()
	s.count(func(st *Status) {
		if err != nil {
			st.LastError, st.LastErrorAt = err.Error(), now
			return
		}
		st.LastSentAt, st.LastError, st.LastErrorAt = now, "", time.Time{}
		st.Sent++
	})
}

// resourceNames 是资源告警的说法。
var resourceNames = map[Kind]string{KindCPU: "CPU 占用", KindMemory: "内存占用", KindDisk: "磁盘占用"}

// checkResources 读一次占用，推进各类资源的告警状态（防抖与回差见 level），越过时发告警或恢复。
// 关着的类型不跟踪：打开之后从头计时。
func (s *Service) checkResources(ctx context.Context) {
	if s.cfg.Usage == nil {
		return
	}
	st, _, err := s.cfg.Store.Settings(ctx)
	if err != nil || !st.Enabled {
		clear(s.levels)
		return
	}
	usage, now := s.cfg.Usage(), s.cfg.Now()
	for _, k := range []Kind{KindCPU, KindMemory, KindDisk} {
		th := st.threshold(k)
		if len(th) == 0 {
			delete(s.levels, k)
			continue
		}
		l := s.levels[k]
		if l == nil {
			l = &level{}
			s.levels[k] = l
		}
		v, ok := usage[k]
		limit := float64(th[0])
		fired, recovered := l.step(v, ok, limit, now)
		name := resourceNames[k]
		switch {
		case fired:
			s.Emit(Event{Kind: k, Severity: SeverityWarning, Title: name + "过高",
				Body: fmt.Sprintf("%s %.0f%%，已持续 1 分钟以上不低于阈值 %d%%。", name, v, th[0])})
		case recovered:
			s.Emit(Event{Kind: k, Recovered: true, Title: name + "已恢复正常",
				Body: fmt.Sprintf("%s已回落到 %.0f%%（低于 %.0f%%）。", name, v, recoverBelow(limit))})
		}
	}
}

// checkDeadlines 对证书与用户做到期提醒（规则见 remind），记录存库：重启后不重复提醒。
// 通知关着时不检查、也不动记录：打开之后对已经越过的那一级照样提醒一次。
func (s *Service) checkDeadlines(ctx context.Context) error {
	if s.cfg.Deadlines == nil {
		return nil
	}
	st, _, err := s.cfg.Store.Settings(ctx)
	if err != nil || !st.Enabled {
		return err
	}
	items, err := s.cfg.Deadlines(ctx)
	if err != nil {
		return err
	}
	sent, err := s.cfg.Store.Reminders(ctx)
	if err != nil {
		return err
	}
	now := s.cfg.Now()
	dues, next := remind(items, st.threshold, sent, now)
	for _, d := range dues {
		spec, _ := kindSpec(d.Kind)
		ev := Event{Kind: d.Kind, Key: fmt.Sprintf("%s:%s:%d", d.Kind, d.ID, d.Days), Severity: SeverityWarning, Title: spec.Name}
		when := d.At.In(s.cfg.Loc).Format("2006-01-02 15:04")
		if d.Days == 0 {
			ev.Severity, ev.Title = SeverityCritical, spec.Name+"：已过期"
			ev.Body = fmt.Sprintf("%s 已于 %s 过期。", d.Name, when)
		} else {
			ev.Body = fmt.Sprintf("%s 将于 %s 到期，%s。", d.Name, when, remaining(d.At.Sub(now)))
		}
		s.Emit(ev)
	}
	if maps.EqualFunc(sent, next, func(a, b Reminder) bool { return a == b }) {
		return nil
	}
	return s.cfg.Store.SaveReminders(ctx, next)
}

// loaded 是设置连同解开的秘密字段。
type loaded struct {
	Settings
	secrets map[string]string
	broken  bool // 秘密字段解不开（主密钥换了）
}

func (s *Service) spec(id string) (ChannelSpec, bool) {
	i := slices.IndexFunc(s.cfg.Channels, func(c ChannelSpec) bool { return c.ID == id })
	if i < 0 {
		return ChannelSpec{}, false
	}
	return s.cfg.Channels[i], true
}

// sealAAD 把密文绑定在"通知的这种通道"上：挪到别处的密文打不开。
func sealAAD(channel string) []byte { return []byte("notify.channel:" + channel) }

// load 读设置并解开秘密字段。没保存过时返回缺省设置、ok 为 false。解不开按"没设置"处理（broken）：
// 管理员重填一次即可，页面不会因此 500；在那之前发送会失败，原因写在状态里。
func (s *Service) load(ctx context.Context) (loaded, bool, error) {
	st, ok, err := s.cfg.Store.Settings(ctx)
	if err != nil {
		return loaded{}, false, err
	}
	if !ok {
		return loaded{Settings: defaultSettings(s.cfg.Channels[0].ID)}, false, nil
	}
	l := loaded{Settings: st}
	if len(st.Sealed) > 0 {
		plain, err := s.cfg.Secrets.Open(st.Sealed, sealAAD(st.Channel))
		if err == nil {
			err = json.Unmarshal(plain, &l.secrets)
		}
		if err != nil {
			l.secrets, l.broken = nil, true
		}
	}
	return l, true, nil
}

// values 是通道的完整字段值（普通加秘密）。
func (l loaded) values() map[string]string {
	v := maps.Clone(l.Config)
	if v == nil {
		v = map[string]string{}
	}
	maps.Copy(v, l.secrets)
	return v
}

// channel 读设置并建出通道。设置读不出来时 st 是零值（关着）；通道建不出来时 err 说明原因（不含凭据）。
func (s *Service) channel(ctx context.Context) (Settings, Channel, error) {
	l, ok, err := s.load(ctx)
	if err != nil {
		return Settings{}, nil, err
	}
	if !ok {
		return l.Settings, nil, ErrNotConfigured
	}
	if l.broken {
		return l.Settings, nil, errors.New("notify: the stored channel credentials cannot be decrypted (secret.key changed?); enter them again")
	}
	spec, found := s.spec(l.Channel)
	if !found {
		return l.Settings, nil, fmt.Errorf("notify: unknown channel %q", l.Channel)
	}
	ch, err := spec.New(l.values())
	return l.Settings, ch, err
}

// Get 返回设置与发送状态。
func (s *Service) Get(ctx context.Context) (View, error) {
	l, ok, err := s.load(ctx)
	if err != nil {
		return View{}, err
	}
	v := View{
		Enabled: l.Enabled, Channel: l.Channel, Config: maps.Clone(l.Config), Set: map[string]bool{}, Configured: ok,
		Rules: l.rules(), CooldownMinutes: l.CooldownMinutes, Recovery: l.Recovery,
	}
	if v.Config == nil {
		v.Config = map[string]string{}
	}
	if spec, found := s.spec(l.Channel); found {
		for _, f := range spec.Fields {
			if f.Secret {
				v.Set[f.ID] = l.secrets[f.ID] != ""
			}
		}
	}
	s.mu.Lock()
	v.Status = s.status
	s.mu.Unlock()
	return v, nil
}

// Update 整体替换设置。顺序：校验（400，不联网）→ 保存。
func (s *Service) Update(ctx context.Context, in Input) (View, error) {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	spec, ok := s.spec(in.Channel)
	if !ok {
		return View{}, &InputError{Msg: fmt.Sprintf("unknown channel %q", in.Channel)}
	}
	if in.CooldownMinutes < 1 || in.CooldownMinutes > maxCooldown {
		return View{}, &InputError{Msg: fmt.Sprintf("cooldown_minutes must be 1-%d", maxCooldown)}
	}
	next := Settings{Enabled: in.Enabled, Channel: in.Channel, CooldownMinutes: in.CooldownMinutes, Recovery: in.Recovery}
	if err := next.applyRules(in.Rules); err != nil {
		return View{}, err
	}
	old, configured, err := s.load(ctx)
	if err != nil {
		return View{}, err
	}
	var oldValues map[string]string
	if configured && old.Channel == in.Channel {
		oldValues = old.values()
	}
	values, err := spec.merge(oldValues, in.Config)
	if err != nil {
		return View{}, err
	}
	if _, err := spec.New(values); err != nil {
		return View{}, err
	}
	config, secrets := spec.split(values)
	plain, err := json.Marshal(secrets)
	if err != nil {
		return View{}, fmt.Errorf("encode channel secrets: %w", err)
	}
	if next.Sealed, err = s.cfg.Secrets.Seal(plain, sealAAD(in.Channel)); err != nil {
		return View{}, fmt.Errorf("seal channel secrets: %w", err)
	}
	next.Config = config
	if err := s.cfg.Store.SaveSettings(ctx, next); err != nil {
		return View{}, err
	}
	select {
	case s.changed <- struct{}{}:
	default:
	}
	return s.Get(ctx)
}

// Test 用已保存的通道同步发一条测试消息（不论是否启用），结果计入状态。每 testEvery 至多一次：
// 被盗的会话不能借它刷屏，按错了也不至于连发。
func (s *Service) Test(ctx context.Context) error {
	_, ch, err := s.channel(ctx)
	if errors.Is(err, ErrNotConfigured) {
		return err
	}
	now := s.cfg.Now()
	s.mu.Lock()
	if wait := testEvery - now.Sub(s.lastTest); !s.lastTest.IsZero() && wait > 0 {
		s.mu.Unlock()
		return &TooSoonError{RetryAfter: wait}
	}
	s.lastTest = now
	s.mu.Unlock()
	if err == nil {
		sendCtx, cancel := context.WithTimeout(ctx, sendTimeout)
		err = ch.Send(sendCtx, Message{Title: "【测试】cantabox 通知", Body: "收到这条消息，说明通知通道配置正确。\n\n" + now.In(s.cfg.Loc).Format("2006-01-02 15:04:05")})
		cancel()
	}
	s.record(err)
	if err != nil {
		return &SendError{Err: err}
	}
	return nil
}

// Channels 返回可选的通道。
func (s *Service) Channels() []ChannelSpec { return slices.Clone(s.cfg.Channels) }

// Credential 返回已保存的通道 channel 的字段 field（秘密字段也一样），不论通知是否启用。只给 app 里的组装用：
// Telegram Bot 复用通知通道的 Bot Token（同一个机器人，只在一处保存），绝不经 API 返回。
// 没保存过、保存的不是这个通道、字段没设置或解不开时返回 ErrNotConfigured。
func (s *Service) Credential(ctx context.Context, channel, field string) (string, error) {
	l, ok, err := s.load(ctx)
	if err != nil {
		return "", err
	}
	if !ok || l.broken || l.Channel != channel || l.values()[field] == "" {
		return "", ErrNotConfigured
	}
	return l.values()[field], nil
}
