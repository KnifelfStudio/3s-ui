package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/auth"
	"github.com/KnifelfStudio/cantabox/internal/subscription"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

// SubscriptionService 是订阅端点与订阅地址需要的能力，由 *subscription.Service 实现。
type SubscriptionService interface {
	Render(ctx context.Context, req subscription.Request) (subscription.Result, error)
	// Info 是订阅详情页上的用量与状态；令牌无效、用户停用是 subscription.ErrNotFound。
	Info(ctx context.Context, token string) (subscription.Info, error)
	// Valid 只验令牌（详情页的资源文件用），不能用是 subscription.ErrNotFound。
	Valid(ctx context.Context, token string) error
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
// 订阅里规则集的下载地址在它下面：/sub/<令牌>/rules/<文件名>（见 handleRuleSet）；
// 详情页的前端资源也在它下面：/sub/<令牌>/assets/<文件名>（见 handleSubscriptionAsset）。
const (
	subscriptionPath = "sub/"
	ruleSetPath      = "rules/"
	assetsPath       = "assets/"
)

// subscriptionPage 是订阅详情页：前端构建的第二个入口（web/sub.html），与面板的 index.html 共用 assets/。
const subscriptionPage = "sub.html"

// handleSubscription 是客户端拉取订阅的端点。它不走面板的鉴权，只凭地址里的令牌（192 位随机串，见 user.NewSubToken）：
// 客户端没有会话也不该持有 API Token。令牌无效与用户被停用都是同样的 404，与面板路径之外任何不存在的路径无从区分。
// 地址里有令牌，所以这里不用 writeError（它会把路径记进日志）。
func (s *server) handleSubscription(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.NotFound(w, r)
		return
	}
	token := r.PathValue("token")
	if wantsPage(r) && s.serveSubscriptionPage(w, r, token) {
		return
	}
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
	// 同一个地址按 Accept 给详情页或订阅，缓存要按它区分。只在成功时带：无效令牌的 404 必须与面板之外
	// 不存在的路径一字不差，多一个头就能被认出这里有端点。
	w.Header().Add("Vary", "Accept")
	w.Header().Set("Content-Type", res.ContentType)
	w.Header().Set("Cache-Control", "no-store") // 内容里是用户的凭据
	_, _ = w.Write(res.Body)
}

// wantsPage 判断这次请求要的是详情页：浏览器打开地址时 Accept 带 text/html，订阅客户端要的是配置，都不带它
// （发 */* 或不发）。按 Accept 而不按 UA 分：客户端与浏览器的 UA 都五花八门，Accept 是浏览器导航的固定行为。
// 地址上带了 ?format=（哪怕是空值）就给原文：后台分享弹窗里指定格式的地址在浏览器里打开，仍能看到配置本身。
func wantsPage(r *http.Request) bool {
	return !r.URL.Query().Has("format") && strings.Contains(r.Header.Get("Accept"), "text/html")
}

// subPageData 是注入详情页的数据，字段名与用户 API 一致，前端复用同一套格式化。
type subPageData struct {
	Name       string     `json:"name"`
	State      user.State `json:"state"`
	UpBytes    int64      `json:"up_bytes"`
	DownBytes  int64      `json:"down_bytes"`
	UsedBytes  int64      `json:"used_bytes"`
	QuotaBytes int64      `json:"quota_bytes"`
	ExpiresAt  *time.Time `json:"expires_at"`
	ResetDay   int        `json:"reset_day"`
}

// serveSubscriptionPage 送详情页：sub.html 注入 <base href="/sub/<令牌>/">（页面的相对资源因此落在令牌之下，
// 不引用面板路径下的那份：那会把面板入口告诉每个订阅者）与 JSON 数据（页面不另发请求）。
// 前端没构建（没有 sub.html，只跑 go 的开发环境与测试）时返回 false，由调用方照旧送订阅，而不是给浏览器一个错误。
func (s *server) serveSubscriptionPage(w http.ResponseWriter, r *http.Request, token string) bool {
	page, err := fs.ReadFile(s.cfg.Static, subscriptionPage)
	if err != nil {
		return false
	}
	info, err := s.cfg.Subscriptions.Info(r.Context(), token)
	switch {
	case errors.Is(err, subscription.ErrNotFound):
		http.NotFound(w, r)
		return true
	case err != nil:
		s.cfg.Log.Error("subscription page", "err", err) // 不记路径：里面有令牌
		http.Error(w, "internal error", http.StatusInternalServerError)
		return true
	}
	// encoding/json 缺省把 < > & 转义成 \u003c 之类，用户名里的 </script> 跳不出这个元素。
	data, err := json.Marshal(subPageData{
		Name: info.Name, State: info.State, UpBytes: info.Up, DownBytes: info.Down, UsedBytes: info.Up + info.Down,
		QuotaBytes: info.QuotaBytes, ExpiresAt: info.ExpiresAt, ResetDay: info.ResetDay,
	})
	if err != nil {
		s.cfg.Log.Error("subscription page", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return true
	}
	page, ok := injectHead(page, baseHref("/"+subscriptionPath+url.PathEscape(token)+"/")+
		`<script type="application/json" id="sub-data">`+string(data)+`</script>`)
	if !ok {
		s.cfg.Log.Error("subscription page has no <head> to inject into")
		return false
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store") // 页面里有用户的用量与订阅地址
	w.Header().Add("Vary", "Accept")            // 同 handleSubscription：只在成功时带
	if r.Method != http.MethodHead {
		_, _ = w.Write(page)
	}
	return true
}

// handleSubscriptionAsset 送详情页引用的前端资源（构建产物的 assets/）。与规则集一样只凭令牌：没有有效令牌、
// 文件不存在、方法不对都是默认的 404，否则一个固定的资源地址就能认出这里是面板。
func (s *server) handleSubscriptionAsset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.NotFound(w, r)
		return
	}
	err := s.cfg.Subscriptions.Valid(r.Context(), r.PathValue("token"))
	switch {
	case errors.Is(err, subscription.ErrNotFound):
		http.NotFound(w, r)
		return
	case err != nil:
		s.cfg.Log.Error("subscription asset", "err", err) // 不记路径：里面有令牌
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	// 文件名里的 ..（含 %2e%2e%2f 解码出的）让路径不合法，fs.Stat 报错，同样 404。
	name := assetsPath + r.PathValue("file")
	if fi, err := fs.Stat(s.cfg.Static, name); err != nil || !fi.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	http.ServeFileFS(w, r, s.cfg.Static, name)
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
