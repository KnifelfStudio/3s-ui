package httpapi

import (
	"context"
	"net/http"

	"github.com/knifelf/3s-ui/internal/auth"
	"github.com/knifelf/3s-ui/internal/settings"
)

// SettingsService 是设置路由需要的能力，由 *settings.Service 实现。
type SettingsService interface {
	Get(ctx context.Context) (settings.Values, error)
	Update(ctx context.Context, v settings.Values) (settings.Values, error)
}

type settingsResponse struct {
	// NodeAddress 为空表示自动：取面板对外地址的主机，再没有就取访问面板用的主机。
	NodeAddress string `json:"node_address"`
	PublicURL   string `json:"public_url"`
	// PanelPath 是保存的面板路径；与这次启动用的不同时，重启面板后生效。
	PanelPath string `json:"panel_path"`
	// ProxyProtocol 重启面板后生效。
	ProxyProtocol bool `json:"proxy_protocol"`
	// CoreBinaryPath 为空表示由核心版本管理决定（见 core.Versions）；填了则用它，版本管理不接管。保存后用核心页的"重启"换用新的核心。
	CoreBinaryPath string `json:"core_binary_path"`
}

func toSettingsResponse(v settings.Values) settingsResponse {
	return settingsResponse{NodeAddress: v.NodeAddress, PublicURL: v.PublicURL, PanelPath: v.PanelPath, ProxyProtocol: v.ProxyProtocol, CoreBinaryPath: v.CoreBinaryPath}
}

// settingsRequest 是整体替换，不是补丁：漏写的字段按空处理（清掉那一项），所以前端总是回传完整的表单。
type settingsRequest struct {
	NodeAddress    string `json:"node_address"`
	PublicURL      string `json:"public_url"`
	PanelPath      string `json:"panel_path"`
	ProxyProtocol  bool   `json:"proxy_protocol"`
	CoreBinaryPath string `json:"core_binary_path"`
}

func (s *server) handleGetSettings(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	v, err := s.cfg.Settings.Get(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toSettingsResponse(v))
}

// handleUpdateSettings 只认登录会话：改核心路径等于让面板运行任意程序。
func (s *server) handleUpdateSettings(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req settingsRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	saved, err := s.cfg.Settings.Update(r.Context(), settings.Values{
		NodeAddress: req.NodeAddress, PublicURL: req.PublicURL, PanelPath: req.PanelPath, ProxyProtocol: req.ProxyProtocol, CoreBinaryPath: req.CoreBinaryPath,
	})
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toSettingsResponse(saved))
}
