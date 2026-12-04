package httpapi

import (
	"context"
	"net/http"

	"github.com/knifelf/3s-ui/internal/auth"
	"github.com/knifelf/3s-ui/internal/route"
)

// RouteRuleService 是路由规则与兜底出站需要的能力，由 *route.RuleService 实现。
type RouteRuleService interface {
	List(ctx context.Context) ([]route.Rule, error)
	Get(ctx context.Context, id int64) (route.Rule, error)
	Create(ctx context.Context, r route.Rule) (route.Rule, error)
	Update(ctx context.Context, id int64, r route.Rule) (route.Rule, error)
	SetEnabled(ctx context.Context, id int64, enabled bool) (route.Rule, error)
	Delete(ctx context.Context, id int64) error
	Reorder(ctx context.Context, ids []int64) ([]route.Rule, error)
	Settings(ctx context.Context) (route.Settings, error)
	UpdateSettings(ctx context.Context, v route.Settings) (route.Settings, error)
	CustomRules(ctx context.Context) (string, error)
	SetCustomRules(ctx context.Context, text string) (string, error)
}

func (s *server) handleRouteRuleConditions(w http.ResponseWriter, _ *http.Request, _ auth.Principal) {
	writeJSON(w, http.StatusOK, route.DescribeRules())
}

func (s *server) handleListRouteRules(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	list, err := s.cfg.RouteRules.List(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	if list == nil {
		list = []route.Rule{} // 编码成 []，不是 null
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *server) handleGetRouteRule(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	id, ok := s.pathID(w, r, route.ErrRuleNotFound)
	if !ok {
		return
	}
	rule, err := s.cfg.RouteRules.Get(r.Context(), id)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, rule)
}

// 改规则的 handler 与出站一样用脱离请求取消的 context：写库之后还要重启核心，客户端断开不能让它半途而废。

func (s *server) handleCreateRouteRule(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var rule route.Rule
	if err := decodeJSON(w, r, &rule); err != nil {
		s.writeError(w, r, err)
		return
	}
	created, err := s.cfg.RouteRules.Create(context.WithoutCancel(r.Context()), rule)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (s *server) handleUpdateRouteRule(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	id, ok := s.pathID(w, r, route.ErrRuleNotFound)
	if !ok {
		return
	}
	var rule route.Rule
	if err := decodeJSON(w, r, &rule); err != nil {
		s.writeError(w, r, err)
		return
	}
	updated, err := s.cfg.RouteRules.Update(context.WithoutCancel(r.Context()), id, rule)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *server) handleSetRouteRuleEnabled(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	id, ok := s.pathID(w, r, route.ErrRuleNotFound)
	if !ok {
		return
	}
	var req setEnabledRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	if req.Enabled == nil {
		s.writeError(w, r, &httpError{http.StatusBadRequest, "bad_request", `"enabled" is required`})
		return
	}
	updated, err := s.cfg.RouteRules.SetEnabled(context.WithoutCancel(r.Context()), id, *req.Enabled)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *server) handleDeleteRouteRule(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	id, ok := s.pathID(w, r, route.ErrRuleNotFound)
	if !ok {
		return
	}
	if err := s.cfg.RouteRules.Delete(context.WithoutCancel(r.Context()), id); err != nil {
		s.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type reorderRequest struct {
	IDs []int64 `json:"ids"`
}

// handleReorderRouteRules 整体重排：ids 必须恰好是现有规则（过时的列表 409），响应是重排后的列表。
func (s *server) handleReorderRouteRules(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req reorderRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	list, err := s.cfg.RouteRules.Reorder(context.WithoutCancel(r.Context()), req.IDs)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	if list == nil {
		list = []route.Rule{}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *server) handleGetRouteSettings(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	v, err := s.cfg.RouteRules.Settings(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *server) handleUpdateRouteSettings(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var v route.Settings
	if err := decodeJSON(w, r, &v); err != nil {
		s.writeError(w, r, err)
		return
	}
	updated, err := s.cfg.RouteRules.UpdateSettings(context.WithoutCancel(r.Context()), v)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

// customRulesBody 是自定义规则（Clash 语法的文本，见 route.ParseCustomRules）。
type customRulesBody struct {
	Rules string `json:"rules"`
}

func (s *server) handleGetCustomRules(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	text, err := s.cfg.RouteRules.CustomRules(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, customRulesBody{Rules: text})
}

// handleUpdateCustomRules 整体替换自定义规则；内容变了会重启核心，失败整体回滚。
func (s *server) handleUpdateCustomRules(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req customRulesBody
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	text, err := s.cfg.RouteRules.SetCustomRules(context.WithoutCancel(r.Context()), req.Rules)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, customRulesBody{Rules: text})
}
