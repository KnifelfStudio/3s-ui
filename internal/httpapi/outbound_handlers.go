package httpapi

import (
	"context"
	"net/http"

	"github.com/KnifelfStudio/cantabox/internal/auth"
	"github.com/KnifelfStudio/cantabox/internal/route"
)

// OutboundService 是出站路由需要的能力，由 *route.Service 实现。
type OutboundService interface {
	List(ctx context.Context) ([]route.Outbound, error)
	Get(ctx context.Context, id int64) (route.Outbound, error)
	Create(ctx context.Context, o route.Outbound) (route.Outbound, error)
	Update(ctx context.Context, id int64, o route.Outbound) (route.Outbound, error)
	Delete(ctx context.Context, id int64) error
	RegisterWarp(ctx context.Context, tag string, acceptTerms bool) (route.Outbound, error)
}

func (s *server) handleOutboundTypes(w http.ResponseWriter, _ *http.Request, _ auth.Principal) {
	writeJSON(w, http.StatusOK, route.Describe())
}

// redactOutbound 去掉令牌不该看到的凭据：上游代理的密码（socks/http/shadowsocks）。泄露的令牌拿到它就能直接用那台代理，
// 所以与 Reality 私钥一样（见 redactFor），只有登录会话（编辑表单要原样回传它）能看到。用户名、服务器照常可见。
// WireGuard 的私钥不在此列：它对谁都不出现（Outbound.SealedKey 不进 JSON，Options.PrivateKey 在落库前就清空了）。
func redactOutbound(p auth.Principal, o route.Outbound) route.Outbound {
	if p.Kind != auth.KindSession {
		o.Options.Password = ""
	}
	return o
}

func (s *server) handleListOutbounds(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	list, err := s.cfg.Outbounds.List(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	out := make([]route.Outbound, 0, len(list)) // 空列表要编码成 []，不是 null
	for _, o := range list {
		out = append(out, redactOutbound(p, o))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) handleGetOutbound(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	id, ok := s.pathID(w, r, route.ErrNotFound)
	if !ok {
		return
	}
	o, err := s.cfg.Outbounds.Get(r.Context(), id)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, redactOutbound(p, o))
}

// 改出站的 handler 与入站一样用脱离请求取消的 context：写库之后还要重启核心，客户端断开不能让它半途而废。
// 创建与编辑只认登录会话，响应里的密码因此不用脱敏。

func (s *server) handleCreateOutbound(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var o route.Outbound
	if err := decodeJSON(w, r, &o); err != nil {
		s.writeError(w, r, err)
		return
	}
	created, err := s.cfg.Outbounds.Create(context.WithoutCancel(r.Context()), o)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (s *server) handleUpdateOutbound(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	id, ok := s.pathID(w, r, route.ErrNotFound)
	if !ok {
		return
	}
	var o route.Outbound
	if err := decodeJSON(w, r, &o); err != nil {
		s.writeError(w, r, err)
		return
	}
	updated, err := s.cfg.Outbounds.Update(context.WithoutCancel(r.Context()), id, o)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *server) handleDeleteOutbound(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	id, ok := s.pathID(w, r, route.ErrNotFound)
	if !ok {
		return
	}
	if err := s.cfg.Outbounds.Delete(context.WithoutCancel(r.Context()), id); err != nil {
		s.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleRegisterWarp 注册一台 Warp 设备并建出站（201，同创建）。注册失败是 502，错误码说明是连不上、被拒还是格式变了。
func (s *server) handleRegisterWarp(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var body struct {
		Tag         string `json:"tag"`
		AcceptTerms bool   `json:"accept_terms"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		s.writeError(w, r, err)
		return
	}
	created, err := s.cfg.Outbounds.RegisterWarp(context.WithoutCancel(r.Context()), body.Tag, body.AcceptTerms)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}
