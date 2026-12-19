package httpapi

import (
	"context"
	"net/http"

	"github.com/KnifelfStudio/cantabox/internal/auth"
	"github.com/KnifelfStudio/cantabox/internal/settings"
)

// SettingsService 是设置路由需要的能力，由 *settings.Service 实现。
type SettingsService interface {
	Get(ctx context.Context) (settings.Values, error)
	Update(ctx context.Context, v settings.Values) (settings.Values, error)
	Runtime() settings.Runtime
}

type settingsResponse struct {
	// NodeAddress 为空表示自动：取面板基础域名，再没有就取访问面板用的主机。
	NodeAddress string `json:"node_address"`
	// Domain 是面板基础域名：订阅地址的前缀用它，面板 HTTPS 的证书按它找。
	Domain string `json:"domain"`
	// Port 是保存的面板端口，重启面板后生效。
	Port int `json:"port"`
	// PanelPath 是保存的面板路径；与这次启动用的不同时，重启面板后生效。
	PanelPath string `json:"panel_path"`
	// ActivePort 是这次启动时面板实际监听的端口。
	ActivePort int `json:"active_port"`
	// PortLocked 表示端口由 -listen / PANEL_LISTEN 指定，设置里改不了。
	PortLocked bool `json:"port_locked"`
	// RestartRequired 表示保存的端口与这次启动用的不同（锁定时保存的端口不起作用，不算）。
	RestartRequired bool `json:"restart_required"`
	// HTTPS 是面板端口上 HTTPS 的状态：证书按基础域名现找，不用重启。
	HTTPS httpsResponse `json:"https"`
}

type httpsResponse struct {
	// State 是 off（没设置基础域名）、no_cert（没有覆盖它的已签发证书，只有明文可用）、on（在用证书）、error（找到证书但文件读不出）。
	State string `json:"state"`
	// CertDomain 是在用（或读不出）的证书记录的域名，可能是泛域名。
	CertDomain string `json:"cert_domain"`
	// Error 在 error 时是原因；在 on 时非空表示证书文件最近一次重新读取失败，出示的仍是上一份。
	Error string `json:"error"`
}

// settingsRequest 是整体替换，不是补丁：漏写的字段按空处理（清掉那一项），所以前端总是回传完整的表单。
type settingsRequest struct {
	NodeAddress string `json:"node_address"`
	Domain      string `json:"domain"`
	Port        int    `json:"port"`
	PanelPath   string `json:"panel_path"`
}

func (s *server) settingsView(ctx context.Context, v settings.Values) (settingsResponse, error) {
	https, err := s.cfg.PanelHTTPS.Status(ctx)
	if err != nil {
		return settingsResponse{}, err
	}
	rt := s.cfg.Settings.Runtime()
	return settingsResponse{
		NodeAddress: v.NodeAddress, Domain: v.Domain, Port: v.Port, PanelPath: v.PanelPath,
		ActivePort: rt.ActivePort, PortLocked: rt.PortLocked, RestartRequired: !rt.PortLocked && v.Port != rt.ActivePort,
		HTTPS: httpsResponse{State: string(https.State), CertDomain: https.CertDomain, Error: https.Error},
	}, nil
}

func (s *server) handleGetSettings(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	v, err := s.cfg.Settings.Get(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	s.writeSettings(w, r, v)
}

// handleUpdateSettings 只认登录会话：它改变面板的访问地址。端口与面板路径保存后，重启面板才生效。
func (s *server) handleUpdateSettings(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req settingsRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	saved, err := s.cfg.Settings.Update(r.Context(), settings.Values{
		NodeAddress: req.NodeAddress, Domain: req.Domain, Port: req.Port, PanelPath: req.PanelPath,
	})
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	s.writeSettings(w, r, saved)
}

func (s *server) writeSettings(w http.ResponseWriter, r *http.Request, v settings.Values) {
	resp, err := s.settingsView(r.Context(), v)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}
