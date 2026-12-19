package httpapi

import (
	"context"
	"net/http"

	"github.com/KnifelfStudio/cantabox/internal/auth"
	"github.com/KnifelfStudio/cantabox/internal/traffic"
)

// TrafficService 是流量路由需要的能力，由 *traffic.Service 实现。
type TrafficService interface {
	Report(ctx context.Context) (traffic.Report, error)
	History(ctx context.Context, r traffic.Range) (traffic.History, error)
}

type userTrafficResponse struct {
	UserID    int64 `json:"user_id"`
	UpBytes   int64 `json:"up_bytes"`
	DownBytes int64 `json:"down_bytes"`
}

type trafficResponse struct {
	// Available 为 false 时数字不会再增长，Reason 说明原因：unsupported（核心没编译统计接口）或 not_running。
	Available bool                  `json:"available"`
	Reason    string                `json:"reason"`
	Users     []userTrafficResponse `json:"users"`
}

// handleTraffic 返回各用户当前周期的累计流量。只有字节数，不含凭据，所以令牌也可以读（与入站列表同理）。
// 没有流量记录的用户不在其中，前端按 0 处理。
func (s *server) handleTraffic(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	rep, err := s.cfg.Traffic.Report(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	out := trafficResponse{Available: rep.Available, Reason: rep.Reason, Users: make([]userTrafficResponse, 0, len(rep.Users))}
	for _, u := range rep.Users {
		out.Users = append(out.Users, userTrafficResponse{UserID: u.UserID, UpBytes: u.Up, DownBytes: u.Down})
	}
	writeJSON(w, http.StatusOK, out)
}

// seriesResponse 的两个数组与 buckets 逐项对应。
type seriesResponse struct {
	UpBytes   []int64 `json:"up_bytes"`
	DownBytes []int64 `json:"down_bytes"`
}

type userSeriesResponse struct {
	UserID int64 `json:"user_id"`
	seriesResponse
}

type trafficHistoryResponse struct {
	Unit    traffic.Unit         `json:"unit"`
	Buckets []string             `json:"buckets"`
	Total   seriesResponse       `json:"total"`
	Users   []userSeriesResponse `json:"users"`
}

// handleTrafficHistory 返回按天或按月汇总的流量历史（总量与按用户）。范围见 traffic.ParseRange，缺省最近 30 天。
// 与 /traffic 一样只有字节数，令牌也可以读。
func (s *server) handleTrafficHistory(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	name := r.URL.Query().Get("range")
	if name == "" {
		name = traffic.DefaultRange
	}
	rg, ok := traffic.ParseRange(name)
	if !ok {
		s.writeError(w, r, &httpError{http.StatusBadRequest, "invalid_input", "range must be one of 7d, 30d, 90d, 12m"})
		return
	}
	h, err := s.cfg.Traffic.History(r.Context(), rg)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	out := trafficHistoryResponse{
		Unit:    h.Unit,
		Buckets: h.Buckets,
		Total:   seriesResponse{UpBytes: h.Total.Up, DownBytes: h.Total.Down},
		Users:   make([]userSeriesResponse, 0, len(h.Users)),
	}
	for _, u := range h.Users {
		out.Users = append(out.Users, userSeriesResponse{UserID: u.UserID, seriesResponse: seriesResponse{UpBytes: u.Up, DownBytes: u.Down}})
	}
	writeJSON(w, http.StatusOK, out)
}
