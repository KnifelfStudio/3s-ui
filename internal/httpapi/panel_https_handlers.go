package httpapi

import (
	"context"
	"net/http"

	"github.com/knifelf/3s-ui/internal/auth"
	"github.com/knifelf/3s-ui/internal/panelhttps"
)

// PanelHTTPSService 是面板 HTTPS 路由需要的能力，由 *panelhttps.Service 实现。
type PanelHTTPSService interface {
	Get(ctx context.Context) (panelhttps.Status, error)
	Update(ctx context.Context, set panelhttps.Settings) (panelhttps.Status, error)
}

type panelHTTPSResponse struct {
	// CertID 与 Port 是保存的设置，重启面板后生效；CertID 为 0 表示关。
	CertID int64 `json:"cert_id"`
	Port   int   `json:"port"`
	// Domain 是选用的证书的域名（可能是泛域名），关着时为空。
	Domain string `json:"domain"`
	// ActivePort 是这次启动时用的 HTTPS 端口，State 说的就是它。
	ActivePort int `json:"active_port"`
	// HTTPPort 是面板 HTTP 监听的端口：关掉 HTTPS 后页面从 HTTPS 端口换回 HTTP 时用。
	HTTPPort int `json:"http_port"`
	// RestartRequired 表示保存的设置与这次启动时用的不同。
	RestartRequired bool `json:"restart_required"`
	// State 是 off / on / error（启动时选了证书却没在监听，面板只有 HTTP）。
	State string `json:"state"`
	// Error 在 error 时是原因；在 on 时非空表示证书文件最近一次读取失败，出示的仍是上一份。
	Error string `json:"error"`
}

func (s *server) toPanelHTTPSResponse(st panelhttps.Status) panelHTTPSResponse {
	return panelHTTPSResponse{
		CertID: st.CertID, Port: st.Port, Domain: st.Domain, ActivePort: st.ActivePort, HTTPPort: s.cfg.HTTPPort,
		RestartRequired: st.RestartRequired, State: string(st.State), Error: st.Error,
	}
}

type panelHTTPSRequest struct {
	CertID int64 `json:"cert_id"`
	Port   int   `json:"port"`
}

func (s *server) handleGetPanelHTTPS(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	st, err := s.cfg.PanelHTTPS.Get(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, s.toPanelHTTPSResponse(st))
}

// handleUpdatePanelHTTPS 只认登录会话：它改变面板的访问方式。只保存，重启面板后生效。
func (s *server) handleUpdatePanelHTTPS(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req panelHTTPSRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	st, err := s.cfg.PanelHTTPS.Update(r.Context(), panelhttps.Settings{CertID: req.CertID, Port: req.Port})
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, s.toPanelHTTPSResponse(st))
}

// handleRestartPanel 让面板优雅地停下并重新执行自己，保存的面板 HTTPS、PROXY protocol 等设置随之生效。
// 先回 202 再停：优雅关闭会等这个请求写完。只认登录会话：它会中断所有代理连接。
func (s *server) handleRestartPanel(w http.ResponseWriter, _ *http.Request, _ auth.Principal) {
	w.WriteHeader(http.StatusAccepted)
	s.cfg.Restart()
}
