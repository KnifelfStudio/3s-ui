// Package subscription 是订阅：客户端凭地址里的令牌定时拉取一个用户的全部节点，渲染成它认识的格式。
// 这里管令牌（查找、重置）、选哪些节点、用哪个渲染器、订阅地址怎么拼；HTTP 端点在 httpapi，节点模型在 share。
package subscription

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/rules"
	"github.com/KnifelfStudio/cantabox/internal/share"
	"github.com/KnifelfStudio/cantabox/internal/user"
)

// Store 是订阅要读写的数据，由 app 用 store 实现。
type Store interface {
	UserByToken(ctx context.Context, token string) (user.User, error) // 没有时 user.ErrNotFound
	Users(ctx context.Context) ([]user.User, error)
	Inbounds(ctx context.Context) ([]inbound.Inbound, error)
	Bindings(ctx context.Context) ([]user.Binding, error)          // 含停用与被暂停用户的，按入站 id 排序
	Period(ctx context.Context, userID int64) (user.Period, error) // 当前周期累计；没有记录时是零值
	SetSubToken(ctx context.Context, userID int64, token string) error
	// Text 与 SetText 读写管理员写的一段文本设置（自定义规则、各格式的模板），键见 settingCustomRules 与 templateKey；没设置过是空串。
	Text(ctx context.Context, key string) (string, error)
	SetText(ctx context.Context, key, text string) error
}

// settingCustomRules 是自定义规则（Clash 语法，见 rules.ParseCustom）的设置键。
const settingCustomRules = "subscription.custom_rules"

// templateKey 是格式 f 的模板的设置键。
func templateKey(f format) string { return "subscription.template." + string(f) }

// Settings 是订阅用到的两项设置，由 settings.Service 实现。
type Settings interface {
	// NodeHost 是节点里写的地址；requestHost 是客户端拉订阅用的主机，设置里没填时的最后退路。
	NodeHost(ctx context.Context, requestHost string) (string, error)
	PublicURL(ctx context.Context) (string, error) // 面板对外地址，没设置时为空串
}

// RuleSets 是面板缓存的规则集文件，由 rules.Cache 实现（下载与更新是 rules.Updater 的事）。
type RuleSets interface {
	Has(s rules.Set, f rules.Format) bool
	Open(s rules.Set, f rules.Format) (*os.File, error) // 没有时 errors.Is(err, fs.ErrNotExist)
}

// Table 是订阅的分流表（管理员在设置里管理），*rules.Service 实现。
type Table interface {
	Table(ctx context.Context) ([]rules.Entry, error)
}

// Config 是 Service 的依赖。
type Config struct {
	Store    Store
	Settings Settings
	RuleSets RuleSets
	// Table 是分流表，可以为空：为空时用默认表 rules.Table()。
	Table Table
	Log   *slog.Logger // 可空，默认 slog.Default()
	// Now 与 Loc 用来判定流量周期是否已跨过重置日（与 user.Config 同义，Loc 要与它一致），可空，默认 time.Now 与本地时区。
	Now func() time.Time
	Loc *time.Location
}

// Service 生成订阅内容与订阅地址，并负责重置令牌。
type Service struct {
	cfg Config

	mu     sync.Mutex
	logged map[skipKey]bool // 已经记过日志的跳过项
}

func NewService(cfg Config) (*Service, error) {
	if cfg.Store == nil || cfg.Settings == nil || cfg.RuleSets == nil {
		return nil, errors.New("subscription: Store, Settings and RuleSets are required")
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Loc == nil {
		cfg.Loc = time.Local
	}
	return &Service{cfg: cfg, logged: make(map[skipKey]bool)}, nil
}

// ErrNotFound 表示这个令牌没有可给的订阅：令牌不存在，或用户被管理员停用。两者对外不加区分，
// 拿着旧地址的人看不出这个令牌是否存在过。
var ErrNotFound = errors.New("subscription not found")

// InputError 表示提交的内容不合法（自定义规则），Msg 可以直接给用户看。httpapi 映射成 400。
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }

// Request 是一次订阅拉取。
type Request struct {
	Token     string
	Host      string // 客户端访问订阅用的主机（Host 头，可带端口）
	Format    string // ?format= 参数的原值，可空；认不出的值当作没给（见 pickFormat）
	UserAgent string
	// RuleSetPath 是这个订阅的规则集文件所在的路径（/sub/<令牌>/rules/），由 HTTP 层给出：路由归它管。
	RuleSetPath string
	// Origin 是客户端拉订阅用的源（scheme://host[:port]），由 HTTP 层按请求给出；没设置面板对外地址时规则集地址用它作前缀。
	Origin string
}

// Result 是渲染好的订阅。
type Result struct {
	ContentType string
	Body        []byte
	Headers     map[string]string // 流量、更新间隔、配置名等响应头（见 responseHeaders），与格式无关
}

// Render 返回令牌对应用户的订阅：他绑定的、启用中的入站各一个节点（停用的入站连不上，不给）。
//
// 用户被管理员停用时返回 ErrNotFound：停用是"收回访问"，客户端不该再拿到任何东西。
// 被配额判定暂停（超额、到期）的用户照常拿到真实节点：暂停是暂时的，重置日到了或续期后自动恢复，
// 客户端不用重新导入；节点此时连不上，剩余流量与到期由响应头告诉客户端（2.5）。
//
// 分流：sing-box 与 Clash 都照分流表（Config.Table）渲染；v2ray 只有节点链接，不带分流。
// 规则引用的规则集只有已缓存时才写进订阅，下载地址以面板对外地址为前缀，没设置时用客户端拉订阅的源；
// 拿不到的记一次日志，由渲染器省略或改用客户端内置的规则，订阅本身照常给出：规则集更新失败不影响订阅可用。
func (s *Service) Render(ctx context.Context, req Request) (Result, error) {
	u, err := s.user(ctx, req.Token)
	if err != nil {
		return Result{}, err
	}
	// 令牌验过之后才选格式；选格式本身不会失败，所以格式参数不会让有效与无效令牌的响应有差别。
	f := pickFormat(req.Format, req.UserAgent)
	r := renderers[f]
	period, err := s.cfg.Store.Period(ctx, u.ID)
	if err != nil {
		return Result{}, err
	}
	// ponytail: 每次拉取都读出全部入站与全部用户的绑定，再在内存里挑这个用户的。自用面板是几十个用户与入站的量级，
	// 这比为订阅单开一条按用户查的 SQL 简单；量大了再给 Store 加按用户读绑定的方法。无效令牌在这之前已经返回，放大不了读取。
	inbounds, err := s.cfg.Store.Inbounds(ctx)
	if err != nil {
		return Result{}, err
	}
	bindings, err := s.cfg.Store.Bindings(ctx)
	if err != nil {
		return Result{}, err
	}
	var nodes []share.Node
	for _, n := range share.Nodes(u.ID, inbounds, bindings) {
		if n.Inbound.Enabled {
			nodes = append(nodes, n)
		}
	}
	// 只在确有节点没有自己的地址时才取全局节点地址：没有节点的用户、或入站都填了地址时，
	// 不该因为设置里没填节点地址而拿到 500。地址先于 Unsupported 填好，渲染器判断"能不能表示"与真正渲染时看到的是同一个节点。
	if err := share.FillHost(nodes, func() (string, error) { return s.cfg.Settings.NodeHost(ctx, req.Host) }); err != nil {
		return Result{}, err
	}
	supported := nodes[:0]
	for _, n := range nodes {
		if reason := r.Unsupported(n); reason != "" {
			s.warnOnce(skipKey{fmt.Sprint("inbound ", n.Inbound.ID), f, reason}, "subscription node skipped",
				"inbound", n.Inbound.Name, "protocol", string(n.Inbound.Protocol))
			continue
		}
		supported = append(supported, n)
	}
	nodes = supported
	p := Profile{Nodes: nodes}
	if rf := r.RuleSetFormat(); len(nodes) > 0 && rf != "" { // 没有节点时一律拒绝，用不到分流
		if p.Table, err = s.table(ctx); err != nil {
			return Result{}, err
		}
		if p.RuleSets, err = s.ruleSetLinks(ctx, f, rf, p.Table, req.Origin, req.RuleSetPath); err != nil {
			return Result{}, err
		}
		if p.Custom, err = s.customRules(ctx); err != nil {
			return Result{}, err
		}
	}
	body, err := r.Render(p)
	if err != nil {
		return Result{}, err
	}
	// 模板只在有节点时合并：没有节点的订阅拒绝一切，模板里的出站与规则不该让它悄悄放行。
	if len(nodes) > 0 && slices.Contains(templateFormats, f) {
		tmpl, err := s.cfg.Store.Text(ctx, templateKey(f))
		if err != nil {
			return Result{}, err
		}
		if body, err = applyTemplate(f, tmpl, body); err != nil {
			return Result{}, err
		}
	}
	return Result{ContentType: r.ContentType(), Body: body, Headers: responseHeaders(info(u, period, s.cfg.Now(), s.cfg.Loc))}, nil
}

// Info 返回令牌对应用户自己的用量与状态（订阅详情页用）。令牌无效、用户被停用与 Render 一样是 ErrNotFound；
// 被配额判定暂停的照常返回，状态里写着原因。
func (s *Service) Info(ctx context.Context, token string) (Info, error) {
	u, err := s.user(ctx, token)
	if err != nil {
		return Info{}, err
	}
	p, err := s.cfg.Store.Period(ctx, u.ID)
	if err != nil {
		return Info{}, err
	}
	return info(u, p, s.cfg.Now(), s.cfg.Loc), nil
}

// Valid 判断令牌此刻能不能用（与 Render、Info 同一个判定），不能用是 ErrNotFound。详情页的每个资源文件都凭它给，
// 所以只查用户、不读用量：打开一次页面要取十几个文件。
func (s *Service) Valid(ctx context.Context, token string) error {
	_, err := s.user(ctx, token)
	return err
}

// user 按令牌找到可以拿订阅的用户：令牌不存在与用户被管理员停用都是 ErrNotFound。
func (s *Service) user(ctx context.Context, token string) (user.User, error) {
	if token == "" {
		return user.User{}, ErrNotFound
	}
	u, err := s.cfg.Store.UserByToken(ctx, token)
	if errors.Is(err, user.ErrNotFound) || (err == nil && !u.Enabled) {
		return user.User{}, ErrNotFound
	}
	return u, err
}

// table 取渲染用的分流表；取不到就让订阅失败，不悄悄换成默认表：管理员改过的表被默认表盖掉，比拿不到订阅更难发现。
func (s *Service) table(ctx context.Context) ([]rules.Entry, error) {
	if s.cfg.Table == nil {
		return rules.Table(), nil
	}
	return s.cfg.Table.Table(ctx)
}

// ruleSetLinks 给分流表引用的每个已缓存的规则集一个下载地址：面板对外地址 + 这个订阅的规则集路径 + 文件名（见 Profile.RuleSets），
// 文件格式是渲染器读的 rf。客户端自己去下载，地址必须是绝对的：没设置面板对外地址时退回 origin（客户端拉订阅用的源）——
// 它拉得到订阅，就拉得到同一源下的规则集；只有两者都没有时才给空地址。
// 还没下载到的不放进去。不退回上游的地址：上游在一些网络里连不上，
// sing-box 第一次启动时下载不到规则集会直接起不来，省略那条规则比让客户端起不来好。
func (s *Service) ruleSetLinks(ctx context.Context, f format, rf rules.Format, table []rules.Entry, origin, path string) (map[rules.Set]string, error) {
	base, err := s.cfg.Settings.PublicURL(ctx)
	if err != nil {
		return nil, err
	}
	if base == "" {
		base = origin
	}
	sets := rules.SetsOf(table)
	links := make(map[rules.Set]string, len(sets))
	for _, set := range sets {
		switch {
		case !s.cfg.RuleSets.Has(set, rf):
			s.warnOnce(skipKey{set.Tag(), f, "not downloaded yet, see the rule set updater log"}, "subscription rule set unavailable", "rule_set", set.Tag())
		case base == "":
			s.warnOnce(skipKey{set.Tag(), f, "neither the panel public URL nor the request origin is known"}, "subscription rule set unavailable", "rule_set", set.Tag())
			links[set] = ""
		default:
			links[set] = base + path + set.File(rf)
		}
	}
	return links, nil
}

// RuleSetFile 是一个打开的规则集文件，调用方负责 Close。
type RuleSetFile struct {
	*os.File
	ContentType string
}

// RuleSet 打开令牌对应订阅里的一个规则集文件：订阅里规则集的下载地址指向这里。令牌无效、用户被停用、文件名认不出、
// 还没缓存，一律 ErrNotFound。规则集本身是公开数据，凭令牌给是为了让这个地址与订阅一样，在没有令牌的人看来与不存在的路径无异，
// 不成为认出面板的指纹。
func (s *Service) RuleSet(ctx context.Context, token, file string) (RuleSetFile, error) {
	if _, err := s.user(ctx, token); err != nil {
		return RuleSetFile{}, err
	}
	set, f, ok := rules.ParseFile(file)
	if !ok {
		return RuleSetFile{}, ErrNotFound
	}
	fh, err := s.cfg.RuleSets.Open(set, f)
	if errors.Is(err, fs.ErrNotExist) {
		return RuleSetFile{}, ErrNotFound
	}
	if err != nil {
		return RuleSetFile{}, err
	}
	ct := "application/octet-stream"
	switch f {
	case rules.YAML:
		ct = "text/yaml; charset=utf-8"
	}
	return RuleSetFile{File: fh, ContentType: ct}, nil
}

// skipKey 是一条"这种格式里少了什么"的日志：subject 是入站（inbound <id>）或规则集的标签。
type skipKey struct {
	subject string
	format  format
	reason  string
}

// warnOnce 同一个对象、格式、原因只记一次：客户端每隔几小时拉一次，每次都记会把日志刷满；入站改了协议或原因变了才会再记。
// 条目数以（入站数 + 规则集数）乘格式数为上限。
func (s *Service) warnOnce(k skipKey, msg string, args ...any) {
	s.mu.Lock()
	seen := s.logged[k]
	s.logged[k] = true
	s.mu.Unlock()
	if !seen {
		s.cfg.Log.Warn(msg, append(args, "format", string(k.format), "reason", k.reason)...)
	}
}

// URLs 返回每个用户的订阅地址（用户 id → 地址）。path 是订阅端点的路径前缀（/sub/），由 HTTP 层给出：路由归它管。
//
// 前缀取设置里的面板对外地址。没设置时只返回路径（以 / 开头的相对引用），由调用方按它访问面板用的地址补全，
// 在浏览器里就是当前页面的源。这里不去猜：面板在代理之后看不到浏览器那一侧是不是 https。
func (s *Service) URLs(ctx context.Context, path string) (map[int64]string, error) {
	prefix, err := s.cfg.Settings.PublicURL(ctx)
	if err != nil {
		return nil, err
	}
	users, err := s.cfg.Store.Users(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]string, len(users))
	for _, u := range users {
		out[u.ID] = prefix + path + url.PathEscape(u.SubToken)
	}
	return out, nil
}

// Reset 给用户换一个新的订阅令牌，旧地址立即失效：每次拉取都按令牌查库，没有缓存。不存在时返回 user.ErrNotFound。
// 令牌不进 sing-box 配置，所以不用 Apply。
func (s *Service) Reset(ctx context.Context, userID int64) error {
	token, err := user.NewSubToken()
	if err != nil {
		return err
	}
	return s.cfg.Store.SetSubToken(ctx, userID, token)
}

// CustomRules 返回已保存的自定义规则文本（Clash 语法，见 rules.ParseCustom）；没有时是空串。
func (s *Service) CustomRules(ctx context.Context) (string, error) {
	return s.cfg.Store.Text(ctx, settingCustomRules)
}

// SetCustomRules 整体替换自定义规则并返回保存后的文本（去掉首尾空白）。只影响之后拉取的订阅，不碰核心。
// 不合法时返回 *InputError，信息里有出错的行号。
func (s *Service) SetCustomRules(ctx context.Context, text string) (string, error) {
	text = strings.TrimSpace(text)
	if _, err := rules.ParseCustom(text); err != nil {
		return "", &InputError{Msg: err.Error()}
	}
	if err := s.cfg.Store.SetText(ctx, settingCustomRules, text); err != nil {
		return "", err
	}
	return text, nil
}

// customRules 读出并解析自定义规则（保存时校验过；库里的坏了只可能是手工改库，让订阅失败而不是悄悄丢掉规则）。
func (s *Service) customRules(ctx context.Context) ([]rules.Entry, error) {
	text, err := s.cfg.Store.Text(ctx, settingCustomRules)
	if err != nil {
		return nil, err
	}
	return rules.ParseCustom(text)
}

// ErrNoTemplate 表示这种格式没有模板（v2ray，或认不出的格式名）。
var ErrNoTemplate = errors.New("this subscription format has no template")

// templateFormat 把格式名（sing-box、clash）换成有模板的格式。
func templateFormat(name string) (format, error) {
	if f := format(name); slices.Contains(templateFormats, f) {
		return f, nil
	}
	return "", ErrNoTemplate
}

// Template 返回格式 name 的模板（sing-box 是 JSON、Clash 是 YAML 的文本）；没有时是空串。
func (s *Service) Template(ctx context.Context, name string) (string, error) {
	f, err := templateFormat(name)
	if err != nil {
		return "", err
	}
	return s.cfg.Store.Text(ctx, templateKey(f))
}

// SetTemplate 整体替换格式 name 的模板并返回保存后的文本（去掉首尾空白）。只影响之后拉取的订阅，不碰核心。
// 形状不对（不是对象、太大）返回 *InputError。
func (s *Service) SetTemplate(ctx context.Context, name, text string) (string, error) {
	f, err := templateFormat(name)
	if err != nil {
		return "", err
	}
	text = strings.TrimSpace(text)
	if err := checkTemplate(f, text); err != nil {
		return "", err
	}
	if err := s.cfg.Store.SetText(ctx, templateKey(f), text); err != nil {
		return "", err
	}
	return text, nil
}
