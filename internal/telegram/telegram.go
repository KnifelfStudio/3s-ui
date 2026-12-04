// Package telegram 是 Telegram Bot API 的最小客户端，通知通道（notify，发告警）与 Bot（tgbot，收命令、回复）共用。
//
// 它只管 HTTP 这一层：基址与 Token、表单请求、响应解码、发送的重试，以及最要紧的一条——Token 绝不出现在错误里
// （错误会显示在设置页、写进日志）。Token 在请求路径里，所以不跟随重定向：它只发给这一个地址。
package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

// API 是 Bot API 的官方基址；测试与本机联调（PANEL_TELEGRAM_API，只认回环地址）换成假服务。
const API = "https://api.telegram.org"

// MaxText 是一条消息的上限（Telegram 按 UTF-16 码元计）。
const MaxText = 4096

const (
	// 一次发送最多试几次：429 按 retry_after 等，网络错误与 5xx 退避重试，其余错误不重试。
	sendAttempts = 3
	// maxRetryWait 是愿意为 429 等待的上限；要等更久就算这次失败，由调用方决定以后再发。
	maxRetryWait = 30 * time.Second
	sendTimeout  = 15 * time.Second // 每次发送请求
	// pollSlack 是长轮询请求在 Telegram 的 timeout 之外多等的时间：服务端到点才回，网络往返要留余量。
	pollSlack = 10 * time.Second
	// maxBody 是响应体的上限。getUpdates 一次至多 pollLimit 条，每条消息至多 4096 个字符，远小于它。
	maxBody   = 1 << 20
	pollLimit = 20
)

// Token 会拼进请求路径，字符集收窄到 BotFather 发的样子（数字 id、冒号、base64url），拼出来的路径不会被改写。
var tokenRe = regexp.MustCompile(`^[0-9]{1,20}:[A-Za-z0-9_-]{20,100}$`)

// ErrBadToken 表示 Token 的格式不对。信息里不含 Token。
var ErrBadToken = errors.New("telegram: the bot token does not look like digits:letters")

// Client 以一个 Bot Token 调用 Bot API。
type Client struct {
	base  string // <api>/bot<token>/，含 Token，绝不能出现在错误里
	token string
	http  *http.Client
	sleep func(context.Context, time.Duration) error // 重试前的等待，测试换成不睡的
}

// New 只检查 Token 的格式，不联网：Token 对不对在第一次请求时才知道。
func New(api, token string) (*Client, error) {
	if !tokenRe.MatchString(token) {
		return nil, ErrBadToken
	}
	return &Client{
		base:  strings.TrimSuffix(api, "/") + "/bot" + token + "/",
		token: token,
		http:  &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		sleep: sleepCtx,
	}, nil
}

// Error 表示 Bot API 拒绝了请求：HTTP 状态不是 200，或响应里 ok 为 false。Description 已截短并抹掉了 Token。
type Error struct {
	Status      int
	Description string
	RetryAfter  int // 429 时 Telegram 要求等待的秒数
}

func (e *Error) Error() string {
	msg := fmt.Sprintf("telegram: %d %s", e.Status, e.Description)
	if e.RetryAfter > 0 {
		msg += fmt.Sprintf(" (retry after %ds)", e.RetryAfter)
	}
	return msg
}

// TokenRejected 表示 Token 本身不对：401 是 Token 无效或被撤销，404 是路径里的 Token 认不出来。重试没有意义。
func (e *Error) TokenRejected() bool {
	return e.Status == http.StatusUnauthorized || e.Status == http.StatusNotFound
}

type reply struct {
	OK          bool            `json:"ok"`
	Description string          `json:"description"`
	Result      json.RawMessage `json:"result"`
	Parameters  struct {
		RetryAfter int `json:"retry_after"`
	} `json:"parameters"`
}

// Call 以表单 POST 调用一次 method，成功时把 result 解进 out（out 可为 nil）。不重试。
// Bot API 的拒绝返回 *Error；网络错误只留下层的原因（*url.Error 的文字带着含 Token 的完整 URL）。
func (c *Client) Call(ctx context.Context, method string, form url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+method, strings.NewReader(form.Encode()))
	if err != nil {
		return errors.New("telegram: cannot build the request")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.http.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return c.scrub(fmt.Errorf("telegram: %w", err))
	}
	defer resp.Body.Close()
	var r reply
	_ = json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&r)
	if resp.StatusCode != http.StatusOK || !r.OK {
		desc := Clip(r.Description, 200)
		return &Error{Status: resp.StatusCode, Description: strings.ReplaceAll(desc, c.token, "<bot token>"), RetryAfter: r.Parameters.RetryAfter}
	}
	if out != nil && len(r.Result) > 0 {
		if err := json.Unmarshal(r.Result, out); err != nil {
			return fmt.Errorf("telegram: decode the %s result: %w", method, err)
		}
	}
	return nil
}

// scrub 是最后一道保险：不管错误从哪里来，Token 都不能出现在里面。
func (c *Client) scrub(err error) error {
	if msg := err.Error(); strings.Contains(msg, c.token) {
		return errors.New(strings.ReplaceAll(msg, c.token, "<bot token>"))
	}
	return err
}

// SendMessage 以纯文本（不设 parse_mode）发一条消息，按 UTF-16 截到 MaxText。消息里的域名、用户名、错误原文都是外部数据，
// 带上 HTML/Markdown 就得逐个转义，漏一个要么消息被拒，要么被人借着名字插进链接与格式。
// 最多试 sendAttempts 次：429 按 retry_after 等（超过 maxRetryWait 放弃），5xx 与网络错误退避，其余错误直接返回。
func (c *Client) SendMessage(ctx context.Context, chat, text string) error {
	form := url.Values{"chat_id": {chat}, "text": {Clip(text, MaxText)}, "disable_web_page_preview": {"true"}}
	for attempt := 1; ; attempt++ {
		attemptCtx, cancel := context.WithTimeout(ctx, sendTimeout)
		err := c.Call(attemptCtx, "sendMessage", form, nil)
		cancel()
		if err == nil {
			return nil
		}
		wait := retryWait(err)
		if wait < 0 || attempt == sendAttempts {
			return err
		}
		if c.sleep(ctx, wait) != nil {
			return err // 等不及了：报最近一次的原因，而不是 "context canceled"
		}
	}
}

// retryWait 是发送失败后重试前要等多久，负数表示不该重试。
func retryWait(err error) time.Duration {
	var e *Error
	switch {
	case !errors.As(err, &e):
		return time.Second // 网络错误
	case e.Status == http.StatusTooManyRequests:
		if w := time.Duration(max(e.RetryAfter, 1)) * time.Second; w <= maxRetryWait {
			return w
		}
	case e.Status >= 500:
		return 2 * time.Second
	}
	return -1
}

// Update 是 getUpdates 返回的一条更新。只请求 message 一种（见 GetUpdates），其余种类即使出现也是零值。
type Update struct {
	UpdateID int64    `json:"update_id"`
	Message  *Message `json:"message"`
}

// Message 只有 Bot 判断"要不要处理"用得到的字段。
type Message struct {
	From     *User  `json:"from"`
	Chat     Chat   `json:"chat"`
	Text     string `json:"text"`
	EditDate int64  `json:"edit_date"`
	// 转发的消息：Bot API 7.0 起是 forward_origin，之前是 forward_date，两种都认。
	ForwardOrigin *struct{} `json:"forward_origin"`
	ForwardDate   int64     `json:"forward_date"`
	ViaBot        *User     `json:"via_bot"`
}

type User struct {
	ID    int64 `json:"id"`
	IsBot bool  `json:"is_bot"`
}

type Chat struct {
	ID   int64  `json:"id"`
	Type string `json:"type"` // private、group、supergroup、channel
}

// GetUpdates 长轮询取 offset 起的更新，至多等 timeout（0 为立即返回）。offset 为负时取队尾的 -offset 条、之前的全部作废，
// 用来在开始时丢掉积压。只请求 message：编辑、频道消息、按钮回调都不需要，少收一种就少一类要防的输入。
func (c *Client) GetUpdates(ctx context.Context, offset int64, timeout time.Duration) ([]Update, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout+pollSlack)
	defer cancel()
	form := url.Values{
		"offset":          {strconv.FormatInt(offset, 10)},
		"timeout":         {strconv.Itoa(int(timeout / time.Second))},
		"limit":           {strconv.Itoa(pollLimit)},
		"allowed_updates": {`["message"]`},
	}
	var out []Update
	if err := c.Call(ctx, "getUpdates", form, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// Clip 把 s 截到至多 n 个 UTF-16 码元（截断时末尾是省略号），不切开字符。
func Clip(s string, n int) string {
	if len(s) <= n || len(utf16.Encode([]rune(s))) <= n { // 字节数不超过 n 时码元数一定也不超过
		return s
	}
	used := 0
	for i, r := range s {
		if used += utf16.RuneLen(r); used > n-1 { // 给省略号留一个码元
			return s[:i] + "…"
		}
	}
	return s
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
