package httpapi

import (
	"context"
	"net/http"

	"github.com/KnifelfStudio/cantabox/internal/auth"
	"github.com/KnifelfStudio/cantabox/internal/core"
)

// CoreService 是 sing-box 核心管理路由需要的能力，由 *core.Manager 实现。
type CoreService interface {
	Status(ctx context.Context) core.Status
	Start(ctx context.Context) error
	Stop(ctx context.Context) error
	Restart(ctx context.Context) error
}

type coreStatusResponse struct {
	State         string `json:"state"` // not_installed / stopped / starting / running / failed
	PID           int    `json:"pid"`   // 进程不在运行时为 0
	Version       string `json:"version"`
	UptimeSeconds int64  `json:"uptime_seconds"`
	Restarts      int    `json:"restarts"`
	LastError     string `json:"last_error"`
}

func newCoreStatusResponse(st core.Status) coreStatusResponse {
	return coreStatusResponse{
		State: string(st.State), PID: st.PID, Version: st.Version,
		UptimeSeconds: int64(st.Uptime.Seconds()), Restarts: st.Restarts, LastError: st.LastError,
	}
}

func (s *server) handleCoreStatus(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	writeJSON(w, http.StatusOK, newCoreStatusResponse(s.cfg.Core.Status(r.Context())))
}

// coreAction 把"启动/停止/重启"包装成 handler：执行后返回最新状态，前端不用再多请求一次。
func (s *server) coreAction(do func(context.Context) error) authedHandler {
	return func(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
		// 操作做到一半不能因为客户端断开而中止（比如重启停了旧进程还没拉起新的），
		// 各操作自己有时间上限，所以脱离请求的取消是安全的。
		err := do(context.WithoutCancel(r.Context()))
		if err != nil {
			s.writeError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, newCoreStatusResponse(s.cfg.Core.Status(r.Context())))
	}
}
