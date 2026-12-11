// Package diag 是体检：检查面板与各启用入站的解析、证书、Cloudflare 套壳、端口监听与实际连通。
// 这里只做判定，数据与对外动作经 Source、Net、Prober 三个接口取得（由 app 装配）。
// 结果是原因码加参数，给人看的文字全在前端 locales。
package diag

import "time"

// Status 是一条结果的结论。
type Status string

const (
	StatusOK   Status = "ok"
	StatusWarn Status = "warn"
	StatusFail Status = "fail"
	StatusSkip Status = "skip" // 没法判断或不适用
)

// Link 指向面板里改这个问题的地方。Target 取自 LinkTargets；ID 与 Tab 只用于 edit-inbound。
type Link struct {
	Target string
	ID     int64
	Tab    string
}

// Finding 是一条检查结果。Check 是 dns、cert、cdn、listen、connect 或 https。
type Finding struct {
	Check  string
	Status Status
	Code   string
	Params map[string]string
	Link   *Link
}

// Subject 是被检查的对象：Kind 是 panel 或 inbound。
type Subject struct {
	Kind     string
	ID       int64
	Name     string
	Findings []Finding
}

// Report 是一次体检的结果。
type Report struct {
	RanAt    time.Time
	Subjects []Subject
}

// Codes 是全部原因码。前端两份 locales 里每个都要有文案（有测试盯着）。
var Codes = []string{
	"dns_local", "dns_cloudflare", "dns_other", "dns_unresolved", "dns_loopback", "dns_local_unknown", "dns_no_address",
	"cdn_ok", "cdn_protocol", "cdn_reality", "cdn_transport", "cdn_grpc", "cdn_port", "cdn_ssl_mode", "cdn_http01",
	"cert_ok", "cert_expiring", "cert_expired", "cert_renew_failed", "cert_not_issued", "cert_not_cover", "cert_ip_host",
	"handshake_ok", "handshake_failed",
	"listen_ok", "listen_failed", "listen_occupied", "listen_no_core", "listen_unknown", "timed_out",
	"connect_ok", "connect_ok_hop", "connect_failed", "connect_no_user", "connect_no_core", "connect_unsupported",
	"panel_no_domain", "panel_https_on", "panel_https_stale", "panel_no_cert", "panel_https_error", "panel_cdn_port",
}

// LinkTargets 是跳转链接允许的目标，与前端 utils/panelLinks.ts 的 PANEL_TARGETS 同名同序（有测试盯着）。
var LinkTargets = []string{
	"home", "inbounds", "users", "connections", "outbounds", "routing", "dns", "certs",
	"settings-general", "settings-security", "settings-notify", "settings-rules", "settings-template",
	"logs", "backup", "versions", "update", "new-inbound", "new-user", "edit-inbound",
}

// link 是指向一个菜单页的链接。
func link(target string) *Link { return &Link{Target: target} }

// editLink 打开入站 id 的编辑弹窗的某一页。
func editLink(id int64, tab string) *Link { return &Link{Target: "edit-inbound", ID: id, Tab: tab} }
