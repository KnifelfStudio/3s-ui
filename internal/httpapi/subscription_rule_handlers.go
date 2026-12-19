package httpapi

import (
	"context"
	"net/http"

	"github.com/KnifelfStudio/cantabox/internal/auth"
	"github.com/KnifelfStudio/cantabox/internal/rules"
)

// SubscriptionRuleService 是订阅分流表的管理能力，由 *rules.Service 实现。目录（可添加的规则集）是固定的数据，不经 service。
type SubscriptionRuleService interface {
	List(ctx context.Context) ([]rules.Row, error)
	Add(ctx context.Context, set string) (rules.Row, error)
	Update(ctx context.Context, id int64, p rules.Patch) (rules.Row, error)
	Delete(ctx context.Context, id int64) error
	Reorder(ctx context.Context, ids []int64) ([]rules.Row, error)
	Reset(ctx context.Context) ([]rules.Row, error)
}

// subscriptionRules 是读与整体改动的响应：整张表加目录，界面据此列出还能添加的规则集。
type subscriptionRules struct {
	Rules   []rules.Row         `json:"rules"`
	Catalog []rules.CatalogItem `json:"catalog"`
}

func writeSubscriptionRules(w http.ResponseWriter, list []rules.Row) {
	if list == nil {
		list = []rules.Row{} // 编码成 []，不是 null
	}
	writeJSON(w, http.StatusOK, subscriptionRules{Rules: list, Catalog: rules.Catalog()})
}

func (s *server) handleListSubscriptionRules(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	list, err := s.cfg.SubRules.List(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeSubscriptionRules(w, list)
}

// 下面的写入只影响之后拉取的订阅，不碰 sing-box 核心；仍用脱离请求取消的 context，客户端断开不该让多步写入半途而废。

func (s *server) handleAddSubscriptionRule(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req struct {
		Set string `json:"set"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	row, err := s.cfg.SubRules.Add(context.WithoutCancel(r.Context()), req.Set)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, row)
}

func (s *server) handleUpdateSubscriptionRule(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	id, ok := s.pathID(w, r, rules.ErrRowNotFound)
	if !ok {
		return
	}
	var patch rules.Patch
	if err := decodeJSON(w, r, &patch); err != nil {
		s.writeError(w, r, err)
		return
	}
	row, err := s.cfg.SubRules.Update(context.WithoutCancel(r.Context()), id, patch)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, row)
}

func (s *server) handleDeleteSubscriptionRule(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	id, ok := s.pathID(w, r, rules.ErrRowNotFound)
	if !ok {
		return
	}
	if err := s.cfg.SubRules.Delete(context.WithoutCancel(r.Context()), id); err != nil {
		s.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) handleReorderSubscriptionRules(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req reorderRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	list, err := s.cfg.SubRules.Reorder(context.WithoutCancel(r.Context()), req.IDs)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeSubscriptionRules(w, list)
}

func (s *server) handleResetSubscriptionRules(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	list, err := s.cfg.SubRules.Reset(context.WithoutCancel(r.Context()))
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeSubscriptionRules(w, list)
}
