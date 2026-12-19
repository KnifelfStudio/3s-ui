package notify

import (
	"context"
	"regexp"

	"github.com/KnifelfStudio/cantabox/internal/telegram"
)

// TelegramID 是 Telegram 通道的 id。Telegram Bot（tgbot）复用这个通道保存的 Bot Token，按它找。
const TelegramID = "telegram"

// TelegramAPI 是 Bot API 的官方基址。
const TelegramAPI = telegram.API

func init() { registerChannel(TelegramSpec(TelegramAPI)) }

var telegramChatRe = regexp.MustCompile(`^(-?[0-9]{1,20}|@[A-Za-z][A-Za-z0-9_]{3,63})$`)

// TelegramSpec 声明 Telegram 通道，api 是 Bot API 的基址：注册表里是官方地址，测试与本机联调换成假服务。
// HTTP 这一层（重试、截断、Token 不进错误）在 internal/telegram，与 Telegram Bot 共用。
func TelegramSpec(api string) ChannelSpec {
	return ChannelSpec{
		ID:   TelegramID,
		Name: "Telegram",
		Help: "在 Telegram 里找 @BotFather 发送 /newbot 建一个机器人，得到 Bot Token；先给机器人发一条消息（群组则把它拉进群），" +
			"再打开 https://api.telegram.org/bot<Token>/getUpdates，结果里 chat 的 id 就是 Chat ID（群组是负数）。",
		Fields: []Field{
			{ID: "bot_token", Label: "Bot Token", Secret: true, Required: true, Hint: "123456789:AAE…"},
			{ID: "chat_id", Label: "Chat ID", Required: true, Hint: "123456789、-100…（群组）或 @频道名"},
		},
		New: func(v map[string]string) (Channel, error) {
			client, err := telegram.New(api, v["bot_token"])
			if err != nil {
				return nil, &InputError{Msg: "bot_token does not look like a Telegram bot token (digits:letters)"}
			}
			if !telegramChatRe.MatchString(v["chat_id"]) {
				return nil, &InputError{Msg: "chat_id must be a number or @channelname"}
			}
			return &telegramChannel{client: client, chat: v["chat_id"]}, nil
		},
	}
}

type telegramChannel struct {
	client *telegram.Client
	chat   string
}

// Send 以纯文本发送（理由见 telegram.Client.SendMessage）。
func (t *telegramChannel) Send(ctx context.Context, m Message) error {
	text := m.Title
	if m.Body != "" {
		text += "\n\n" + m.Body
	}
	return t.client.SendMessage(ctx, t.chat, text)
}
