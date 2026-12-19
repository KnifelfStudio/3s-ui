package httpapi

import (
	"context"
	"net/http"

	"github.com/KnifelfStudio/cantabox/internal/auth"
	"github.com/KnifelfStudio/cantabox/internal/share"
)

// ShareService 是分享链接路由需要的能力，由 *share.Service 实现。
type ShareService interface {
	Links(ctx context.Context, req share.Request) ([]share.UserLinks, error)
}

// shareLinksRequest 选择用户（省略或为空表示全部）。
type shareLinksRequest struct {
	UserIDs []int64 `json:"user_ids"`
}

type linkResponse struct {
	InboundID   int64  `json:"inbound_id"`
	InboundName string `json:"inbound_name"`
	Protocol    string `json:"protocol"`
	Enabled     bool   `json:"enabled"`
	URL         string `json:"url"`
}

type userLinksResponse struct {
	UserID int64          `json:"user_id"`
	Name   string         `json:"name"`
	Links  []linkResponse `json:"links"`
	// SubscriptionURL 是订阅地址。设置了面板对外地址时是完整地址，否则是以 / 开头的路径，由前端按当前页面的源补全
	// （见 subscription.Service.URLs）。
	SubscriptionURL string `json:"subscription_url"`
}

// handleShareLinks 返回分享链接与订阅地址。它是整个 API 里唯一会吐出用户凭据的地方（订阅地址等于该用户的全部凭据），所以：
// 只认登录会话；用 POST，免得凭据出现在 URL 和访问日志里。订阅地址放在同一个响应里而不另开端点：它等于该用户的全部凭据，
// 与分享链接一起给出。
func (s *server) handleShareLinks(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req shareLinksRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	got, err := s.cfg.Share.Links(r.Context(), share.Request{UserIDs: req.UserIDs, RequestHost: r.Host})
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	subs, err := s.cfg.Subscriptions.URLs(r.Context(), "/"+subscriptionPath)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	out := make([]userLinksResponse, 0, len(got))
	for _, u := range got {
		ul := userLinksResponse{UserID: u.UserID, Name: u.Name, Links: make([]linkResponse, 0, len(u.Links)), SubscriptionURL: subs[u.UserID]}
		for _, l := range u.Links {
			ul.Links = append(ul.Links, linkResponse{
				InboundID: l.InboundID, InboundName: l.InboundName, Protocol: string(l.Protocol), Enabled: l.Enabled, URL: l.URL,
			})
		}
		out = append(out, ul)
	}
	writeJSON(w, http.StatusOK, out)
}
