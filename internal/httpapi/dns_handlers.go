package httpapi

import (
	"context"
	"net/http"

	"github.com/KnifelfStudio/cantabox/internal/auth"
	"github.com/KnifelfStudio/cantabox/internal/route"
)

// DNSService 是 sing-box 服务端 DNS 的能力（服务器、规则、全局设置、推荐默认值），由 *route.DNSService 实现。
type DNSService interface {
	Servers(ctx context.Context) ([]route.DNSServer, error)
	Server(ctx context.Context, id int64) (route.DNSServer, error)
	CreateServer(ctx context.Context, s route.DNSServer) (route.DNSServer, error)
	UpdateServer(ctx context.Context, id int64, s route.DNSServer) (route.DNSServer, error)
	DeleteServer(ctx context.Context, id int64) error
	Rules(ctx context.Context) ([]route.DNSRule, error)
	Rule(ctx context.Context, id int64) (route.DNSRule, error)
	CreateRule(ctx context.Context, r route.DNSRule) (route.DNSRule, error)
	UpdateRule(ctx context.Context, id int64, r route.DNSRule) (route.DNSRule, error)
	SetRuleEnabled(ctx context.Context, id int64, enabled bool) (route.DNSRule, error)
	DeleteRule(ctx context.Context, id int64) error
	ReorderRules(ctx context.Context, ids []int64) ([]route.DNSRule, error)
	Settings(ctx context.Context) (route.DNSSettingsView, error)
	UpdateSettings(ctx context.Context, v route.DNSSettings) (route.DNSSettingsView, error)
	ApplyPreset(ctx context.Context) error
}

// 写操作与出站、路由规则一样用脱离请求取消的 context：写库之后还要重启核心，客户端断开不能让它半途而废。

func (s *server) handleDNSTypes(w http.ResponseWriter, _ *http.Request, _ auth.Principal) {
	writeJSON(w, http.StatusOK, route.DescribeDNS())
}

func (s *server) handleListDNSServers(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	list, err := s.cfg.DNS.Servers(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	if list == nil {
		list = []route.DNSServer{}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *server) handleGetDNSServer(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	id, ok := s.pathID(w, r, route.ErrDNSServerNotFound)
	if !ok {
		return
	}
	v, err := s.cfg.DNS.Server(r.Context(), id)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *server) handleCreateDNSServer(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var v route.DNSServer
	if err := decodeJSON(w, r, &v); err != nil {
		s.writeError(w, r, err)
		return
	}
	created, err := s.cfg.DNS.CreateServer(context.WithoutCancel(r.Context()), v)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (s *server) handleUpdateDNSServer(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	id, ok := s.pathID(w, r, route.ErrDNSServerNotFound)
	if !ok {
		return
	}
	var v route.DNSServer
	if err := decodeJSON(w, r, &v); err != nil {
		s.writeError(w, r, err)
		return
	}
	updated, err := s.cfg.DNS.UpdateServer(context.WithoutCancel(r.Context()), id, v)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *server) handleDeleteDNSServer(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	id, ok := s.pathID(w, r, route.ErrDNSServerNotFound)
	if !ok {
		return
	}
	if err := s.cfg.DNS.DeleteServer(context.WithoutCancel(r.Context()), id); err != nil {
		s.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) handleDNSRuleConditions(w http.ResponseWriter, _ *http.Request, _ auth.Principal) {
	writeJSON(w, http.StatusOK, route.DescribeDNSRules())
}

func (s *server) handleListDNSRules(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	list, err := s.cfg.DNS.Rules(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	if list == nil {
		list = []route.DNSRule{}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *server) handleGetDNSRule(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	id, ok := s.pathID(w, r, route.ErrDNSRuleNotFound)
	if !ok {
		return
	}
	v, err := s.cfg.DNS.Rule(r.Context(), id)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *server) handleCreateDNSRule(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var v route.DNSRule
	if err := decodeJSON(w, r, &v); err != nil {
		s.writeError(w, r, err)
		return
	}
	created, err := s.cfg.DNS.CreateRule(context.WithoutCancel(r.Context()), v)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (s *server) handleUpdateDNSRule(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	id, ok := s.pathID(w, r, route.ErrDNSRuleNotFound)
	if !ok {
		return
	}
	var v route.DNSRule
	if err := decodeJSON(w, r, &v); err != nil {
		s.writeError(w, r, err)
		return
	}
	updated, err := s.cfg.DNS.UpdateRule(context.WithoutCancel(r.Context()), id, v)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *server) handleSetDNSRuleEnabled(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	id, ok := s.pathID(w, r, route.ErrDNSRuleNotFound)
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
	updated, err := s.cfg.DNS.SetRuleEnabled(context.WithoutCancel(r.Context()), id, *req.Enabled)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *server) handleDeleteDNSRule(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	id, ok := s.pathID(w, r, route.ErrDNSRuleNotFound)
	if !ok {
		return
	}
	if err := s.cfg.DNS.DeleteRule(context.WithoutCancel(r.Context()), id); err != nil {
		s.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleReorderDNSRules 同 handleReorderRouteRules：ids 必须恰好是现有规则（过时的列表 409）。
func (s *server) handleReorderDNSRules(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req reorderRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	list, err := s.cfg.DNS.ReorderRules(context.WithoutCancel(r.Context()), req.IDs)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	if list == nil {
		list = []route.DNSRule{}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *server) handleGetDNSSettings(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	v, err := s.cfg.DNS.Settings(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// handleUpdateDNSSettings 收的是 GET 返回的整个视图（只读的 servers、strategies 照收照扔），前端原样改了再发回来就行。
func (s *server) handleUpdateDNSSettings(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var v route.DNSSettingsView
	if err := decodeJSON(w, r, &v); err != nil {
		s.writeError(w, r, err)
		return
	}
	updated, err := s.cfg.DNS.UpdateSettings(context.WithoutCancel(r.Context()), v.DNSSettings)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *server) handleApplyDNSPreset(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if err := s.cfg.DNS.ApplyPreset(context.WithoutCancel(r.Context())); err != nil {
		s.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
