package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/auth"
	"github.com/KnifelfStudio/cantabox/internal/diag"
)

// DiagService 是体检路由需要的能力，由 *diag.Service 实现。
type DiagService interface {
	Run(ctx context.Context, requestHost string) (diag.Report, error)
}

// diagTimeout 是一次体检的总期限：单项各有超时，这里兜住入站很多又大多连不上的情况。
const diagTimeout = 45 * time.Second

type diagLinkResponse struct {
	Target string `json:"target"`
	ID     int64  `json:"id,omitempty"`
	Tab    string `json:"tab,omitempty"`
}

type diagFindingResponse struct {
	Check  string            `json:"check"`
	Status diag.Status       `json:"status"`
	Code   string            `json:"code"`
	Params map[string]string `json:"params"`
	Link   *diagLinkResponse `json:"link"`
}

type diagSubjectResponse struct {
	Kind     string                `json:"kind"`
	ID       int64                 `json:"id"`
	Name     string                `json:"name"`
	Findings []diagFindingResponse `json:"findings"`
}

type diagResponse struct {
	RanAt    time.Time             `json:"ran_at"`
	Subjects []diagSubjectResponse `json:"subjects"`
}

func diagBody(rep diag.Report) diagResponse {
	out := diagResponse{RanAt: rep.RanAt, Subjects: make([]diagSubjectResponse, 0, len(rep.Subjects))}
	for _, s := range rep.Subjects {
		sub := diagSubjectResponse{Kind: s.Kind, ID: s.ID, Name: s.Name, Findings: make([]diagFindingResponse, 0, len(s.Findings))}
		for _, f := range s.Findings {
			r := diagFindingResponse{Check: f.Check, Status: f.Status, Code: f.Code, Params: f.Params}
			if r.Params == nil {
				r.Params = map[string]string{}
			}
			if l := f.Link; l != nil {
				r.Link = &diagLinkResponse{Target: l.Target, ID: l.ID, Tab: l.Tab}
			}
			sub.Findings = append(sub.Findings, r)
		}
		out.Subjects = append(out.Subjects, sub)
	}
	return out
}

// handleDiagnostics 运行一次体检。只认会话：它让服务器对外发请求，并用用户的凭据拨号。
func (s *server) handleDiagnostics(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	ctx, cancel := context.WithTimeout(r.Context(), diagTimeout)
	defer cancel()
	rep, err := s.cfg.Diag.Run(ctx, r.Host)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, diagBody(rep))
}
