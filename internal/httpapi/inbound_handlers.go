package httpapi

import (
	"context"
	"net/http"
	"strconv"

	"github.com/KnifelfStudio/cantabox/internal/auth"
	"github.com/KnifelfStudio/cantabox/internal/inbound"
)

// InboundService 是入站路由需要的能力，由 *inbound.Service 实现。
type InboundService interface {
	List(ctx context.Context) ([]inbound.Inbound, error)
	Get(ctx context.Context, id int64) (inbound.Inbound, error)
	Create(ctx context.Context, in inbound.Inbound) (inbound.Inbound, error)
	Update(ctx context.Context, id int64, in inbound.Inbound) (inbound.Inbound, error)
	SetEnabled(ctx context.Context, id int64, enabled bool) (inbound.Inbound, error)
	Delete(ctx context.Context, id int64) error
}

type setEnabledRequest struct {
	Enabled *bool `json:"enabled"` // 指针：缺字段要报错，而不是当成 false 把入站停掉
}

func (s *server) handleProtocols(w http.ResponseWriter, _ *http.Request, _ auth.Principal) {
	writeJSON(w, http.StatusOK, inbound.Describe())
}

// redactFor 去掉调用方不该看到的密钥。Reality 私钥与 Snell 的 PSK 是服务端的密钥，泄露的令牌拿到它们就能冒充服务器（或和用户的密钥凑成可用的凭据），
// 所以只有登录会话（编辑表单要原样回传它们）能看到；令牌看到的是空串，Reality 公钥照常可见。
// 在副本上改，不动 service 返回的对象。
func redactFor(p auth.Principal, in inbound.Inbound) inbound.Inbound {
	if p.Kind == auth.KindSession {
		return in
	}
	if in.TLS.Reality != nil {
		r := *in.TLS.Reality
		r.PrivateKey = ""
		in.TLS.Reality = &r
	}
	in.Options.PSK = ""
	return in
}

func (s *server) handleListInbounds(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	list, err := s.cfg.Inbounds.List(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	out := make([]inbound.Inbound, 0, len(list)) // 空列表要编码成 []，不是 null
	for _, in := range list {
		out = append(out, redactFor(p, in))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) handleGetInbound(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	id, ok := s.inboundID(w, r)
	if !ok {
		return
	}
	in, err := s.cfg.Inbounds.Get(r.Context(), id)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, redactFor(p, in))
}

// 下面几个会改入站的 handler 都用脱离请求取消的 context：写库之后还要重启核心，
// 客户端中途断开不能让它半途而废（各步骤自己有时间上限，见 core.Manager）。

func (s *server) handleCreateInbound(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var in inbound.Inbound
	if err := decodeJSON(w, r, &in); err != nil {
		s.writeError(w, r, err)
		return
	}
	created, err := s.cfg.Inbounds.Create(context.WithoutCancel(r.Context()), in)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (s *server) handleUpdateInbound(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	id, ok := s.inboundID(w, r)
	if !ok {
		return
	}
	var in inbound.Inbound
	if err := decodeJSON(w, r, &in); err != nil {
		s.writeError(w, r, err)
		return
	}
	updated, err := s.cfg.Inbounds.Update(context.WithoutCancel(r.Context()), id, in)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *server) handleSetInboundEnabled(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	id, ok := s.inboundID(w, r)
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
	updated, err := s.cfg.Inbounds.SetEnabled(context.WithoutCancel(r.Context()), id, *req.Enabled)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, redactFor(p, updated))
}

func (s *server) handleDeleteInbound(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	id, ok := s.inboundID(w, r)
	if !ok {
		return
	}
	if err := s.cfg.Inbounds.Delete(context.WithoutCancel(r.Context()), id); err != nil {
		s.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) inboundID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	return s.pathID(w, r, inbound.ErrNotFound)
}

// pathID 解析路径里的 id；不是数字的 id 一定不存在，按 notFound（该资源的"不存在"错误）处理。
func (s *server) pathID(w http.ResponseWriter, r *http.Request, notFound error) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.writeError(w, r, notFound)
		return 0, false
	}
	return id, true
}
