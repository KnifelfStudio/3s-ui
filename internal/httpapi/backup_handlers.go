package httpapi

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/auth"
	"github.com/KnifelfStudio/cantabox/internal/backup"
)

// BackupService 是备份路由需要的能力，由 *backup.Service 实现。
type BackupService interface {
	Export(ctx context.Context, passphrase string) (*backup.Archive, error)
	Import(ctx context.Context, r io.Reader, passphrase string) (backup.Restored, error)
}

const (
	// maxBackupBytes 是上传的备份（连同 multipart 的少量开销）的上限。单用户面板的备份一般只有几 MB。
	maxBackupBytes = 512 << 20
	// maxFieldBytes 是 multipart 里文本字段（口令）的上限。
	maxFieldBytes = 4 << 10
)

type exportRequest struct {
	Passphrase string `json:"passphrase"` // 空表示不加密
}

// handleExportBackup 返回备份文件。备份里有全部私钥、主密钥、TOTP 密钥与凭据，所以只认登录会话；
// 用 POST，响应是文件下载流而不是 JSON，不缓存。
func (s *server) handleExportBackup(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req exportRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	a, err := s.cfg.Backup.Export(r.Context(), req.Passphrase)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	defer a.Close()
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": a.Name}))
	h.Set("Content-Length", strconv.FormatInt(a.Size, 10))
	h.Set("Cache-Control", "no-store")
	if _, err := io.Copy(w, a); err != nil {
		s.cfg.Log.Warn("send backup", "err", err) // 头已发出，只能记下
	}
}

type restoreResponse struct {
	// PanelPath 是恢复后的面板路径（备份里的那个）：面板重启后只在这个路径下可用。
	PanelPath string    `json:"panel_path"`
	Username  string    `json:"username"`
	CreatedAt time.Time `json:"created_at"`
	// PreRestore 是导入前自动备份的当前数据，相对数据目录。
	PreRestore string `json:"pre_restore"`
}

// handleImportBackup 接收 multipart/form-data：先是文本字段 passphrase（可省略），最后是文件 archive。
// 只认登录会话：它会整体替换管理员与所有凭据。文件流式交给 service，不读进内存；
// passphrase 必须排在文件前面，否则读文件时还不知道口令。
//
// 它是 requireJSON 唯一的例外（注册在 panel 里、requireJSON 之外）：文件只能用 multipart 或原始流上传。
// multipart 是跨站表单也能发的"简单请求"，所以不能只靠 SameSite=Strict 的会话 cookie（同主机另一个端口上的页面算同站）：
// 另外要求自定义请求头（requireXHR），跨源的页面发它必须先过 CORS 预检，而面板不放行。
func (s *server) handleImportBackup(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBackupBytes)
	mr, err := r.MultipartReader()
	if err != nil {
		s.writeError(w, r, &httpError{http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be multipart/form-data"})
		return
	}
	fields := map[string]string{}
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			s.writeError(w, r, &httpError{http.StatusBadRequest, "bad_request", "the archive file is missing"})
			return
		}
		if err != nil {
			s.writeError(w, r, uploadError(err))
			return
		}
		switch name := part.FormName(); name {
		case "passphrase":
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
		case "archive":
			res, err := s.cfg.Backup.Import(r.Context(), part, fields["passphrase"])
			if err != nil {
				s.writeError(w, r, err)
				return
			}
			writeJSON(w, http.StatusOK, restoreResponse{PanelPath: res.PanelPath, Username: res.Username, CreatedAt: res.CreatedAt, PreRestore: res.PreRestore})
			return
		default:
			s.writeError(w, r, &httpError{http.StatusBadRequest, "bad_request", "unknown field " + strconv.Quote(name)})
			return
		}
	}
}

func uploadError(err error) error {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return err // writeError 映射成 413
	}
	return &httpError{http.StatusBadRequest, "bad_request", "the upload is not valid multipart/form-data"}
}

// BackupScheduleService 是定时备份路由需要的能力，由 *backup.Scheduler 实现。
type BackupScheduleService interface {
	Get(ctx context.Context) (backup.ScheduleView, error)
	Update(ctx context.Context, in backup.ScheduleInput) (backup.ScheduleView, error)
	RunNow(ctx context.Context) error
	Targets() []backup.TargetSpec
}

// targetFieldResponse 描述目标的一项配置，前端按它渲染表单。秘密字段的值绝不返回，只有 scheduleResponse.Set 里的"已设置"。
type targetFieldResponse struct {
	ID       string   `json:"id"`
	Label    string   `json:"label"`
	Secret   bool     `json:"secret"`
	Required bool     `json:"required"`
	Hint     string   `json:"hint"`
	Options  []string `json:"options"`
}

type targetResponse struct {
	ID     string                `json:"id"`
	Name   string                `json:"name"`
	Remote bool                  `json:"remote"` // 必须设口令
	Fields []targetFieldResponse `json:"fields"`
}

type backupStatusResponse struct {
	LastRunAt *time.Time `json:"last_run_at"`
	LastOKAt  *time.Time `json:"last_ok_at"`
	LastError string     `json:"last_error"`
	LastFile  string     `json:"last_file"`
	LastSize  int64      `json:"last_size"`
	Files     int        `json:"files"`
}

// scheduleResponse 没有口令与秘密字段的值：Config 只有普通字段，Set 是当前目标的秘密字段是否已设置。
type scheduleResponse struct {
	Enabled       bool                 `json:"enabled"`
	EveryHours    int                  `json:"every_hours"`
	Keep          int                  `json:"keep"`
	Target        string               `json:"target"`
	Config        map[string]string    `json:"config"`
	Set           map[string]bool      `json:"set"`
	PassphraseSet bool                 `json:"passphrase_set"`
	Configured    bool                 `json:"configured"`
	Running       bool                 `json:"running"`
	NextRunAt     *time.Time           `json:"next_run_at"`
	Status        backupStatusResponse `json:"status"`
	Targets       []targetResponse     `json:"targets"`
}

func timeOrNil(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func (s *server) scheduleResponse(v backup.ScheduleView) scheduleResponse {
	out := scheduleResponse{
		Enabled: v.Schedule.Enabled, EveryHours: v.Schedule.EveryHours, Keep: v.Schedule.Keep, Target: v.Schedule.Target,
		Config: v.Schedule.Config, Set: v.Set, PassphraseSet: v.PassphraseSet, Configured: v.Configured, Running: v.Running,
		NextRunAt: timeOrNil(v.NextRun),
		Status: backupStatusResponse{
			LastRunAt: timeOrNil(v.Status.LastRunAt), LastOKAt: timeOrNil(v.Status.LastOKAt), LastError: v.Status.LastError,
			LastFile: v.Status.LastFile, LastSize: v.Status.LastSize, Files: v.Status.Files,
		},
	}
	if out.Config == nil {
		out.Config = map[string]string{}
	}
	for _, t := range s.cfg.BackupSchedule.Targets() {
		tr := targetResponse{ID: t.ID, Name: t.Name, Remote: t.Remote, Fields: make([]targetFieldResponse, 0, len(t.Fields))}
		for _, f := range t.Fields {
			tr.Fields = append(tr.Fields, targetFieldResponse{ID: f.ID, Label: f.Label, Secret: f.Secret, Required: f.Required, Hint: f.Hint, Options: append([]string{}, f.Options...)})
		}
		out.Targets = append(out.Targets, tr)
	}
	return out
}

func (s *server) handleGetBackupSchedule(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	v, err := s.cfg.BackupSchedule.Get(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, s.scheduleResponse(v))
}

// scheduleRequest 整体替换计划。config 是所选目标的全部字段：秘密字段留空保持原值，其余以提交的为准；
// passphrase 留空保持，clear_passphrase 清除。
type scheduleRequest struct {
	Enabled         bool              `json:"enabled"`
	EveryHours      int               `json:"every_hours"`
	Keep            int               `json:"keep"`
	Target          string            `json:"target"`
	Config          map[string]string `json:"config"`
	Passphrase      string            `json:"passphrase"`
	ClearPassphrase bool              `json:"clear_passphrase"`
}

func (s *server) handleUpdateBackupSchedule(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req scheduleRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	in := backup.ScheduleInput{
		Enabled: req.Enabled, EveryHours: req.EveryHours, Keep: req.Keep, Target: req.Target, Config: req.Config,
		Passphrase: req.Passphrase, ClearPassphrase: req.ClearPassphrase,
	}
	v, err := s.cfg.BackupSchedule.Update(r.Context(), in)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, s.scheduleResponse(v))
}

// handleRunBackup 立即执行一次（不论计划是否启用），202 后在后台进行，结果看 GET 的 status；已有一次在进行时 409。
func (s *server) handleRunBackup(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if err := s.cfg.BackupSchedule.RunNow(r.Context()); err != nil {
		s.writeError(w, r, err)
		return
	}
	v, err := s.cfg.BackupSchedule.Get(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, s.scheduleResponse(v))
}
