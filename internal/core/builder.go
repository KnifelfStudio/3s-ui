package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"slices"
	"sync"

	"github.com/knifelf/3s-ui/internal/faillog"
	"github.com/knifelf/3s-ui/internal/inbound"
	"github.com/knifelf/3s-ui/internal/logbuf"
	"github.com/knifelf/3s-ui/internal/route"
	"github.com/knifelf/3s-ui/internal/rules"
	"github.com/knifelf/3s-ui/internal/store"
	"github.com/knifelf/3s-ui/internal/user"
)

// Builder 从数据库生成完整的 sing-box 配置，是整个面板里唯一拼 sing-box JSON 的地方。
// 现在有基础配置、入站和入站下的用户、出站（5.1，WireGuard 是 endpoint，5.4）、路由规则（5.2）、DNS（5.3）；统计（1.8）与在线连接（6.2）在 experimental 里，
// 数据都通过 Build 收到的 Querier 读取——它可能是调用方尚未提交的事务，所以读到的是"改完之后"的状态。
type Builder struct {
	// skips 记录因面板证书不可用而没有输出的入站，ruleSkips、dnsRuleSkips 记录因规则集还没下载而没有输出的路由规则与 DNS 规则，
	// keySkips 记录私钥解不开的 WireGuard 出站；零值 Builder（测试里）不记日志。
	skips, ruleSkips, dnsRuleSkips, keySkips *skipLog
	// ruleSets 是规则集的本地缓存（rules.Cache，<数据目录>/rules/），路由规则的 geosite/geoip 以 local 规则集引用其中的 srs。
	// 零值（Dir 为空）时没有可用的规则集，引用它们的规则不进配置。
	ruleSets rules.Cache
	// secrets 解密 WireGuard 出站的私钥（*secret.Box）。零值（nil）时解不开，见 wireguardKey。
	secrets route.Opener
}

// NewBuilder 返回记日志的 Builder：入站引用的面板证书不可用时，该入站不进配置；路由规则引用的规则集还没下载到时，
// 该规则不进配置；WireGuard 出站的私钥解不开时，它以不能握手的空私钥进配置。原因都只记一次警告，恢复时记一条。
// ruleSets.Dir 必须是绝对路径：sing-box 按自己的工作目录解析相对路径。secrets 是加密 WireGuard 私钥的那把主密钥。
func NewBuilder(log *slog.Logger, ruleSets rules.Cache, secrets route.Opener) Builder {
	return Builder{
		skips: newSkipLog(log, "inbound", "inbound left out of the sing-box config: its panel certificate is not usable",
			"inbound is back in the sing-box config: its panel certificate is usable again"),
		ruleSkips: newSkipLog(log, "route_rule", "route rule left out of the sing-box config: a rule set it uses has not been downloaded",
			"route rule is back in the sing-box config: its rule sets are available"),
		dnsRuleSkips: newSkipLog(log, "dns_rule", "DNS rule left out of the sing-box config: a rule set it uses has not been downloaded",
			"DNS rule is back in the sing-box config: its rule sets are available"),
		keySkips: newSkipLog(log, "outbound", "WireGuard outbound written without its private key, so traffic routed to it fails: the key cannot be decrypted (does secret.key belong to this database?); enter the private key again",
			"WireGuard outbound has its private key again"),
		ruleSets: ruleSets,
		secrets:  secrets,
	}
}

// document 是 sing-box 配置里面板关心的部分。切片字段在没有内容时必须序列化成 []，而不是 null。
type document struct {
	Log          logSection    `json:"log"`
	DNS          *dnsSection   `json:"dns,omitempty"`       // 没有 DNS 服务器、规则，设置也是缺省时省略，配置与 5.3 之前逐字节相同
	Endpoints    []any         `json:"endpoints,omitempty"` // WireGuard 出站（5.4）；没有时省略，配置与 5.4 之前逐字节相同
	Inbounds     []any         `json:"inbounds"`
	Outbounds    []any         `json:"outbounds"`
	Route        *routeSection `json:"route,omitempty"` // 没有路由规则、兜底是 direct 时省略，配置与 5.2 之前逐字节相同
	Experimental *experimental `json:"experimental,omitempty"`
}

type experimental struct {
	V2RayAPI *v2rayAPI `json:"v2ray_api,omitempty"`
	ClashAPI *clashAPI `json:"clash_api,omitempty"` // 在线连接（6.2）；没有端口与密钥时省略，配置与 6.2 之前逐字节相同
}

// v2rayAPI 让核心在本机端口上提供 gRPC 的流量统计（只统计列出的用户）。
type v2rayAPI struct {
	Listen string     `json:"listen"`
	Stats  v2rayStats `json:"stats"`
}

type v2rayStats struct {
	Enabled bool     `json:"enabled"`
	Users   []string `json:"users"`
}

type logSection struct {
	Level     string `json:"level"`
	Timestamp bool   `json:"timestamp"`
}

// Build 返回缩进的 JSON（便于人工查看磁盘上的配置）。
func (b Builder) Build(ctx context.Context, q store.Querier, f Features) ([]byte, error) {
	ins := store.NewInbounds(q)
	all, err := ins.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("list inbounds: %w", err)
	}
	if all, err = b.resolveCerts(ctx, ins, all); err != nil {
		return nil, err
	}
	active, err := store.NewUsers(q).ActiveBindings(ctx)
	if err != nil {
		return nil, err
	}
	inbounds, err := buildInbounds(all, active)
	if err != nil {
		return nil, err
	}
	exp, err := buildExperimental(ctx, q, f, active)
	if err != nil {
		return nil, err
	}
	level, err := LogLevel(ctx, q)
	if err != nil {
		return nil, err
	}
	dns, plan, err := b.buildDNS(ctx, q)
	if err != nil {
		return nil, err
	}
	obs, err := store.NewOutbounds(q).List(ctx)
	if err != nil {
		return nil, err
	}
	outbounds, endpoints, err := b.buildOutbounds(obs, plan.resolver)
	if err != nil {
		return nil, err
	}
	rt, err := b.buildRoute(ctx, q, plan)
	if err != nil {
		return nil, err
	}
	doc := document{
		// 时间戳总是开着：日志页按它解析每行的级别（见 parseLogLine）。
		Log:       logSection{Level: level.String(), Timestamp: true},
		DNS:       dns,
		Endpoints: endpoints,
		Inbounds:  inbounds,
		Outbounds: outbounds,
		Route:     rt,

		Experimental: exp,
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal sing-box config: %w", err)
	}
	out = append(out, '\n')
	// 基础模板是最底下一层：面板生成的内容盖在它上面（见 mergeTemplate）。没有模板时不碰 out。
	tmpl, err := BaseTemplate(ctx, q)
	if err != nil {
		return nil, err
	}
	if tmpl == "" {
		return out, nil
	}
	// 库里的模板坏了（保存时校验过，只可能是手工改库）就让构建失败而不是悄悄忽略：模板是用户特意写的内容。
	merged, err := mergeTemplate(tmpl, out)
	if err != nil {
		return nil, fmt.Errorf("base template: %w", err)
	}
	return merged, nil
}

// SettingLogLevel 是 settings 里 sing-box 日志级别的键（日志页设置）；缺失时是 info。
const SettingLogLevel = "core.log_level"

// SettingBaseTemplate 是 settings 里基础模板的键（设置页的「核心模板」）：一段 JSON 对象文本，缺失或空表示没有模板。
const SettingBaseTemplate = "core.base_template"

// LogLevels 是核心可用的日志级别。不提供 warn 及以上：Supervisor 靠 info 级的 "sing-box started" 判断启动成功
// （见 readyMarker），级别更高这行就没了，每次启动都会被当成失败；想少看日志应在日志页按级别过滤显示。
var LogLevels = []logbuf.Level{logbuf.LevelTrace, logbuf.LevelDebug, logbuf.LevelInfo}

// CheckLogLevel 检查 l 能不能用作核心的日志级别。
func CheckLogLevel(l logbuf.Level) error {
	if !slices.Contains(LogLevels, l) {
		return invalid("the sing-box log level must be trace, debug or info: higher levels hide the startup line the panel waits for; filter what is shown on the log page instead")
	}
	return nil
}

// LogLevel 读设置里的核心日志级别。库被手工改坏（认不出、或是 warn 及以上）时退回 info，
// 而不是让整份配置失败、核心起不来：日志级别不值得拖垮代理。
func LogLevel(ctx context.Context, q store.Querier) (logbuf.Level, error) {
	v, err := store.NewSettings(q).Get(ctx, SettingLogLevel)
	if errors.Is(err, store.ErrNotFound) {
		return logbuf.LevelInfo, nil
	}
	if err != nil {
		return 0, err
	}
	l, err := logbuf.ParseLevel(v)
	if err != nil || CheckLogLevel(l) != nil {
		return logbuf.LevelInfo, nil
	}
	return l, nil
}

// buildInbounds 输出所有启用的入站及其下启用的用户，顺序固定（入站按 id，入站内的用户按用户 id）：
// 相同的数据库状态必须生成逐字节相同的配置，否则 Apply 会以为配置变了而白白重启核心、断开所有连接。
// active 是 store.Users.ActiveBindings 的结果（已按入站、用户排好序）。
func buildInbounds(all []inbound.Inbound, active []user.Binding) ([]any, error) {
	byInbound := make(map[int64][]user.Binding)
	for _, b := range active {
		byInbound[b.InboundID] = append(byInbound[b.InboundID], b)
	}
	out := []any{} // 没有入站时要序列化成 []，不是 null
	for _, in := range all {
		if !in.Enabled {
			continue
		}
		bindings := byInbound[in.ID]
		// sing-box 在没有任何用户时拒绝初始化这种入站（Naive），所以没有用户时整个入站不输出。
		if inboundKinds[in.Protocol].needsUsers && len(bindings) == 0 {
			continue
		}
		obj, ok := renderInbound(in, bindings)
		if !ok {
			return nil, fmt.Errorf("inbound %q: unsupported protocol %q", in.Name, in.Protocol)
		}
		out = append(out, obj)
	}
	return out, nil
}

// resolveCerts 把引用面板证书的启用入站换成证书文件的路径（续签后路径不变，sing-box 自己监听文件、热重载内容）。
// 证书不在了、还没签发或文件读不到的入站不进配置，而不是让整份配置失败：sing-box 加载不了证书就拒绝启动，
// 其余入站不该被它拖垮，面板启动时的核心也一样。手填路径的入站不在此列：路径在创建时校验过，
// 文件丢了照旧由 sing-box check 报错（与 3.3 之前一致）。
func (b Builder) resolveCerts(ctx context.Context, ins *store.Inbounds, all []inbound.Inbound) ([]inbound.Inbound, error) {
	out := make([]inbound.Inbound, 0, len(all))
	results := map[int64]skipResult{}
	for _, in := range all {
		if !in.Enabled || in.TLS.Mode != inbound.TLSCert || in.TLS.CertID == 0 {
			out = append(out, in)
			continue
		}
		c, ok, err := ins.Cert(ctx, in.TLS.CertID)
		if err != nil {
			return nil, err
		}
		problem := unusableCert(c, ok)
		results[in.ID] = skipResult{name: in.Name, err: problem}
		if problem != nil {
			continue
		}
		in.TLS.CertificatePath, in.TLS.KeyPath = c.CertFile, c.KeyFile
		out = append(out, in)
	}
	b.skips.report(results)
	return out, nil
}

// unusableCert 说明面板证书为什么不能交给 sing-box；能用时返回 nil。ok 为 false 表示证书记录不存在。
func unusableCert(c inbound.PanelCert, ok bool) error {
	switch {
	case !ok:
		return errors.New("the certificate no longer exists")
	case !c.Issued:
		return fmt.Errorf("the certificate for %s has not been issued", c.Domain)
	}
	for _, path := range []string{c.CertFile, c.KeyFile} {
		f, err := os.Open(path) // sing-box 与面板是同一用户：面板能打开，它就能读
		if err != nil {
			return fmt.Errorf("the certificate for %s: %w", c.Domain, err)
		}
		_ = f.Close()
	}
	return nil
}

type skipResult struct {
	name string
	err  error // nil 即这一次输出了
}

// skipLog 按对象（入站、路由规则）记"没进配置"的日志。Build 每次 Apply 都会运行，同一个原因只记一次，恢复时记一条。
type skipLog struct {
	log            *slog.Logger
	kind           string // 日志里的属性名：对象的名字是 <kind>，id 是 <kind>_id
	failMsg, okMsg string
	mu             sync.Mutex // Build 在写锁内串行，锁只是不让这一点成为隐含前提
	by             map[int64]*faillog.Reporter
}

func newSkipLog(log *slog.Logger, kind, failMsg, okMsg string) *skipLog {
	return &skipLog{log: log, kind: kind, failMsg: failMsg, okMsg: okMsg, by: map[int64]*faillog.Reporter{}}
}

// report 用这一次构建里每个相关对象的结果更新日志；不再出现的对象（删了、停了、不再依赖证书或规则集）忘掉。
func (s *skipLog) report(results map[int64]skipResult) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for id := range s.by {
		if _, ok := results[id]; !ok {
			delete(s.by, id)
		}
	}
	for id, r := range results {
		rep, ok := s.by[id]
		if !ok {
			if r.err == nil {
				continue
			}
			rep = faillog.New(s.log.With(s.kind, r.name, s.kind+"_id", id), s.failMsg, s.okMsg)
			s.by[id] = rep
		}
		rep.Report(r.err)
	}
}

// buildExperimental 在核心支持且已分配端口时开启 V2Ray API（统计所有有凭据可用的用户）与 Clash API（在线连接）。
// 两样都没有时返回 nil，配置里就没有 experimental 一节（见 Features）。
func buildExperimental(ctx context.Context, q store.Querier, f Features, active []user.Binding) (*experimental, error) {
	var exp experimental
	if f.V2RayAPI {
		v, err := buildV2RayAPI(ctx, q, active)
		if err != nil {
			return nil, err
		}
		exp.V2RayAPI = v
	}
	if f.ClashAPI {
		api, ok, err := clashAPISettings(ctx, q)
		if err != nil {
			return nil, err
		}
		if ok {
			exp.ClashAPI = &api
		}
	}
	if exp == (experimental{}) {
		return nil, nil
	}
	return &exp, nil
}

func buildV2RayAPI(ctx context.Context, q store.Querier, active []user.Binding) (*v2rayAPI, error) {
	port, ok, err := statsPort(ctx, q)
	if err != nil || !ok {
		return nil, err
	}
	names := map[int64]string{}
	for _, b := range active {
		names[b.UserID] = b.UserName
	}
	users := []string{} // 没有用户时要序列化成 []，不是 null；按用户 id 排，改名不会打乱顺序
	for _, id := range slices.Sorted(maps.Keys(names)) {
		users = append(users, names[id])
	}
	return &v2rayAPI{Listen: statsAddr(port), Stats: v2rayStats{Enabled: true, Users: users}}, nil
}
