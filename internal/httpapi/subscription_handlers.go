package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/knifelf/3s-ui/internal/auth"
	"github.com/knifelf/3s-ui/internal/subscription"
	"github.com/knifelf/3s-ui/internal/user"
)

// SubscriptionService 是订阅端点与订阅地址需要的能力，由 *subscription.Service 实现。
type SubscriptionService interface {
	Render(ctx context.Context, req subscription.Request) (subscription.Result, error)
	RuleSet(ctx context.Context, token, file string) (subscription.RuleSetFile, error)
	URLs(ctx context.Context, path string) (map[int64]string, error)
	Reset(ctx context.Context, userID int64) error
	CustomRules(ctx context.Context) (string, error)
	// SetCustomRules 保存自定义规则并返回保存后的文本；不合法返回 *subscription.InputError。
	SetCustomRules(ctx context.Context, text string) (string, error)
	// Template 与 SetTemplate 读写某种格式（sing-box、clash）的模板；没有模板的格式返回 subscription.ErrNoTemplate，
	// 形状不对返回 *subscription.InputError。
	Template(ctx context.Context, format string) (string, error)
	SetTemplate(ctx context.Context, format, text string) (string, error)
}

// subscriptionPath 是订阅端点的位置：/sub/<令牌>，在面板路径之外（理由见 New）。路由与订阅地址都从它来。
// 订阅里规则集的下载地址在它下面：/sub/<令牌>/rules/<文件名>（见 handleRuleSet）。
const (
	subscriptionPath = "sub/"
	ruleSetPath      = "rules/"
)

// handleSubscription 是客户端拉取订阅的端点。它不走面板的鉴权，只凭地址里的令牌（192 位随机串，见 user.NewSubToken）：
// 客户端没有会话也不该持有 API Token。令牌无效与用户被停用都是同样的 404，与面板路径之外任何不存在的路径无从区分。
// 地址里有令牌，所以这里不用 writeError（它会把路径记进日志）。
func (s *server) handleSubscription(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.NotFound(w, r)
		return
	}
	token := r.PathValue("token")
	res, err := s.cfg.Subscriptions.Render(r.Context(), subscription.Request{
		Token: token, Host: r.Host,
		Format: r.URL.Query().Get("format"), UserAgent: r.UserAgent(),
		RuleSetPath: "/" + subscriptionPath + url.PathEscape(token) + "/" + ruleSetPath,
		Origin:      requestOrigin(r),
	})
	switch {
	case errors.Is(err, subscription.ErrNotFound):
		http.NotFound(w, r)
		return
	case err != nil:
		s.cfg.Log.Error("render subscription", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	for k, v := range res.Headers {
		w.Header().Set(k, v)
	}
	w.Header().Set("Content-Type", res.ContentType)
	w.Header().Set("Cache-Control", "no-store") // 内容里是用户的凭据
	_, _ = w.Write(res.Body)
}

// requestOrigin 是客户端访问这个请求用的源（scheme://host[:port]），协议的判断与 secureRequest 相同。
func requestOrigin(r *http.Request) string {
	if secureRequest(r) {
		return "https://" + r.Host
	}
	return "http://" + r.Host
}

// handleRuleSet 给客户端下载订阅里引用的规则集文件（面板缓存的 geosite/geoip，见 rules.Updater）。
// 与订阅端点一样只凭令牌：没有有效令牌、文件不存在都是同样的默认 404，方法也照此处理。规则集是公开数据，
// 放在令牌之下只是为了不让一个固定的地址暴露这里是面板。http.ServeContent 处理 HEAD、Range 与 If-Modified-Since。
func (s *server) handleRuleSet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.NotFound(w, r)
		return
	}
	f, err := s.cfg.Subscriptions.RuleSet(r.Context(), r.PathValue("token"), r.PathValue("file"))
	switch {
	case errors.Is(err, subscription.ErrNotFound):
		http.NotFound(w, r)
		return
	case err != nil:
		s.cfg.Log.Error("open rule set", "err", err) // 不记路径：里面有令牌
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		s.cfg.Log.Error("stat rule set", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", f.ContentType)
	http.ServeContent(w, r, "", fi.ModTime(), f)
}

// handleResetSubscription 给用户换订阅令牌，旧地址立即失效。与其他用户端点一样只认登录会话；
// 重置只作废凭据、不返回新地址（新地址只能经 POST /share-links 看到）。
func (s *server) handleResetSubscription(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	id, ok := s.pathID(w, r, user.ErrNotFound)
	if !ok {
		return
	}
	if err := s.cfg.Subscriptions.Reset(r.Context(), id); err != nil {
		s.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// customRulesBody 是订阅的自定义规则（Clash 语法的文本，见 rules.ParseCustom）。
type customRulesBody struct {
	Rules string `json:"rules"`
}

func (s *server) handleGetCustomRules(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	text, err := s.cfg.Subscriptions.CustomRules(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, customRulesBody{Rules: text})
}

// handleUpdateCustomRules 整体替换自定义规则；只影响之后拉取的订阅，不重启核心。
func (s *server) handleUpdateCustomRules(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req customRulesBody
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	text, err := s.cfg.Subscriptions.SetCustomRules(r.Context(), req.Rules)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, customRulesBody{Rules: text})
}

// templateBody 是订阅模板：sing-box 是 JSON、Clash 是 YAML 的文本，空串表示没有模板。
type templateBody struct {
	Template string `json:"template"`
}

func (s *server) handleGetSubscriptionTemplate(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	text, err := s.cfg.Subscriptions.Template(r.Context(), r.PathValue("format"))
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, templateBody{Template: text})
}

// handleUpdateSubscriptionTemplate 整体替换一种格式的模板；只影响之后拉取的订阅，不重启核心。
func (s *server) handleUpdateSubscriptionTemplate(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req templateBody
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	text, err := s.cfg.Subscriptions.SetTemplate(r.Context(), r.PathValue("format"), req.Template)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, templateBody{Template: text})
}
