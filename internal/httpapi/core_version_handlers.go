package httpapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/auth"
	"github.com/KnifelfStudio/cantabox/internal/core"
)

// CoreVersionService 是核心版本管理路由需要的能力，由 *core.Versions 实现。
type CoreVersionService interface {
	List(ctx context.Context) (core.VersionsView, error)
	Releases(ctx context.Context) (core.ReleaseList, error)
	SetSource(ctx context.Context, c core.ReleaseSourceConfig) (core.ReleaseSourceConfig, error)
	Install(ctx context.Context, version string, accept bool) error
	Upload(ctx context.Context, r io.Reader, accept bool) error
	Switch(ctx context.Context, id string, accept bool) error
	Rollback(ctx context.Context, accept bool) error
	Delete(ctx context.Context, id string) error
}

// maxCoreUploadBytes 是上传核心（连同 multipart 的少量开销）的上限，与 core 里包的上限一致。
const maxCoreUploadBytes = 201 << 20

type installedVersionResponse struct {
	ID          string    `json:"id"`
	Version     string    `json:"version"`
	V2RayAPI    bool      `json:"v2ray_api"`
	Source      string    `json:"source"`
	InstalledAt time.Time `json:"installed_at"`
	Size        int64     `json:"size"`
}

type versionOpResponse struct {
	Kind      string    `json:"kind"`   // install / upload / switch / rollback
	Target    string    `json:"target"` // 版本号；上传的核心在认出之前为空
	Stage     string    `json:"stage"`  // downloading / verifying / switching
	StartedAt time.Time `json:"started_at"`
}

// versionResultResponse 是最近一次操作的结果。失败时 code/message 与同步接口的错误同一套（前端共用映射）。
type versionResultResponse struct {
	Kind       string    `json:"kind"`
	Target     string    `json:"target"`
	ID         string    `json:"id"` // 装上或切换到的版本；失败时可能已装上但没切换
	OK         bool      `json:"ok"`
	Code       string    `json:"code"`
	Message    string    `json:"message"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
}

type versionsResponse struct {
	// CustomPath 非空：设置里指定了核心路径，版本管理不接管（安装、上传、切换都会被拒绝）。
	CustomPath string                     `json:"custom_path"`
	Current    string                     `json:"current"`
	Previous   string                     `json:"previous"`
	Keep       int                        `json:"keep"`
	Installed  []installedVersionResponse `json:"installed"`
	Op         *versionOpResponse         `json:"op"`
	Last       *versionResultResponse     `json:"last"`
}

func toVersionsResponse(v core.VersionsView) versionsResponse {
	out := versionsResponse{CustomPath: v.CustomPath, Current: v.Current, Previous: v.Previous, Keep: v.Keep, Installed: []installedVersionResponse{}}
	for _, iv := range v.Installed {
		out.Installed = append(out.Installed, installedVersionResponse{ID: iv.ID, Version: iv.Version, V2RayAPI: iv.V2RayAPI, Source: iv.Source, InstalledAt: iv.InstalledAt, Size: iv.Size})
	}
	if op := v.Op; op != nil {
		out.Op = &versionOpResponse{Kind: string(op.Kind), Target: op.Target, Stage: string(op.Stage), StartedAt: op.StartedAt}
	}
	if r := v.Last; r != nil {
		out.Last = &versionResultResponse{Kind: string(r.Kind), Target: r.Target, ID: r.ID, OK: r.Err == nil, StartedAt: r.StartedAt, FinishedAt: r.FinishedAt}
		if r.Err != nil {
			out.Last.Code, out.Last.Message = versionOpError(r.Err)
		}
	}
	return out
}

// versionOpError 把后台操作的错误映射成与同步接口一致的 code（见 writeError）。这里的原话给管理员看：
// 下载失败、sing-box 拒绝配置的原因是排查的关键，里面没有凭据。
func versionOpError(err error) (code, message string) {
	var (
		ie *core.InputError
		ce *core.CheckError
		ae *core.ActivationError
	)
	switch {
	case errors.Is(err, core.ErrNoStats):
		return "core_no_stats", err.Error()
	case errors.Is(err, core.ErrCustomBinary):
		return "core_custom_path", err.Error()
	case errors.As(err, &ie):
		return "invalid_input", ie.Msg
	case errors.As(err, &ce):
		return "config_rejected", ce.Error()
	case errors.As(err, &ae):
		return "core_start_failed", ae.Error()
	}
	return "core_upgrade_failed", err.Error()
}

type releaseResponse struct {
	Version     string    `json:"version"`
	Tag         string    `json:"tag"`
	Prerelease  bool      `json:"prerelease"`
	PublishedAt time.Time `json:"published_at"`
	Asset       string    `json:"asset"` // 空：没有适用于本机的资产
	Size        int64     `json:"size"`
	HasDigest   bool      `json:"has_digest"` // GitHub 给出了 sha256；没有的不能安装
	Newer       bool      `json:"newer"`
	Installed   bool      `json:"installed"`
}

type releasesResponse struct {
	Repo     string            `json:"repo"`
	Asset    string            `json:"asset"`
	OS       string            `json:"os"`
	Arch     string            `json:"arch"`
	Releases []releaseResponse `json:"releases"`
	// Error 非空：这次没取到列表（离线、被墙、限流），页面照常可用，可以手动上传。
	Error     string    `json:"error"`
	FetchedAt time.Time `json:"fetched_at"`
}

func (s *server) handleListCoreVersions(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	v, err := s.cfg.CoreVersions.List(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toVersionsResponse(v))
}

func (s *server) handleListCoreReleases(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	list, err := s.cfg.CoreVersions.Releases(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	out := releasesResponse{Repo: list.Source.Repo, Asset: list.Source.Asset, OS: list.OS, Arch: list.Arch, Releases: []releaseResponse{}, FetchedAt: list.FetchedAt}
	if list.Err != nil {
		out.Error = list.Err.Error()
	}
	for _, rel := range list.Releases {
		out.Releases = append(out.Releases, releaseResponse{
			Version: rel.Version, Tag: rel.Tag, Prerelease: rel.Prerelease, PublishedAt: rel.PublishedAt, Asset: rel.Asset,
			Size: rel.Size, HasDigest: rel.SHA256 != "", Newer: rel.Newer, Installed: rel.Installed,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

type releaseSourceRequest struct {
	Repo  string `json:"repo"`
	Asset string `json:"asset"`
}

// handleSetReleaseSource 只认登录会话：它只决定列表从哪里来，装哪个版本（下载并运行）是另外的操作。
func (s *server) handleSetReleaseSource(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req releaseSourceRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	c, err := s.cfg.CoreVersions.SetSource(r.Context(), core.ReleaseSourceConfig{Repo: req.Repo, Asset: req.Asset})
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, releaseSourceRequest{Repo: c.Repo, Asset: c.Asset})
}

// versionActionRequest 是安装、切换与回滚的 body。AcceptNoStats：新核心没有 with_v2ray_api 时也换（流量统计将不可用）。
type versionActionRequest struct {
	Version       string `json:"version"` // 安装：来源里的版本号
	ID            string `json:"id"`      // 切换：已安装的版本
	AcceptNoStats bool   `json:"accept_no_stats"`
}

// versionAction 包装安装、切换与回滚：它们会让面板运行一个（新的）核心二进制，只认登录会话。
// 202：在后台进行，进度与结果看 GET /core/versions。
func (s *server) versionAction(do func(ctx context.Context, req versionActionRequest) error) authedHandler {
	return func(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
		var req versionActionRequest
		if err := decodeJSON(w, r, &req); err != nil {
			s.writeError(w, r, err)
			return
		}
		if err := do(r.Context(), req); err != nil {
			s.writeError(w, r, err)
			return
		}
		s.acceptedVersions(w, r)
	}
}

func (s *server) acceptedVersions(w http.ResponseWriter, r *http.Request) {
	v, err := s.cfg.CoreVersions.List(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, toVersionsResponse(v))
}

func (s *server) handleInstallCoreVersion(ctx context.Context, req versionActionRequest) error {
	return s.cfg.CoreVersions.Install(ctx, req.Version, req.AcceptNoStats)
}

func (s *server) handleSwitchCoreVersion(ctx context.Context, req versionActionRequest) error {
	return s.cfg.CoreVersions.Switch(ctx, req.ID, req.AcceptNoStats)
}

func (s *server) handleRollbackCoreVersion(ctx context.Context, req versionActionRequest) error {
	return s.cfg.CoreVersions.Rollback(ctx, req.AcceptNoStats)
}

// handleUploadCoreVersion 接收 multipart/form-data：先是文本字段 accept_no_stats（可省略），最后是文件 binary
// （自己编译的 sing-box，或官方的 tar.gz）。只认登录会话，理由同 versionAction；字段必须排在文件前面。
// 与备份导入一样是 requireJSON 的例外，CSRF 的理由见 handleImportBackup。
func (s *server) handleUploadCoreVersion(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	r.Body = http.MaxBytesReader(w, r.Body, maxCoreUploadBytes)
	mr, err := r.MultipartReader()
	if err != nil {
		s.writeError(w, r, &httpError{http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be multipart/form-data"})
		return
	}
	fields := map[string]string{}
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			s.writeError(w, r, &httpError{http.StatusBadRequest, "bad_request", "the binary file is missing"})
			return
		}
		if err != nil {
			s.writeError(w, r, uploadError(err))
			return
		}
		switch name := part.FormName(); name {
		case "accept_no_stats":
			b, err := io.ReadAll(io.LimitReader(part, maxFieldBytes+1))
			if err != nil {
				s.writeError(w, r, uploadError(err))
				return
			}
			if _, dup := fields[name]; dup || len(b) > maxFieldBytes {
				s.writeError(w, r, &httpError{http.StatusBadRequest, "bad_request", "field " + name + " is repeated or too long"})
				return
			}
			fields[name] = string(b)
		case "binary":
			accept, _ := strconv.ParseBool(fields["accept_no_stats"])
			if err := s.cfg.CoreVersions.Upload(r.Context(), part, accept); err != nil {
				s.writeError(w, r, err) // 读文件时超过上限的 *http.MaxBytesError 由 writeError 映射成 413
				return
			}
			s.acceptedVersions(w, r)
			return
		default:
			s.writeError(w, r, &httpError{http.StatusBadRequest, "bad_request", "unknown field " + strconv.Quote(name)})
			return
		}
	}
}

// handleDeleteCoreVersion 删除一个已安装的版本（当前与上一个除外）。不运行程序。
func (s *server) handleDeleteCoreVersion(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if err := s.cfg.CoreVersions.Delete(r.Context(), r.PathValue("id")); err != nil {
		s.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
