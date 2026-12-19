package httpapi

import (
	"context"
	"net/http"

	"github.com/KnifelfStudio/cantabox/internal/auth"
	"github.com/KnifelfStudio/cantabox/internal/panelhttps"
)

// PanelHTTPSService 是设置页要显示的面板 HTTPS 状态，由 *panelhttps.Service 实现。
type PanelHTTPSService interface {
	Status(ctx context.Context) (panelhttps.Status, error)
}

// handleRestartPanel 让面板优雅地停下并重新执行自己，保存的面板端口、面板路径等设置随之生效。
// 先回 202 再停：优雅关闭会等这个请求写完。只认登录会话：它会中断所有代理连接。
func (s *server) handleRestartPanel(w http.ResponseWriter, _ *http.Request, _ auth.Principal) {
	w.WriteHeader(http.StatusAccepted)
	s.cfg.Restart()
}
