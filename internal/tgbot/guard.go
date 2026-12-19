package tgbot

import (
	"crypto/rand"
	"crypto/subtle"
	"fmt"
	"math/big"
	"slices"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/telegram"
)

// 这个文件是"谁能让 Bot 做什么"的全部规则，都是纯逻辑：白名单与消息种类（screen）、限频（limiter）、二次确认（confirms）。

// verdict 是对一条更新的判定。
type verdict int

const (
	ignore   verdict = iota // 不是要处理的那种消息：静默
	stranger                // 白名单外的人的私聊：同样静默，只限频记一条 Debug 日志
	accept
)

// screen 只放行白名单里的人在与 Bot 的私聊里亲手发的文字，其余一律静默（不回复"无权限"：回复本身就告诉对方
// 这个 Bot 在运行、有人在管它）。群组与频道（Bot 被拉进群后，群里谁都能发命令）、转发的（不是本人此刻发的）、
// 编辑过的、经 inline 机器人发的、发送者与私聊对象不一致的、其他机器人发的，都不处理。白名单为空则谁都不放行。
func screen(u telegram.Update, allowed []int64) verdict {
	m := u.Message
	if m == nil || m.Chat.Type != "private" || m.From == nil || m.From.IsBot || m.From.ID != m.Chat.ID {
		return ignore
	}
	if !slices.Contains(allowed, m.Chat.ID) {
		return stranger
	}
	if m.ForwardOrigin != nil || m.ForwardDate != 0 || m.EditDate != 0 || m.ViaBot != nil || m.Text == "" {
		return ignore
	}
	return accept
}

const (
	perSecond = 1  // 每个 chat 每秒至多一条
	perMinute = 20 // 每分钟至多二十条；超出的静默丢弃
)

// limiter 按 chat 限频：白名单里的人手滑连发、或者他的账号被人拿去刷，都不该让面板连着重启核心、连着回消息。
// 只记被放行的；只在 Run 的协程里用，不加锁。
type limiter map[int64][]time.Time

func (l limiter) allow(chat int64, now time.Time) bool {
	ts := l[chat]
	if n := len(ts); n > 0 && now.Before(ts[n-1]) {
		ts = nil // 时钟被调回：从头计
	}
	i := 0
	for i < len(ts) && now.Sub(ts[i]) >= time.Minute {
		i++
	}
	ts = ts[i:]
	if len(ts) >= perMinute || (len(ts) > 0 && now.Sub(ts[len(ts)-1]) < time.Second/perSecond) {
		l[chat] = ts
		return false
	}
	l[chat] = append(ts, now)
	return true
}

// confirmTTL 是确认码的有效期：够人看一眼再打四个数字，又短到过后翻到这条消息也用不了。
const confirmTTL = 30 * time.Second

// pending 是一个等待确认的操作，绑定了发起它的 chat、动作与目标用户（按 id：30 秒里用户被改名、删掉再建同名的也不会误伤）。
type pending struct {
	code    string
	enable  bool
	userID  int64
	name    string
	expires time.Time
}

type outcome int

const (
	noPending outcome = iota
	expired
	wrongCode
	confirmed
)

// confirms 是每个 chat 至多一个待确认的操作，只在内存里：面板重启即全部作废（重启后也不处理积压的更新，见 poll）。
// 只在 Run 的协程里用，不加锁。
type confirms map[int64]pending

// open 为 chat 登记一个待确认的操作，顶掉之前没确认的那个：同时只有一个，确认码对应哪个操作不会有歧义。
func (c confirms) open(chat int64, p pending) { c[chat] = p }

// take 用 code 确认 chat 的待确认操作。确认码只能用一次：无论对错、是否过期，取过就作废，所以猜不了第二次。
func (c confirms) take(chat int64, code string, now time.Time) (pending, outcome) {
	p, ok := c[chat]
	if !ok {
		return pending{}, noPending
	}
	delete(c, chat)
	switch {
	case !now.Before(p.expires):
		return pending{}, expired
	case subtle.ConstantTimeCompare([]byte(code), []byte(p.code)) != 1:
		return pending{}, wrongCode
	}
	return p, confirmed
}

// newCode 是四位随机数字的确认码。它防的是手滑（发错了命令、点错了用户），不是白名单里的人：
// 能发命令的人本来就能确认，所以四位足够，配合一次性与 30 秒过期，也猜不出来。
func newCode() string {
	n, err := rand.Int(rand.Reader, big.NewInt(10000))
	if err != nil {
		panic(err) // crypto/rand 不会失败（Go 1.24 起）
	}
	return fmt.Sprintf("%04d", n.Int64())
}
