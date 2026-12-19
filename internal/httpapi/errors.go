package httpapi

import (
	"cmp"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strconv"

	"github.com/KnifelfStudio/cantabox/internal/agent"
	"github.com/KnifelfStudio/cantabox/internal/auth"
	"github.com/KnifelfStudio/cantabox/internal/backup"
	"github.com/KnifelfStudio/cantabox/internal/cert"
	"github.com/KnifelfStudio/cantabox/internal/conns"
	"github.com/KnifelfStudio/cantabox/internal/core"
	"github.com/KnifelfStudio/cantabox/internal/health"
	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/logbuf"
	"github.com/KnifelfStudio/cantabox/internal/notify"
	"github.com/KnifelfStudio/cantabox/internal/route"
	"github.com/KnifelfStudio/cantabox/internal/rules"
	"github.com/KnifelfStudio/cantabox/internal/selfupdate"
	"github.com/KnifelfStudio/cantabox/internal/settings"
	"github.com/KnifelfStudio/cantabox/internal/subscription"
	"github.com/KnifelfStudio/cantabox/internal/sysinfo"
	"github.com/KnifelfStudio/cantabox/internal/tgbot"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

// httpError 是 HTTP 层自己产生的错误（请求格式不对等），与 service 返回的类型化错误一起在 writeError 里映射。
type httpError struct {
	status  int
	code    string
	message string
}

func (e *httpError) Error() string { return e.message }

type errorBody struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// writeError 是错误到状态码的唯一映射处。未识别的错误一律 500，并且不把内部细节发给客户端。
func (s *server) writeError(w http.ResponseWriter, r *http.Request, err error) {
	var (
		he *httpError
		rl *auth.RateLimitedError
		in *auth.InputError
		ii *inbound.InputError
		ic *inbound.ConflictError
		oi *route.InputError
		oc *route.ConflictError
		we *route.WarpError
		ui *user.InputError
		uc *user.ConflictError
		se *settings.InputError
		ci *cert.InputError
		cc *cert.ConflictError
		ce *core.CheckError
		ae *core.ActivationError
		vi *core.InputError
		bi *backup.InvalidError
		bn *backup.InputError
		mb *http.MaxBytesError
		ni *notify.InputError
		nt *notify.TooSoonError
		ht *health.TooSoonError
		ns *notify.SendError
		ti *tgbot.InputError
		pu *selfupdate.InputError
		bs *subscription.InputError
		ri *rules.InputError
		pn *selfupdate.UnsupportedError
		ai *agent.InputError
	)
	if status, code, message, ok := turnstileError(err); ok {
		writeErrorBody(w, status, code, message)
		return
	}
	switch {
	case errors.As(err, &he):
		writeErrorBody(w, he.status, he.code, he.message)
	case errors.Is(err, auth.ErrUnauthenticated):
		writeErrorBody(w, http.StatusUnauthorized, "unauthorized", "authentication required")
	case errors.Is(err, auth.ErrInvalidCredentials):
		writeErrorBody(w, http.StatusUnauthorized, "invalid_credentials", "invalid username or password")
	case errors.Is(err, auth.ErrTOTPRequired):
		// 用 401：和"凭据不对"同属"没登录成功"，前端据 code 展示验证码输入框。
		writeErrorBody(w, http.StatusUnauthorized, "totp_required", "two-factor code required")
	case errors.Is(err, auth.ErrSessionRequired):
		writeErrorBody(w, http.StatusForbidden, "session_required", "this action needs a login session, API tokens are not allowed")
	case errors.Is(err, auth.ErrCredentialsChangeRequired):
		writeErrorBody(w, http.StatusForbidden, "credentials_change_required", "change the default username and password first")
	case errors.Is(err, auth.ErrInvalidCode):
		writeErrorBody(w, http.StatusBadRequest, "invalid_code", "invalid two-factor code")
	case errors.Is(err, auth.ErrTokenNotFound):
		writeErrorBody(w, http.StatusNotFound, "token_not_found", "no such API token")
	case errors.As(err, &rl):
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(rl.RetryAfter.Seconds()))))
		writeErrorBody(w, http.StatusTooManyRequests, "rate_limited", "too many login attempts")
	case errors.As(err, &in):
		writeErrorBody(w, http.StatusBadRequest, "invalid_input", in.Msg)
	case errors.As(err, &ai):
		writeErrorBody(w, http.StatusBadRequest, "invalid_input", ai.Msg)
	case errors.Is(err, agent.ErrNoEntry):
		writeErrorBody(w, http.StatusNotFound, "memory_entry_not_found", agent.ErrNoEntry.Error())
	case errors.Is(err, agent.ErrMemoryChanged):
		writeErrorBody(w, http.StatusConflict, "memory_changed", agent.ErrMemoryChanged.Error())
	case errors.Is(err, agent.ErrNotConfigured):
		writeErrorBody(w, http.StatusConflict, "agent_not_configured", agent.ErrNotConfigured.Error())
	case errors.As(err, &ii):
		writeErrorBody(w, http.StatusBadRequest, "invalid_input", ii.Msg)
	case errors.As(err, &ic):
		writeErrorBody(w, http.StatusConflict, "conflict", ic.Msg)
	case errors.As(err, &ri):
		writeErrorBody(w, http.StatusBadRequest, "invalid_input", ri.Msg)
	case errors.Is(err, rules.ErrProtected):
		writeErrorBody(w, http.StatusConflict, "subscription_rule_protected", rules.ErrProtected.Error())
	case errors.Is(err, rules.ErrStale):
		writeErrorBody(w, http.StatusConflict, "conflict", rules.ErrStale.Error())
	case errors.Is(err, rules.ErrRowNotFound):
		writeErrorBody(w, http.StatusNotFound, "subscription_rule_not_found", "no such subscription rule")
	case errors.As(err, &oi):
		writeErrorBody(w, http.StatusBadRequest, "invalid_input", oi.Msg)
	case errors.As(err, &oc):
		writeErrorBody(w, http.StatusConflict, "conflict", oc.Msg)
	case errors.As(err, &we):
		// 上游（Cloudflare 未公开的注册接口）的问题，不是请求的问题：502，按种类给不同的码，前端据此说明并建议手动导入。
		code := map[route.WarpFailure]string{route.WarpUnreachable: "warp_unreachable", route.WarpRejected: "warp_rejected", route.WarpBadResponse: "warp_bad_response"}[we.Kind]
		writeErrorBody(w, http.StatusBadGateway, cmp.Or(code, "warp_bad_response"), we.Msg)
	case errors.As(err, &ui):
		writeErrorBody(w, http.StatusBadRequest, "invalid_input", ui.Msg)
	case errors.As(err, &bs):
		writeErrorBody(w, http.StatusBadRequest, "invalid_input", bs.Msg)
	case errors.As(err, &uc):
		writeErrorBody(w, http.StatusConflict, "conflict", uc.Msg)
	case errors.Is(err, settings.ErrNodeAddressRequired):
		writeErrorBody(w, http.StatusBadRequest, "node_address_required", "set the node address in Settings first")
	case errors.As(err, &se):
		writeErrorBody(w, http.StatusBadRequest, "invalid_input", se.Msg)
	case errors.As(err, &ci):
		writeErrorBody(w, http.StatusBadRequest, "invalid_input", ci.Msg)
	case errors.As(err, &cc):
		writeErrorBody(w, http.StatusConflict, "conflict", cc.Msg)
	case errors.As(err, &bi):
		writeErrorBody(w, http.StatusBadRequest, "invalid_backup", bi.Msg)
	case errors.As(err, &bn):
		writeErrorBody(w, http.StatusBadRequest, "invalid_input", bn.Msg)
	case errors.Is(err, backup.ErrPassphraseRequired):
		writeErrorBody(w, http.StatusBadRequest, "passphrase_required", backup.ErrPassphraseRequired.Error())
	case errors.Is(err, backup.ErrBadPassphrase):
		writeErrorBody(w, http.StatusBadRequest, "bad_passphrase", backup.ErrBadPassphrase.Error())
	case errors.Is(err, backup.ErrTooNew):
		// 文件没问题，只是这个版本的面板处理不了：与"请求不合格"区分开，前端提示先升级。
		writeErrorBody(w, http.StatusUnprocessableEntity, "backup_too_new", backup.ErrTooNew.Error())
	case errors.Is(err, backup.ErrBusy):
		writeErrorBody(w, http.StatusConflict, "conflict", backup.ErrBusy.Error())
	case errors.Is(err, backup.ErrRunning):
		writeErrorBody(w, http.StatusConflict, "conflict", backup.ErrRunning.Error())
	case errors.Is(err, backup.ErrTooLarge):
		writeErrorBody(w, http.StatusRequestEntityTooLarge, "too_large", "the backup is too large")
	case errors.As(err, &ni):
		writeErrorBody(w, http.StatusBadRequest, "invalid_input", ni.Msg)
	case errors.Is(err, notify.ErrNotConfigured):
		writeErrorBody(w, http.StatusBadRequest, "notify_not_configured", "save a notification channel first")
	case errors.As(err, &nt):
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(nt.RetryAfter.Seconds()))))
		writeErrorBody(w, http.StatusTooManyRequests, "rate_limited", nt.Error())
	case errors.As(err, &ht):
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(ht.RetryAfter.Seconds()))))
		writeErrorBody(w, http.StatusTooManyRequests, "rate_limited", ht.Error())
	case errors.As(err, &ns):
		// 原因（如 Telegram 的 "chat not found"）是排查配置的关键，原样带上；通道保证里面没有凭据。
		writeErrorBody(w, http.StatusBadGateway, "notify_failed", ns.Error())
	case errors.As(err, &ti):
		writeErrorBody(w, http.StatusBadRequest, "invalid_input", ti.Msg)
	case errors.Is(err, logbuf.ErrInvalidLevel):
		writeErrorBody(w, http.StatusBadRequest, "invalid_input", err.Error())
	case errors.Is(err, tgbot.ErrNoToken):
		// 与发测试消息时同一个错误码：都是"通知通道还没保存"，Bot 复用它的 Token。
		writeErrorBody(w, http.StatusBadRequest, "notify_not_configured", "save the Telegram notification channel (bot token) first")
	case errors.As(err, &mb):
		writeErrorBody(w, http.StatusRequestEntityTooLarge, "too_large", "the upload is too large")
	case errors.Is(err, cert.ErrACMENotConfigured):
		writeErrorBody(w, http.StatusBadRequest, "acme_not_configured", cert.ErrACMENotConfigured.Error())
	case errors.Is(err, cert.ErrDNSProviderNotConfigured):
		writeErrorBody(w, http.StatusBadRequest, "dns_provider_not_configured", cert.ErrDNSProviderNotConfigured.Error())
	case errors.Is(err, cert.ErrUnknownProvider):
		writeErrorBody(w, http.StatusNotFound, "dns_provider_not_found", "no such DNS provider")
	case errors.Is(err, cert.ErrNotFound):
		writeErrorBody(w, http.StatusNotFound, "cert_not_found", "no such certificate")
	case errors.Is(err, inbound.ErrNotFound):
		writeErrorBody(w, http.StatusNotFound, "inbound_not_found", "no such inbound")
	case errors.Is(err, route.ErrNotFound):
		writeErrorBody(w, http.StatusNotFound, "outbound_not_found", "no such outbound")
	case errors.Is(err, subscription.ErrNoTemplate):
		writeErrorBody(w, http.StatusNotFound, "not_found", "this subscription format has no template")
	case errors.Is(err, route.ErrRuleNotFound):
		writeErrorBody(w, http.StatusNotFound, "route_rule_not_found", "no such route rule")
	case errors.Is(err, route.ErrDNSServerNotFound):
		writeErrorBody(w, http.StatusNotFound, "dns_server_not_found", "no such DNS server")
	case errors.Is(err, route.ErrDNSRuleNotFound):
		writeErrorBody(w, http.StatusNotFound, "dns_rule_not_found", "no such DNS rule")
	case errors.Is(err, user.ErrNotFound):
		writeErrorBody(w, http.StatusNotFound, "user_not_found", "no such user")
	case errors.Is(err, conns.ErrNotFound):
		writeErrorBody(w, http.StatusNotFound, "connection_not_found", "the connection has already ended")
	case errors.Is(err, conns.ErrUnsupported):
		writeErrorBody(w, http.StatusServiceUnavailable, "clash_api_unsupported", "the sing-box core was built without the Clash API (with_clash_api)")
	case errors.Is(err, conns.ErrNotRunning):
		writeErrorBody(w, http.StatusServiceUnavailable, "core_not_running", "the sing-box core is not running")
	case errors.Is(err, sysinfo.ErrNotReady):
		// 面板刚启动、第一轮采样还没完成：稍后重试即可，不是故障。
		w.Header().Set("Retry-After", "2")
		writeErrorBody(w, http.StatusServiceUnavailable, "not_ready", "server metrics are not available yet")
	case errors.Is(err, sysinfo.ErrUnavailable):
		// 读取失败的原因采样器已经记过一次日志；这里不再让每个轮询请求都落一行 Error。
		writeErrorBody(w, http.StatusServiceUnavailable, "metrics_unavailable", "server metrics could not be read, see the panel log")
	case errors.As(err, &vi):
		writeErrorBody(w, http.StatusBadRequest, "invalid_input", vi.Msg)
	case errors.Is(err, core.ErrUpgradeBusy), errors.Is(err, core.ErrVersionInUse):
		writeErrorBody(w, http.StatusConflict, "conflict", err.Error())
	case errors.Is(err, core.ErrNoStats):
		writeErrorBody(w, http.StatusBadRequest, "core_no_stats", core.ErrNoStats.Error())
	case errors.Is(err, core.ErrCustomBinary):
		writeErrorBody(w, http.StatusConflict, "core_custom_path", core.ErrCustomBinary.Error())
	case errors.Is(err, core.ErrVersionNotFound):
		writeErrorBody(w, http.StatusNotFound, "core_version_not_found", err.Error())
	case errors.As(err, &pu):
		writeErrorBody(w, http.StatusBadRequest, "invalid_input", pu.Msg)
	case errors.As(err, &pn):
		// 部署方式决定的，不是请求的问题；message 是原因码（docker 等），前端据此说明该怎么更新。
		writeErrorBody(w, http.StatusConflict, "panel_update_unsupported", pn.Reason)
	case errors.Is(err, selfupdate.ErrBusy), errors.Is(err, selfupdate.ErrBackupPending):
		writeErrorBody(w, http.StatusConflict, "conflict", err.Error())
	case errors.Is(err, core.ErrReleasesUnavailable), errors.Is(err, selfupdate.ErrReleasesUnavailable):
		// 原因（超时、限流的状态码）给管理员看，里面没有凭据；此时仍可手动上传。
		writeErrorBody(w, http.StatusBadGateway, "releases_unavailable", err.Error())
	case errors.Is(err, core.ErrNotInstalled):
		writeErrorBody(w, http.StatusConflict, "core_not_installed", "the sing-box binary is not installed")
	case errors.As(err, &ce):
		// 给管理员看 sing-box 的原话；这些端点都需要登录。
		writeErrorBody(w, http.StatusUnprocessableEntity, "config_rejected", ce.Error())
	case errors.As(err, &ae):
		writeErrorBody(w, http.StatusInternalServerError, "core_start_failed", ae.Error())
	default:
		s.cfg.Log.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
		writeErrorBody(w, http.StatusInternalServerError, "internal", "internal error")
	}
}

func writeErrorBody(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, errorBody{Error: errorDetail{Code: code, Message: message}})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	// API 响应带有账号信息，不允许被浏览器或中间代理缓存。
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v) // 头已发出，编码失败无法再补救
}
