package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/auth"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

// UserService 是用户路由需要的能力，由 *user.Service 实现。
type UserService interface {
	List(ctx context.Context) ([]user.User, error)
	Get(ctx context.Context, id int64) (user.User, error)
	Create(ctx context.Context, in user.Input) (user.User, error)
	Update(ctx context.Context, id int64, in user.Input) (user.User, error)
	SetEnabled(ctx context.Context, id int64, enabled bool) (user.User, error)
	Delete(ctx context.Context, id int64) error
}

// userRequest 是创建和编辑用户的请求体（编辑是整体替换）。启用状态不在其中：启停走 PATCH，
// 免得一个漏写 enabled 的编辑请求悄悄把用户停掉。
type userRequest struct {
	Name       string     `json:"name"`
	QuotaBytes int64      `json:"quota_bytes"`
	ExpiresAt  *time.Time `json:"expires_at"`
	ResetDay   int        `json:"reset_day"`
	InboundIDs []int64    `json:"inbound_ids"`
	// DefaultPassword 与 Credentials 是手填的凭据（user.Input 里有说明）。PUT 里省略 Credentials 就是已有凭据都不变，
	// 不像 inbound_ids 那样是"整体替换"：它是对个别入站的覆盖，不是一份完整清单。
	DefaultPassword string              `json:"default_password"`
	Credentials     []credentialRequest `json:"credentials"`
}

type credentialRequest struct {
	InboundID int64  `json:"inbound_id"`
	UUID      string `json:"uuid"`
	Password  string `json:"password"`
}

func (r userRequest) input() user.Input {
	in := user.Input{
		Name: r.Name, QuotaBytes: r.QuotaBytes, ExpiresAt: r.ExpiresAt, ResetDay: r.ResetDay, InboundIDs: r.InboundIDs,
		DefaultPassword: r.DefaultPassword,
	}
	for _, c := range r.Credentials {
		in.Credentials = append(in.Credentials, user.CredentialInput{InboundID: c.InboundID, UUID: c.UUID, Password: c.Password})
	}
	return in
}

// userResponse 是 API 返回的用户。有意不含凭据（uuid、密码）和订阅令牌：
// 凭据在需要分享给客户端时由分享链接（1.10）和订阅（阶段 2）使用，列表和详情用不着它们。
type userResponse struct {
	ID         int64      `json:"id"`
	Name       string     `json:"name"`
	Enabled    bool       `json:"enabled"`
	QuotaBytes int64      `json:"quota_bytes"`
	ExpiresAt  *time.Time `json:"expires_at"`
	ResetDay   int        `json:"reset_day"`
	InboundIDs []int64    `json:"inbound_ids"`
	CreatedAt  time.Time  `json:"created_at"`
	// UsedBytes 是本周期已用（上行 + 下行）。State 是 active / expiring（即将到期）/ exhausted（流量用尽）/ expired / disabled（管理员停用）；
	// 超额与到期的用户由服务端自动暂停，重置日到了或调高配额、续期后自动恢复。
	UsedBytes int64  `json:"used_bytes"`
	State     string `json:"state"`
}

func toUserResponse(u user.User) userResponse {
	ids := u.InboundIDs
	if ids == nil {
		ids = []int64{} // 编码成 []，不是 null
	}
	return userResponse{
		ID: u.ID, Name: u.Name, Enabled: u.Enabled, QuotaBytes: u.QuotaBytes, ExpiresAt: u.ExpiresAt,
		ResetDay: u.ResetDay, InboundIDs: ids, CreatedAt: u.CreatedAt, UsedBytes: u.Used, State: string(u.State),
	}
}

func (s *server) handleListUsers(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	list, err := s.cfg.Users.List(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	out := make([]userResponse, 0, len(list)) // 空列表要编码成 []，不是 null
	for _, u := range list {
		out = append(out, toUserResponse(u))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) handleGetUser(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	id, ok := s.pathID(w, r, user.ErrNotFound)
	if !ok {
		return
	}
	u, err := s.cfg.Users.Get(r.Context(), id)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toUserResponse(u))
}

// 下面几个会改用户的 handler 都用脱离请求取消的 context：写库之后还要重启核心，
// 客户端中途断开不能让它半途而废（与入站同理）。

func (s *server) handleCreateUser(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req userRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	created, err := s.cfg.Users.Create(context.WithoutCancel(r.Context()), req.input())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, toUserResponse(created))
}

func (s *server) handleUpdateUser(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	id, ok := s.pathID(w, r, user.ErrNotFound)
	if !ok {
		return
	}
	var req userRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	// PUT 是整体替换：漏写 inbound_ids 会被当成"全部解除"，销毁用户的凭据（重新绑定得到的是新凭据，
	// 发出去的客户端配置全部失效）。所以必须显式给出，要全部解除就传 []。创建时省略则表示不绑定，没有这个风险。
	if req.InboundIDs == nil {
		s.writeError(w, r, &httpError{http.StatusBadRequest, "bad_request", `"inbound_ids" is required (use [] to unbind everything)`})
		return
	}
	updated, err := s.cfg.Users.Update(context.WithoutCancel(r.Context()), id, req.input())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toUserResponse(updated))
}

func (s *server) handleSetUserEnabled(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	id, ok := s.pathID(w, r, user.ErrNotFound)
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
	updated, err := s.cfg.Users.SetEnabled(context.WithoutCancel(r.Context()), id, *req.Enabled)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toUserResponse(updated))
}

func (s *server) handleDeleteUser(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	id, ok := s.pathID(w, r, user.ErrNotFound)
	if !ok {
		return
	}
	if err := s.cfg.Users.Delete(context.WithoutCancel(r.Context()), id); err != nil {
		s.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
