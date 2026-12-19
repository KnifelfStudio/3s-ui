package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/auth"
	"github.com/KnifelfStudio/cantabox/internal/conns"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

// ConnService 是在线连接路由需要的能力，由 *conns.Service 实现。
type ConnService interface {
	List(ctx context.Context) (conns.Report, error)
	Close(ctx context.Context, id string) error
	CloseUser(ctx context.Context, userID int64) (int, error)
}

type connResponse struct {
	ID        string `json:"id"`
	Network   string `json:"network"`
	InboundID int64  `json:"inbound_id"`
	// UserID 为 0 表示没认出是哪个用户（见 core.ConnUsers）。
	UserID      int64     `json:"user_id"`
	SourceIP    string    `json:"source_ip"`
	SourcePort  uint16    `json:"source_port"`
	Destination string    `json:"destination"`
	Outbound    string    `json:"outbound"`
	Start       time.Time `json:"start"`
	UpBytes     int64     `json:"up_bytes"`
	DownBytes   int64     `json:"down_bytes"`
}

type connsResponse struct {
	// Available 为 false 时 Connections 为空，Reason 说明原因：unsupported（核心没编译 Clash API）或 not_running。
	Available   bool           `json:"available"`
	Reason      string         `json:"reason"`
	Now         time.Time      `json:"now"`
	Connections []connResponse `json:"connections"`
}

// handleListConnections 返回此刻的全部连接。只认登录会话：里面有客户端 IP 与访问的域名，与日志同样敏感。
func (s *server) handleListConnections(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	rep, err := s.cfg.Connections.List(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	out := connsResponse{Available: rep.Available, Reason: rep.Reason, Now: rep.Now, Connections: make([]connResponse, 0, len(rep.Conns))}
	for _, c := range rep.Conns {
		out.Connections = append(out.Connections, connResponse{
			ID: c.ID, Network: c.Network, InboundID: c.InboundID, UserID: c.UserID,
			SourceIP: c.Source.Addr().String(), SourcePort: c.Source.Port(), Destination: c.Destination, Outbound: c.Outbound,
			Start: c.Start, UpBytes: c.Up, DownBytes: c.Down,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

// handleCloseConnection 断开一条连接。只认会话；被断开的客户端通常马上重连。
func (s *server) handleCloseConnection(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if err := s.cfg.Connections.Close(r.Context(), r.PathValue("id")); err != nil {
		s.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleCloseUserConnections 断开认出是这个用户的全部连接，返回条数。用户不存在与没有连接一样是 0：连接列表里只有 id，
// 查用户表只为区分这两种没有意义。
func (s *server) handleCloseUserConnections(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	id, ok := s.pathID(w, r, user.ErrNotFound)
	if !ok {
		return
	}
	n, err := s.cfg.Connections.CloseUser(r.Context(), id)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"closed": n})
}
