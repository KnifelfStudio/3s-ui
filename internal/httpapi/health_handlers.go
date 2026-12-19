package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/auth"
	"github.com/KnifelfStudio/cantabox/internal/health"
)

// HealthService 是入站端口健康检查路由需要的能力，由 *health.Service 实现。
type HealthService interface {
	Report() health.Report
	Refresh(ctx context.Context) (health.Report, error)
}

type inboundHealthResponse struct {
	InboundID int64  `json:"inbound_id"`
	Name      string `json:"name"`
	Protocol  string `json:"protocol"`
	Port      int    `json:"port"`
	Network   string `json:"network"` // tcp / udp
	// State 是 ok、not_listening、occupied_by_other 或 unknown；Detail 是不是 ok 时的原因。
	State  string `json:"state"`
	Detail string `json:"detail"`
}

type healthResponse struct {
	// Available 为 false 时 Inbounds 为空，Reason 说明原因：pending、not_installed、not_running、starting。
	Available bool   `json:"available"`
	Reason    string `json:"reason"`
	// CheckedAt 是最近一次检查的时刻；还没检查过（pending）时为 null。
	CheckedAt *time.Time              `json:"checked_at"`
	Inbounds  []inboundHealthResponse `json:"inbounds"`
}

func healthBody(rep health.Report) healthResponse {
	out := healthResponse{Available: rep.Available, Reason: rep.Reason, Inbounds: make([]inboundHealthResponse, 0, len(rep.Results))}
	if !rep.CheckedAt.IsZero() {
		out.CheckedAt = &rep.CheckedAt
	}
	for _, r := range rep.Results {
		out.Inbounds = append(out.Inbounds, inboundHealthResponse{
			InboundID: r.ID, Name: r.Name, Protocol: r.Protocol, Port: r.Port, Network: r.Network, State: string(r.State), Detail: r.Detail,
		})
	}
	return out
}

// handleHealth 返回后台最近一次的检查结果（只读缓存）。令牌也可以读：只有入站名、端口与是否在监听，
// 与入站列表本来给令牌看的是同样的东西。
func (s *server) handleHealth(w http.ResponseWriter, _ *http.Request, _ auth.Principal) {
	writeJSON(w, http.StatusOK, healthBody(s.cfg.Health.Report()))
}

// handleHealthCheck 立即重查并返回结果。只认会话：它会让面板在本机探测端口，虽然无害，但令牌没有理由触发。
func (s *server) handleHealthCheck(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	rep, err := s.cfg.Health.Refresh(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, healthBody(rep))
}
