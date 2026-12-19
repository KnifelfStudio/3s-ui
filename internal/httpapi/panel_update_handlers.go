package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/auth"
	"github.com/KnifelfStudio/cantabox/internal/selfupdate"
)

// PanelUpdateService 是面板版本与自更新路由需要的能力，由 *selfupdate.Service 实现。
type PanelUpdateService interface {
	Status(ctx context.Context) (selfupdate.View, error)
	SetRepo(ctx context.Context, repo string) (string, error)
	Update(ctx context.Context, version string) error
}

type panelReleaseResponse struct {
	Version     string    `json:"version"`
	Tag         string    `json:"tag"`
	PublishedAt time.Time `json:"published_at"`
	Asset       string    `json:"asset"` // 空：没有本机架构的包
	Size        int64     `json:"size"`
	HasDigest   bool      `json:"has_digest"`
}

type panelUpdateOpResponse struct {
	Target    string    `json:"target"`
	Stage     string    `json:"stage"` // downloading / verifying / switching / restarting
	StartedAt time.Time `json:"started_at"`
}

type panelUpdateResultResponse struct {
	From    string    `json:"from"`
	To      string    `json:"to"`
	OK      bool      `json:"ok"`
	Code    string    `json:"code"` // update_failed / rolled_back
	Message string    `json:"message"`
	At      time.Time `json:"at"`
}

type panelVersionResponse struct {
	Version   string                `json:"version"`
	Deploy    string                `json:"deploy"` // docker / systemd / other
	Repo      string                `json:"repo"`
	Latest    *panelReleaseResponse `json:"latest"`
	Newer     bool                  `json:"newer"`
	CanUpdate bool                  `json:"can_update"`
	// Reason 是不能一键更新的原因：docker / not_systemd / dev_build / no_asset / no_digest / too_large。
	Reason string `json:"reason"`
	// DockerCommand 只在 Docker 部署下给出：更新要在宿主机上换镜像。
	DockerCommand string                     `json:"docker_command,omitempty"`
	CheckError    string                     `json:"check_error"`
	CheckedAt     time.Time                  `json:"checked_at"`
	Op            *panelUpdateOpResponse     `json:"op"`
	Last          *panelUpdateResultResponse `json:"last"`
}

func toPanelVersionResponse(v selfupdate.View) panelVersionResponse {
	out := panelVersionResponse{Version: v.Version, Deploy: string(v.Deploy), Repo: v.Repo, Newer: v.Newer, CanUpdate: v.CanUpdate, Reason: v.Reason, CheckedAt: v.CheckedAt}
	if v.Deploy == selfupdate.DeployDocker {
		out.DockerCommand = selfupdate.DockerCommand
	}
	if v.CheckErr != nil {
		out.CheckError = v.CheckErr.Error()
	}
	if r := v.Latest; r != nil {
		out.Latest = &panelReleaseResponse{Version: r.Version, Tag: r.Tag, PublishedAt: r.PublishedAt, Asset: r.Asset, Size: r.Size, HasDigest: r.SHA256 != ""}
	}
	if op := v.Op; op != nil {
		out.Op = &panelUpdateOpResponse{Target: op.Target, Stage: string(op.Stage), StartedAt: op.StartedAt}
	}
	if r := v.Last; r != nil {
		out.Last = &panelUpdateResultResponse{From: r.From, To: r.To, OK: r.OK, Code: r.Code, Message: r.Message, At: r.At}
	}
	return out
}

// handlePanelVersion 令牌也可读：版本号、部署方式与发行版，没有凭据。
func (s *server) handlePanelVersion(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	v, err := s.cfg.PanelUpdate.Status(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toPanelVersionResponse(v))
}

type panelReleaseSourceRequest struct {
	Repo string `json:"repo"`
}

// handleSetPanelReleaseSource 只认登录会话：它只决定从哪里看新版本。
func (s *server) handleSetPanelReleaseSource(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req panelReleaseSourceRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	repo, err := s.cfg.PanelUpdate.SetRepo(r.Context(), req.Repo)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, panelReleaseSourceRequest{Repo: repo})
}

type panelUpdateRequest struct {
	Version string `json:"version"` // 页面上看到的最新版本，不是它就拒绝
}

// handleUpdatePanel 只认登录会话：它让面板下载并运行一个新的二进制。202：在后台进行，之后面板会重启，进度与结果看 GET。
func (s *server) handleUpdatePanel(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req panelUpdateRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	if err := s.cfg.PanelUpdate.Update(r.Context(), req.Version); err != nil {
		s.writeError(w, r, err)
		return
	}
	v, err := s.cfg.PanelUpdate.Status(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, toPanelVersionResponse(v))
}
