package httpapi

import (
	"context"
	"net/http"

	"github.com/knifelf/3s-ui/internal/auth"
)

// CoreTemplateService 是设置里「核心模板」需要的能力，由 app 实现：保存要同时碰设置与核心（同一个事务里落库并 Apply）。
type CoreTemplateService interface {
	Template(ctx context.Context) (string, error)
	// SetTemplate 保存模板并返回保存后的文本；形状不对返回 *core.InputError，sing-box 拒绝返回 *core.CheckError，核心起不来返回 *core.ActivationError，后两种都已整体回滚。
	SetTemplate(ctx context.Context, text string) (string, error)
}

type coreTemplateBody struct {
	Template string `json:"template"`
}

func (s *server) handleGetCoreTemplate(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	text, err := s.cfg.CoreTemplate.Template(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store") // 模板里可能有 Clash API 的密钥之类
	writeJSON(w, http.StatusOK, coreTemplateBody{Template: text})
}

// handleUpdateCoreTemplate 整体替换模板。内容变了会重启核心（见 CoreTemplateService.SetTemplate），错误与其他配置变更同一套。
func (s *server) handleUpdateCoreTemplate(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req coreTemplateBody
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	// 重启核心做到一半不能因为客户端断开而中止，与启停核心同理。
	text, err := s.cfg.CoreTemplate.SetTemplate(context.WithoutCancel(r.Context()), req.Template)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, coreTemplateBody{Template: text})
}
