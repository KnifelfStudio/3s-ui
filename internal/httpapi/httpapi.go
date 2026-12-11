// Package httpapi 是 HTTP 层：路由、handler、中间件、错误映射。只做协议转换，业务逻辑在各 service 里。
package httpapi

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/netip"

	"github.com/knifelf/3s-ui/internal/auth"
	"github.com/knifelf/3s-ui/internal/settings"
)

// AuthService 是 HTTP 层需要的认证能力，由 *auth.Service 实现。
type AuthService interface {
	Login(ctx context.Context, ip netip.Addr, username, password, code string) (auth.Issued, error)
	Authenticate(ctx context.Context, token string) (auth.Principal, error)      // 会话 cookie
	AuthenticateToken(ctx context.Context, token string) (auth.Principal, error) // Authorization: Bearer
	Logout(ctx context.Context, p auth.Principal) error
	Username(ctx context.Context) (string, error)
	ChangeCredentials(ctx context.Context, p auth.Principal, in auth.CredentialChange) (string, error)
	// MustChangeCredentials：账号还是初始的默认凭据，面板只放行改账号与登出（见 server.require）。
	MustChangeCredentials(ctx context.Context) (bool, error)

	TwoFactorEnabled(ctx context.Context) (bool, error)
	SetupTwoFactor(ctx context.Context) (auth.TwoFactorSetup, error)
	ConfirmTwoFactor(ctx context.Context, code string) error
	DisableTwoFactor(ctx context.Context) error

	CreateToken(ctx context.Context, note string) (auth.IssuedToken, error)
	ListTokens(ctx context.Context) ([]auth.APIToken, error)
	RevokeToken(ctx context.Context, id int64) error
}

// Config 是面板 HTTP 服务的依赖。
type Config struct {
	Static    fs.FS       // 前端构建产物
	PanelPath string      // 面板路径（单个路径段，不带斜杠）；所有路由都挂在它下面
	Auth      AuthService // 登录与会话
	Core      CoreService // sing-box 核心管理
	// CoreVersions 是核心的版本管理：已安装的版本、发行版、安装、上传、切换、回滚。
	CoreVersions CoreVersionService
	Inbounds     InboundService
	Outbounds    OutboundService         // 出站（路由，5.1）
	RouteRules   RouteRuleService        // 路由规则与兜底出站（5.2）
	SubRules     SubscriptionRuleService // 订阅的分流表（设置里的「订阅规则管理」）
	DNS          DNSService              // sing-box 服务端的 DNS（5.3）
	Users        UserService
	Traffic      TrafficService
	Connections  ConnService   // 在线连接（6.2）
	Health       HealthService // 入站端口健康检查（6.3）
	Diag         DiagService   // 体检
	Agent        AgentService  // 诊断助手的 AI 设置、记忆与对话
	Settings     SettingsService
	Share        ShareService
	// Subscriptions 是订阅：客户端拉取的端点、管理员看到的订阅地址与重置。
	Subscriptions SubscriptionService
	Certs         CertService       // 证书（certmagic）
	System        SystemService     // 服务器状态（CPU、内存、磁盘、网络）
	PanelHTTPS    PanelHTTPSService // 面板自身的 HTTPS 状态（设置页）
	// Restart 让面板优雅地停下并重新执行自己（app 的 ErrRestart）；立即返回。
	Restart func()
	Backup  BackupService // 备份的导出与导入
	// BackupSchedule 是定时备份的计划、状态与立即备份。
	BackupSchedule BackupScheduleService
	// Notify 是通知的设置（通道、事件开关与阈值、冷却）、发送状态与测试消息。
	Notify NotifyService
	// TgBot 是 Telegram Bot 的设置（开关、白名单）与运行状态。
	TgBot TgBotService
	// Logs 是日志页：sing-box 与面板的日志缓冲区（一次性读取与 SSE），以及两个日志级别。
	Logs LogService
	// PanelUpdate 是面板自己的版本检查与自更新（6.5）。
	PanelUpdate PanelUpdateService
	// Turnstile 是登录页的 Cloudflare 人机验证：设置与登录时的校验。
	Turnstile TurnstileService
	Log       *slog.Logger
}

type server struct {
	cfg  Config
	base string // "/<面板路径>/"，用于 cookie 作用域和注入 <base href>
	// routes 是注册过的全部路由模式（见 routeMux）。只有测试读它：用来核对 openapi.yaml 与实际路由一致。
	routes []string
	// humanLimit 限制登录页向 Cloudflare 校验人机令牌的频率（见 newHumanLimiter）。
	humanLimit *auth.Limiter
}

// routeMux 是 http.ServeMux 加一份注册过的模式清单。ServeMux 不能枚举，而 openapi.yaml 的一致性测试要知道
// 实际注册了哪些路由；在注册处记录比在测试里解析源码稳，也不改变任何运行行为（每个路由只多一次 append）。
type routeMux struct {
	*http.ServeMux
	routes []string
}

func newRouteMux() *routeMux { return &routeMux{ServeMux: http.NewServeMux()} }

func (m *routeMux) Handle(pattern string, h http.Handler) {
	m.routes = append(m.routes, pattern)
	m.ServeMux.Handle(pattern, h)
}

func (m *routeMux) HandleFunc(pattern string, h func(http.ResponseWriter, *http.Request)) {
	m.Handle(pattern, http.HandlerFunc(h))
}

// New 返回面板的根 handler。整个面板（前端和 API）都在 /<PanelPath>/ 下，前缀之外一律 404，
// 唯一的例外是订阅端点 /sub/<令牌>（见 handleSubscription）。
func New(cfg Config) (http.Handler, error) {
	_, h, err := build(cfg)
	return h, err
}

func build(cfg Config) (*server, http.Handler, error) {
	if !settings.ValidPanelPath(cfg.PanelPath) {
		return nil, nil, fmt.Errorf("panel path %q is invalid: want 1-64 characters of [A-Za-z0-9_-], not \"sub\"", cfg.PanelPath)
	}
	if cfg.Auth == nil || cfg.Core == nil || cfg.CoreVersions == nil || cfg.Inbounds == nil || cfg.Outbounds == nil || cfg.RouteRules == nil || cfg.SubRules == nil || cfg.DNS == nil || cfg.Users == nil || cfg.Traffic == nil || cfg.Connections == nil || cfg.Health == nil || cfg.Diag == nil || cfg.Agent == nil || cfg.Settings == nil ||
		cfg.Share == nil || cfg.Subscriptions == nil || cfg.Certs == nil || cfg.System == nil || cfg.PanelHTTPS == nil || cfg.Restart == nil || cfg.Backup == nil || cfg.BackupSchedule == nil || cfg.Notify == nil || cfg.TgBot == nil || cfg.Logs == nil || cfg.PanelUpdate == nil || cfg.Turnstile == nil || cfg.Static == nil || cfg.Log == nil {
		return nil, nil, errors.New("httpapi: Static, Auth, Core, CoreVersions, Inbounds, Outbounds, RouteRules, SubRules, DNS, Users, Traffic, Connections, Health, Diag, Agent, Settings, Share, Subscriptions, Certs, System, PanelHTTPS, Restart, Backup, BackupSchedule, Notify, TgBot, Logs, PanelUpdate, Turnstile and Log are required")
	}
	s := &server{cfg: cfg, base: "/" + cfg.PanelPath + "/", humanLimit: newHumanLimiter()}

	// ServeMux 会把不带斜杠的 "/<路径>" 重定向到 "/<路径>/"，其余不匹配的请求走默认的 404，
	// 不透露这里是什么服务。
	root := newRouteMux()
	root.Handle(s.base, http.StripPrefix("/"+cfg.PanelPath, s.panel()))
	// 订阅有意放在面板路径之外：订阅地址会发给每个用户、导进各种客户端，放在面板路径下就等于把面板入口告诉了所有人。
	// 不带有效令牌的请求与其他不存在的路径一样是默认的 404，不暴露这里是面板。
	// 路由不带方法：带了的话别的方法会得到 405 和 Allow 头，一眼认出这里有端点；方法由 handler 判断，给同样的 404。
	root.HandleFunc("/"+subscriptionPath+"{token}", s.handleSubscription)
	root.HandleFunc("/"+subscriptionPath+"{token}/"+ruleSetPath+"{file}", s.handleRuleSet)
	// 防护头加在最外层：所有响应（包括面板之外的 404）都一样带着，订阅端点的 404 才和别处无从区分。
	s.routes = append(s.routes, root.routes...)
	return s, securityHeaders(root), nil
}

// panel 是已经剥掉面板路径前缀的 handler：API 在 /api/v1/ 下，其余交给前端。
func (s *server) panel() http.Handler {
	api := newRouteMux()
	api.HandleFunc("POST /api/v1/auth/login", s.requireHuman(s.handleLogin))
	// 登录页在登录之前要问"要不要显示人机验证"，所以这条不鉴权；答案里只有公开的站点密钥。
	api.HandleFunc("GET /api/v1/auth/options", s.handleLoginOptions)
	// 账号相关的三个端点在默认凭据未改时也放行：前端要靠它们得知并完成"必须先改账号"。
	api.Handle("POST /api/v1/auth/logout", s.require(guard{session: true, pending: true}, s.handleLogout))
	// API 文档：令牌也可以读（requireAuth），内容与部署无关、没有凭据，脚本调用前先取它。
	api.Handle("GET /api/v1/openapi.yaml", s.requireAuth(s.handleOpenAPI))
	api.Handle("GET /api/v1/account", s.require(guard{pending: true}, s.handleGetAccount))
	api.Handle("PUT /api/v1/account", s.require(guard{session: true, pending: true}, s.handleUpdateAccount))
	api.Handle("GET /api/v1/account/2fa", s.requireSession(s.handleTwoFactorStatus))
	api.Handle("POST /api/v1/account/2fa/setup", s.requireSession(s.handleTwoFactorSetup))
	api.Handle("POST /api/v1/account/2fa/enable", s.requireSession(s.handleTwoFactorEnable))
	api.Handle("POST /api/v1/account/2fa/disable", s.requireSession(s.handleTwoFactorDisable))
	// 人机验证的密钥：只认登录会话，它决定谁能走到登录那一步；秘密密钥只写不读。
	api.Handle("GET /api/v1/account/turnstile", s.requireSession(s.handleGetTurnstile))
	api.Handle("PUT /api/v1/account/turnstile", s.requireSession(s.handlePutTurnstile))
	api.Handle("DELETE /api/v1/account/turnstile", s.requireSession(s.handleDeleteTurnstile))
	api.Handle("GET /api/v1/tokens", s.requireSession(s.handleListTokens))
	api.Handle("POST /api/v1/tokens", s.requireSession(s.handleCreateToken))
	api.Handle("DELETE /api/v1/tokens/{id}", s.requireSession(s.handleRevokeToken))
	// 核心的状态与启停：令牌也可以用（requireAuth）。它们不涉及凭据或数据，能做的最坏事情是 Stop 让代理一直中断，
	// 直到有人再启动核心，而令牌本来就是给运维脚本用的；改核心二进制路径、PROXY 协议这类设置
	// （设置页）要 requireSession。
	api.Handle("GET /api/v1/core", s.requireAuth(s.handleCoreStatus))
	api.Handle("POST /api/v1/core/start", s.requireAuth(s.coreAction(s.cfg.Core.Start)))
	api.Handle("POST /api/v1/core/stop", s.requireAuth(s.coreAction(s.cfg.Core.Stop)))
	api.Handle("POST /api/v1/core/restart", s.requireAuth(s.coreAction(s.cfg.Core.Restart)))
	// 核心的版本：已安装的版本与发行版列表令牌也可以读（版本号、来源、能力，没有凭据）。安装、上传、切换、回滚会让面板
	// 运行一个新的核心二进制，与设置页改核心路径同级：只认登录会话（见 versionAction）。改发行版来源、
	// 删除已安装的版本不运行任何东西，同样只认会话。上传是文件（multipart），注册在下面 requireJSON 之外。
	api.Handle("GET /api/v1/core/versions", s.requireAuth(s.handleListCoreVersions))
	api.Handle("GET /api/v1/core/releases", s.requireAuth(s.handleListCoreReleases))
	api.Handle("PUT /api/v1/core/release-source", s.requireSession(s.handleSetReleaseSource))
	api.Handle("POST /api/v1/core/versions/install", s.requireSession(s.versionAction(s.handleInstallCoreVersion)))
	api.Handle("POST /api/v1/core/versions/switch", s.requireSession(s.versionAction(s.handleSwitchCoreVersion)))
	api.Handle("POST /api/v1/core/versions/rollback", s.requireSession(s.versionAction(s.handleRollbackCoreVersion)))
	api.Handle("DELETE /api/v1/core/versions/{id}", s.requireSession(s.handleDeleteCoreVersion))
	// 入站：读取、启停、删除令牌也可以用（requireAuth），其中 Reality 私钥对令牌脱敏（见 redactFor）。
	// 创建和编辑只认登录会话（requireSession）：它们接受证书/私钥文件路径和 Hysteria2 的伪装网址，
	// 令牌持有者否则能借此探测服务器上的文件、让服务器去访问内网地址。
	// 用户接口不返回凭据；凭据只在分享链接与订阅地址里暴露，两者都经只认会话的 POST /share-links 取得（见 handleShareLinks）。
	api.Handle("GET /api/v1/inbounds/protocols", s.requireAuth(s.handleProtocols))
	api.Handle("GET /api/v1/inbounds", s.requireAuth(s.handleListInbounds))
	api.Handle("POST /api/v1/inbounds", s.requireSession(s.handleCreateInbound))
	api.Handle("GET /api/v1/inbounds/{id}", s.requireAuth(s.handleGetInbound))
	api.Handle("PUT /api/v1/inbounds/{id}", s.requireSession(s.handleUpdateInbound))
	api.Handle("PATCH /api/v1/inbounds/{id}", s.requireAuth(s.handleSetInboundEnabled))
	api.Handle("DELETE /api/v1/inbounds/{id}", s.requireAuth(s.handleDeleteInbound))
	// 出站：与入站同一套划分。读取（令牌看到的上游密码是空串，见 redactOutbound）、字段定义、删除令牌也可以用：
	// 删除只会少一个出站，被引用的删不掉（409）。创建和编辑只认登录会话：它们让服务器去连接请求里给的任意地址
	// （上游代理、urltest 的测速网址），令牌持有者否则能借此探测内网；响应里没有面板自己的凭据。
	api.Handle("GET /api/v1/outbounds/types", s.requireAuth(s.handleOutboundTypes))
	api.Handle("GET /api/v1/outbounds", s.requireAuth(s.handleListOutbounds))
	api.Handle("POST /api/v1/outbounds", s.requireSession(s.handleCreateOutbound))
	api.Handle("GET /api/v1/outbounds/{id}", s.requireAuth(s.handleGetOutbound))
	api.Handle("PUT /api/v1/outbounds/{id}", s.requireSession(s.handleUpdateOutbound))
	api.Handle("DELETE /api/v1/outbounds/{id}", s.requireAuth(s.handleDeleteOutbound))
	// 一键注册 Warp 同样只认登录会话：它让服务器向 Cloudflare 发请求、以管理员的名义同意服务条款。
	// 生成的私钥只写不读，响应里只有公钥，与手动建一个 WireGuard 出站一样。
	api.Handle("POST /api/v1/outbounds/warp", s.requireSession(s.handleRegisterWarp))
	// 路由规则与兜底出站：读取（条件定义、规则、兜底与候选）令牌也可以用，里面没有凭据。
	// 所有写入（新建、编辑、启停、删除、重排、改兜底）只认登录会话，比出站更严：删出站被引用保护挡着、从不改变流量的去向，
	// 而规则的每一种写入都会改变流量的去向。停用、删除或把它挪到后面都能让一条"拒绝访问内网与本机"的防护规则失效，
	// 泄露的令牌借此就能经代理访问服务器所在的内网（包括只监听本机的面板端口）。
	api.Handle("GET /api/v1/route-rules/conditions", s.requireAuth(s.handleRouteRuleConditions))
	api.Handle("GET /api/v1/route-rules", s.requireAuth(s.handleListRouteRules))
	api.Handle("POST /api/v1/route-rules", s.requireSession(s.handleCreateRouteRule))
	api.Handle("PUT /api/v1/route-rules/order", s.requireSession(s.handleReorderRouteRules))
	api.Handle("GET /api/v1/route-rules/{id}", s.requireAuth(s.handleGetRouteRule))
	api.Handle("PUT /api/v1/route-rules/{id}", s.requireSession(s.handleUpdateRouteRule))
	api.Handle("PATCH /api/v1/route-rules/{id}", s.requireSession(s.handleSetRouteRuleEnabled))
	api.Handle("DELETE /api/v1/route-rules/{id}", s.requireSession(s.handleDeleteRouteRule))
	api.Handle("GET /api/v1/subscription-rules", s.requireAuth(s.handleListSubscriptionRules))
	api.Handle("POST /api/v1/subscription-rules", s.requireSession(s.handleAddSubscriptionRule))
	api.Handle("PUT /api/v1/subscription-rules/order", s.requireSession(s.handleReorderSubscriptionRules))
	api.Handle("POST /api/v1/subscription-rules/reset", s.requireSession(s.handleResetSubscriptionRules))
	api.Handle("PUT /api/v1/subscription-rules/{id}", s.requireSession(s.handleUpdateSubscriptionRule))
	api.Handle("DELETE /api/v1/subscription-rules/{id}", s.requireSession(s.handleDeleteSubscriptionRule))
	api.Handle("GET /api/v1/route/settings", s.requireAuth(s.handleGetRouteSettings))
	api.Handle("PUT /api/v1/route/settings", s.requireSession(s.handleUpdateRouteSettings))
	// DNS：读取（类型与条件定义、服务器、规则、设置）令牌也可以用，里面没有凭据。所有写入只认登录会话，理由同路由规则：
	// DNS 决定客户端的连接最终连到哪个地址（规则可以把任意域名交给任意服务器、FakeIP 与接管改写客户端的 DNS 应答），
	// 泄露的令牌借此能把用户的流量引到别处；新建与编辑服务器还会让服务器去连接请求里给的任意地址（同出站的理由）。
	api.Handle("GET /api/v1/dns/servers/types", s.requireAuth(s.handleDNSTypes))
	api.Handle("GET /api/v1/dns/servers", s.requireAuth(s.handleListDNSServers))
	api.Handle("POST /api/v1/dns/servers", s.requireSession(s.handleCreateDNSServer))
	api.Handle("GET /api/v1/dns/servers/{id}", s.requireAuth(s.handleGetDNSServer))
	api.Handle("PUT /api/v1/dns/servers/{id}", s.requireSession(s.handleUpdateDNSServer))
	api.Handle("DELETE /api/v1/dns/servers/{id}", s.requireSession(s.handleDeleteDNSServer))
	api.Handle("GET /api/v1/dns/rules/conditions", s.requireAuth(s.handleDNSRuleConditions))
	api.Handle("GET /api/v1/dns/rules", s.requireAuth(s.handleListDNSRules))
	api.Handle("POST /api/v1/dns/rules", s.requireSession(s.handleCreateDNSRule))
	api.Handle("PUT /api/v1/dns/rules/order", s.requireSession(s.handleReorderDNSRules))
	api.Handle("GET /api/v1/dns/rules/{id}", s.requireAuth(s.handleGetDNSRule))
	api.Handle("PUT /api/v1/dns/rules/{id}", s.requireSession(s.handleUpdateDNSRule))
	api.Handle("PATCH /api/v1/dns/rules/{id}", s.requireSession(s.handleSetDNSRuleEnabled))
	api.Handle("DELETE /api/v1/dns/rules/{id}", s.requireSession(s.handleDeleteDNSRule))
	api.Handle("GET /api/v1/dns/settings", s.requireAuth(s.handleGetDNSSettings))
	api.Handle("PUT /api/v1/dns/settings", s.requireSession(s.handleUpdateDNSSettings))
	api.Handle("POST /api/v1/dns/preset", s.requireSession(s.handleApplyDNSPreset))
	// 用户：全部只认登录会话。创建用户就是发放代理访问权（连同流量与到期设置），令牌持有者不该能给自己铸造、
	// 或悄悄停用别人的访问。响应里没有凭据（见 userResponse）。
	// 流量：只有字节数，令牌也可以读（requireAuth）。
	api.Handle("GET /api/v1/traffic", s.requireAuth(s.handleTraffic))
	api.Handle("GET /api/v1/traffic/history", s.requireAuth(s.handleTrafficHistory))
	// 服务器状态：只有资源占用的数字，令牌也可以读（requireAuth）。
	api.Handle("GET /api/v1/system", s.requireAuth(s.handleSystem))
	// 在线连接：全部只认登录会话（读取也是）。列表里有客户端 IP 与访问的域名，与日志同样敏感；
	// 被断开的客户端通常马上重连，要挡住某个用户得停用他。
	api.Handle("GET /api/v1/connections", s.requireSession(s.handleListConnections))
	api.Handle("DELETE /api/v1/connections/{id}", s.requireSession(s.handleCloseConnection))
	// 入站端口的健康检查：结果只有入站名、端口与状态，令牌也可以读；立即重查只认会话，且限频。
	api.Handle("GET /api/v1/health", s.requireAuth(s.handleHealth))
	api.Handle("POST /api/v1/health/check", s.requireSession(s.handleHealthCheck))
	api.Handle("POST /api/v1/diagnostics", s.requireSession(s.handleDiagnostics))
	// 诊断助手：全部只认会话。设置决定面板的配置与日志发给谁，Key 只写不读。
	api.Handle("GET /api/v1/agent/settings", s.requireSession(s.handleGetAgentSettings))
	api.Handle("PUT /api/v1/agent/settings", s.requireSession(s.handlePutAgentSettings))
	api.Handle("DELETE /api/v1/agent/settings", s.requireSession(s.handleDeleteAgentSettings))
	api.Handle("POST /api/v1/agent/chat", s.requireSession(s.handleAgentChat))
	api.Handle("GET /api/v1/agent/memory", s.requireSession(s.handleGetAgentMemory))
	api.Handle("PUT /api/v1/agent/memory", s.requireSession(s.handlePutAgentMemory))
	api.Handle("DELETE /api/v1/agent/memory/entries", s.requireSession(s.handleDeleteAgentMemoryEntry))
	api.Handle("POST /api/v1/agent/memory/restore", s.requireSession(s.handleRestoreAgentMemory))
	// 面板版本：当前与最新的版本、部署方式，令牌也可以读。更新会让面板下载并运行新的二进制，只认会话；
	// 改发行仓库不下载也不运行，同样只认会话。
	api.Handle("GET /api/v1/panel/version", s.requireAuth(s.handlePanelVersion))
	api.Handle("PUT /api/v1/panel/release-source", s.requireSession(s.handleSetPanelReleaseSource))
	api.Handle("POST /api/v1/panel/update", s.requireSession(s.handleUpdatePanel))
	api.Handle("POST /api/v1/panel/restart", s.requireSession(s.handleRestartPanel))
	api.Handle("DELETE /api/v1/users/{id}/connections", s.requireSession(s.handleCloseUserConnections))
	api.Handle("GET /api/v1/users", s.requireSession(s.handleListUsers))
	api.Handle("POST /api/v1/users", s.requireSession(s.handleCreateUser))
	api.Handle("GET /api/v1/users/{id}", s.requireSession(s.handleGetUser))
	api.Handle("PUT /api/v1/users/{id}", s.requireSession(s.handleUpdateUser))
	api.Handle("PATCH /api/v1/users/{id}", s.requireSession(s.handleSetUserEnabled))
	api.Handle("DELETE /api/v1/users/{id}", s.requireSession(s.handleDeleteUser))
	api.Handle("POST /api/v1/users/{id}/subscription/reset", s.requireSession(s.handleResetSubscription))
	api.Handle("GET /api/v1/subscription/custom-rules", s.requireAuth(s.handleGetCustomRules))
	api.Handle("PUT /api/v1/subscription/custom-rules", s.requireSession(s.handleUpdateCustomRules))
	api.Handle("GET /api/v1/subscription/templates/{format}", s.requireAuth(s.handleGetSubscriptionTemplate))
	api.Handle("PUT /api/v1/subscription/templates/{format}", s.requireSession(s.handleUpdateSubscriptionTemplate))
	// 设置与分享链接：只认登录会话。分享链接里是用户的凭据（见 handleShareLinks）。
	api.Handle("GET /api/v1/settings", s.requireSession(s.handleGetSettings))
	api.Handle("PUT /api/v1/settings", s.requireSession(s.handleUpdateSettings))
	api.Handle("POST /api/v1/share-links", s.requireSession(s.handleShareLinks))
	// 面板自身的 HTTPS：只认登录会话（它改变面板的访问方式）。
	// 没有并进 /settings：那个 PUT 是整体替换，开着别的旧页面保存一次就会把 HTTPS 关掉；而且它另有状态要显示（重启面板后生效）。
	// 分流模板：里面没有凭据，令牌也可以读（requireAuth）；改动会改变所有用户订阅里的分流，与设置一样只认登录会话
	// （不导出凭据，最坏是把分流改乱，改回来即可）。改动不进 sing-box 服务端配置，不重启核心。
	// 证书：读取令牌也可以（requireAuth，里面只有域名、状态、到期与文件路径，没有私钥内容）。
	// 申请、续签与删除、ACME 设置只认登录会话：申请与续签会让服务器对外发起 ACME 请求并临时监听端口，删除会清掉磁盘上的证书文件，
	// 邮箱与服务条款的同意也该由人来做。
	// 上传与替换（3.5）同样只认会话：私钥只写不读，与 DNS 提供商的凭据一样不会被导出。
	api.Handle("GET /api/v1/certs", s.requireAuth(s.handleListCerts))
	api.Handle("POST /api/v1/certs", s.requireSession(s.handleCreateCert))
	api.Handle("POST /api/v1/certs/upload", s.requireSession(s.handleUploadCert))
	api.Handle("GET /api/v1/certs/{id}", s.requireAuth(s.handleGetCert))
	api.Handle("PUT /api/v1/certs/{id}", s.requireSession(s.handleReplaceCert))
	api.Handle("DELETE /api/v1/certs/{id}", s.requireSession(s.handleDeleteCert))
	api.Handle("POST /api/v1/certs/{id}/renew", s.requireSession(s.handleRenewCert))
	api.Handle("GET /api/v1/cert-settings", s.requireSession(s.handleGetCertSettings))
	api.Handle("PUT /api/v1/cert-settings", s.requireSession(s.handleUpdateCertSettings))
	// DNS-01 提供商：列表令牌也可以读，里面只有字段定义与"是否已设置"，凭据（连同密文）绝不返回。
	// 写入只认登录会话：它不导出凭据（只能写入、不能读出），与 /cert-settings 一致；
	// 能做的最坏事是换掉或清除 Token（清除受"还有证书引用就 409"的限制），让之后的签发失败，不会泄露什么。
	api.Handle("GET /api/v1/dns-providers", s.requireAuth(s.handleListDNSProviders))
	api.Handle("PUT /api/v1/dns-providers/{id}", s.requireSession(s.handleSetDNSProvider))
	api.Handle("DELETE /api/v1/dns-providers/{id}", s.requireSession(s.handleDeleteDNSProvider))
	// 备份：只认登录会话。导出的文件里有全部私钥、主密钥与凭据；导入会整体替换管理员与所有凭据，就绪后面板自己重启。
	// 导入上传的是文件（multipart），注册在下面 requireJSON 之外，理由见 handleImportBackup。
	api.Handle("POST /api/v1/backup/export", s.requireSession(s.handleExportBackup))
	// 定时备份：全部只认登录会话。计划里有目标的地址与配置：令牌不行（与入站的伪装网址同理，地址由管理员填，面板去访问）。
	api.Handle("GET /api/v1/backup/schedule", s.requireSession(s.handleGetBackupSchedule))
	api.Handle("PUT /api/v1/backup/schedule", s.requireSession(s.handleUpdateBackupSchedule))
	api.Handle("POST /api/v1/backup/run", s.requireSession(s.handleRunBackup))
	// 通知全部只认登录会话（读取也是：设置里有收件方）。
	api.Handle("GET /api/v1/notify", s.requireSession(s.handleGetNotify))
	api.Handle("PUT /api/v1/notify", s.requireSession(s.handleUpdateNotify))
	api.Handle("POST /api/v1/notify/test", s.requireSession(s.handleTestNotify))
	// Telegram Bot 全部只认登录会话（读取也是：里面有白名单的 chat id）。白名单里的人能停用、启用用户，等于一份远程控制权。
	api.Handle("GET /api/v1/tgbot", s.requireSession(s.handleGetTgBot))
	api.Handle("PUT /api/v1/tgbot", s.requireSession(s.handleUpdateTgBot))
	// 日志：全部只认登录会话（读取也是）。日志里没有凭据（面板不记凭据，缓冲区另有脱敏），但有客户端 IP、访问的域名、
	// 用户名与内部错误原文，比令牌能读的状态、流量数字敏感得多，与用户列表一样保守；浏览器的流本来就只靠 cookie。
	// 改核心的级别会重启核心——启停核心令牌也能做，这里仍只认会话，因为它和设置一起改，没有让脚本调它的理由。
	api.Handle("GET /api/v1/logs", s.requireSession(s.handleLogs))
	api.Handle("GET /api/v1/logs/stream", s.requireSession(s.handleLogStream))
	api.Handle("GET /api/v1/logs/settings", s.requireSession(s.handleGetLogSettings))
	api.Handle("PUT /api/v1/logs/settings", s.requireSession(s.handleUpdateLogSettings))
	// 核心模板：只认登录会话（读取也是）。保存会重启核心、断开所有连接，模板还能让核心做它支持的事（日志写到哪个文件、
	// 缓存文件放哪里……），模板里也可能有密钥；与改核心路径、日志级别同理，没有让脚本调它的理由。
	api.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		s.writeError(w, r, &httpError{http.StatusNotFound, "not_found", "no such API endpoint"})
	})

	mux := newRouteMux()
	mux.Handle("POST /api/v1/backup/import", s.requireSession(s.requireXHR(s.handleImportBackup)))
	mux.Handle("POST /api/v1/core/versions/upload", s.requireSession(s.requireXHR(s.handleUploadCoreVersion)))
	mux.Handle("/api/v1/", requireJSON(s, api))
	mux.Handle("/", spa(s.cfg.Static, s.base))
	s.routes = append(s.routes, api.routes...)
	s.routes = append(s.routes, mux.routes...)
	return mux
}
