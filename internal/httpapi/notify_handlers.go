package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/auth"
	"github.com/KnifelfStudio/cantabox/internal/notify"
)

// NotifyService 是通知设置路由需要的能力，由 *notify.Service 实现。
type NotifyService interface {
	Get(ctx context.Context) (notify.View, error)
	Update(ctx context.Context, in notify.Input) (notify.View, error)
	Test(ctx context.Context) error
	Channels() []notify.ChannelSpec
}

// notifyFieldResponse 描述通道的一项配置，前端按它渲染表单。秘密字段的值绝不返回，只有 notifyResponse.Set 里的"已设置"。
type notifyFieldResponse struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Secret   bool   `json:"secret"`
	Required bool   `json:"required"`
	Hint     string `json:"hint"`
}

type notifyChannelResponse struct {
	ID     string                `json:"id"`
	Name   string                `json:"name"`
	Help   string                `json:"help"`
	Fields []notifyFieldResponse `json:"fields"`
}

type notifyThresholdResponse struct {
	Label string `json:"label"`
	Unit  string `json:"unit"`
	Min   int    `json:"min"`
	Max   int    `json:"max"`
	Multi bool   `json:"multi"`
}

// notifyKindResponse 是一类事件的声明，前端据此渲染开关与阈值：新增事件类型不用改前端。
type notifyKindResponse struct {
	ID          string                   `json:"id"`
	Name        string                   `json:"name"`
	Description string                   `json:"description"`
	Threshold   *notifyThresholdResponse `json:"threshold"`
}

type notifyRule struct {
	Enabled   bool  `json:"enabled"`
	Threshold []int `json:"threshold"`
}

type notifyStatusResponse struct {
	LastSentAt  *time.Time `json:"last_sent_at"`
	LastError   string     `json:"last_error"`
	LastErrorAt *time.Time `json:"last_error_at"`
	Sent        int        `json:"sent"`
	Suppressed  int        `json:"suppressed"`
	Dropped     int        `json:"dropped"`
}

// notifyResponse 没有秘密字段的值：Config 只有普通字段，Set 是当前通道的秘密字段是否已设置。
type notifyResponse struct {
	Enabled         bool                    `json:"enabled"`
	Channel         string                  `json:"channel"`
	Config          map[string]string       `json:"config"`
	Set             map[string]bool         `json:"set"`
	Configured      bool                    `json:"configured"`
	Events          map[string]notifyRule   `json:"events"`
	CooldownMinutes int                     `json:"cooldown_minutes"`
	Recovery        bool                    `json:"recovery"`
	Status          notifyStatusResponse    `json:"status"`
	Channels        []notifyChannelResponse `json:"channels"`
	Kinds           []notifyKindResponse    `json:"kinds"`
}

func (s *server) notifyResponse(v notify.View) notifyResponse {
	out := notifyResponse{
		Enabled: v.Enabled, Channel: v.Channel, Config: v.Config, Set: v.Set, Configured: v.Configured,
		Events: map[string]notifyRule{}, CooldownMinutes: v.CooldownMinutes, Recovery: v.Recovery,
		Status: notifyStatusResponse{
			LastSentAt: timeOrNil(v.Status.LastSentAt), LastError: v.Status.LastError, LastErrorAt: timeOrNil(v.Status.LastErrorAt),
			Sent: v.Status.Sent, Suppressed: v.Status.Suppressed, Dropped: v.Status.Dropped,
		},
	}
	for k, r := range v.Rules {
		out.Events[string(k)] = notifyRule{Enabled: r.Enabled, Threshold: append([]int{}, r.Threshold...)}
	}
	for _, c := range s.cfg.Notify.Channels() {
		cr := notifyChannelResponse{ID: c.ID, Name: c.Name, Help: c.Help, Fields: make([]notifyFieldResponse, 0, len(c.Fields))}
		for _, f := range c.Fields {
			cr.Fields = append(cr.Fields, notifyFieldResponse{ID: f.ID, Label: f.Label, Secret: f.Secret, Required: f.Required, Hint: f.Hint})
		}
		out.Channels = append(out.Channels, cr)
	}
	for _, k := range notify.Kinds() {
		kr := notifyKindResponse{ID: string(k.ID), Name: k.Name, Description: k.Description}
		if t := k.Threshold; t != nil {
			kr.Threshold = &notifyThresholdResponse{Label: t.Label, Unit: t.Unit, Min: t.Min, Max: t.Max, Multi: t.Multi}
		}
		out.Kinds = append(out.Kinds, kr)
	}
	return out
}

func (s *server) handleGetNotify(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	v, err := s.cfg.Notify.Get(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, s.notifyResponse(v))
}

// notifyRequest 整体替换设置。config 是所选通道的全部字段：秘密字段留空保持原值，其余以提交的为准；
// events 里没有的类型按开启、默认阈值处理。
type notifyRequest struct {
	Enabled         bool                  `json:"enabled"`
	Channel         string                `json:"channel"`
	Config          map[string]string     `json:"config"`
	Events          map[string]notifyRule `json:"events"`
	CooldownMinutes int                   `json:"cooldown_minutes"`
	Recovery        bool                  `json:"recovery"`
}

func (s *server) handleUpdateNotify(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req notifyRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	in := notify.Input{Enabled: req.Enabled, Channel: req.Channel, Config: req.Config, CooldownMinutes: req.CooldownMinutes, Recovery: req.Recovery, Rules: map[notify.Kind]notify.Rule{}}
	for k, rule := range req.Events {
		in.Rules[notify.Kind(k)] = notify.Rule{Enabled: rule.Enabled, Threshold: rule.Threshold}
	}
	v, err := s.cfg.Notify.Update(r.Context(), in)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, s.notifyResponse(v))
}

// handleTestNotify 用已保存的通道同步发一条测试消息，返回最新的设置与状态；失败 502 notify_failed，原因在 message 里。
func (s *server) handleTestNotify(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if err := s.cfg.Notify.Test(r.Context()); err != nil {
		s.writeError(w, r, err)
		return
	}
	v, err := s.cfg.Notify.Get(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, s.notifyResponse(v))
}
