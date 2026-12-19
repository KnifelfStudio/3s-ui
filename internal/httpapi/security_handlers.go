package httpapi

import (
	"net/http"
	"strconv"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/auth"
)

type twoFactorStatusResponse struct {
	Enabled bool `json:"enabled"`
}

type twoFactorSetupResponse struct {
	Secret string `json:"secret"`
	URI    string `json:"uri"`
}

type twoFactorEnableRequest struct {
	Code string `json:"code"`
}

type createTokenRequest struct {
	Note string `json:"note"`
}

// tokenResponse 是令牌的元数据；任何响应都不会带上可用于鉴权的内容，创建那一次除外。
type tokenResponse struct {
	ID         int64      `json:"id"`
	Hint       string     `json:"hint"`
	Note       string     `json:"note"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"` // null 表示从未使用
}

// createdTokenResponse 是创建令牌的响应，明文令牌只会在这里出现这一次。
type createdTokenResponse struct {
	tokenResponse
	Token string `json:"token"`
}

func newTokenResponse(t auth.APIToken) tokenResponse {
	r := tokenResponse{ID: t.ID, Hint: t.Hint, Note: t.Note, CreatedAt: t.CreatedAt.UTC()}
	if !t.LastUsedAt.IsZero() {
		used := t.LastUsedAt.UTC()
		r.LastUsedAt = &used
	}
	return r
}

func (s *server) handleTwoFactorStatus(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	enabled, err := s.cfg.Auth.TwoFactorEnabled(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, twoFactorStatusResponse{Enabled: enabled})
}

func (s *server) handleTwoFactorSetup(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	setup, err := s.cfg.Auth.SetupTwoFactor(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, twoFactorSetupResponse{Secret: setup.Secret, URI: setup.URI})
}

func (s *server) handleTwoFactorEnable(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req twoFactorEnableRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	if err := s.cfg.Auth.ConfirmTwoFactor(r.Context(), req.Code); err != nil {
		s.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) handleTwoFactorDisable(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if err := s.cfg.Auth.DisableTwoFactor(r.Context()); err != nil {
		s.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) handleListTokens(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	tokens, err := s.cfg.Auth.ListTokens(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	out := make([]tokenResponse, 0, len(tokens)) // 空列表要编码成 []，不是 null
	for _, t := range tokens {
		out = append(out, newTokenResponse(t))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) handleCreateToken(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req createTokenRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	issued, err := s.cfg.Auth.CreateToken(r.Context(), req.Note)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, createdTokenResponse{tokenResponse: newTokenResponse(issued.APIToken), Token: issued.Token})
}

func (s *server) handleRevokeToken(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.writeError(w, r, auth.ErrTokenNotFound) // 不是数字的 id 一定不存在
		return
	}
	if err := s.cfg.Auth.RevokeToken(r.Context(), id); err != nil {
		s.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
