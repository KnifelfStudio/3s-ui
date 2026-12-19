package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/auth"
	"github.com/KnifelfStudio/cantabox/internal/tgbot"
)

// TgBotService 是 Telegram Bot 设置路由需要的能力，由 *tgbot.Service 实现。
type TgBotService interface {
	Get(ctx context.Context) (tgbot.View, error)
	Update(ctx context.Context, in tgbot.Input) (tgbot.View, error)
}

type tgbotStatusResponse struct {
	State         string     `json:"state"` // off、starting、running、error、rejected
	LastError     string     `json:"last_error"`
	LastErrorAt   *time.Time `json:"last_error_at"`
	LastPollAt    *time.Time `json:"last_poll_at"`
	LastCommandAt *time.Time `json:"last_command_at"`
}

// tgbotResponse 没有 Token：它在通知通道里，这里只说"有没有可用的"。
type tgbotResponse struct {
	Enabled        bool                `json:"enabled"`
	AllowedChatIDs []int64             `json:"allowed_chat_ids"`
	MaxAllowed     int                 `json:"max_allowed"`
	TokenReady     bool                `json:"token_ready"`
	Status         tgbotStatusResponse `json:"status"`
}

func tgbotView(v tgbot.View) tgbotResponse {
	return tgbotResponse{
		Enabled: v.Enabled, AllowedChatIDs: v.AllowedChatIDs, MaxAllowed: tgbot.MaxAllowed, TokenReady: v.TokenReady,
		Status: tgbotStatusResponse{
			State: string(v.Status.State), LastError: v.Status.LastError, LastErrorAt: timeOrNil(v.Status.LastErrorAt),
			LastPollAt: timeOrNil(v.Status.LastPollAt), LastCommandAt: timeOrNil(v.Status.LastCommandAt),
		},
	}
}

func (s *server) handleGetTgBot(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	v, err := s.cfg.TgBot.Get(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, tgbotView(v))
}

// tgbotRequest 整体替换设置。
type tgbotRequest struct {
	Enabled        bool    `json:"enabled"`
	AllowedChatIDs []int64 `json:"allowed_chat_ids"`
}

func (s *server) handleUpdateTgBot(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req tgbotRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	v, err := s.cfg.TgBot.Update(r.Context(), tgbot.Input{Enabled: req.Enabled, AllowedChatIDs: req.AllowedChatIDs})
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, tgbotView(v))
}
