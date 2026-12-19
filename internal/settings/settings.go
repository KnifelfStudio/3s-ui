// Package settings 是面板设置页管理的那几项：节点地址、面板基础域名与端口（订阅与分享链接的前缀由它们推出）、面板路径。
// 键值存在 settings 表，各项的规则（取值范围、谁能改）都集中在这里。
package settings

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/KnifelfStudio/cantabox/internal/hostname"
	"github.com/KnifelfStudio/cantabox/internal/store"
)

// settings 表里这几项的键。
const (
	KeyNodeAddress = "node.address" // 分享链接与订阅里的节点地址（主机名或 IP），空表示自动
	KeyDomain      = "panel.domain" // 面板基础域名（用户访问面板用的域名，面板 HTTPS 的证书按它找），空表示没设置
	KeyPort        = "panel.port"   // 面板监听端口，缺省 DefaultPort；重启生效
	KeyPanelPath   = "panel.path"   // 面板路径段（不带斜杠），首次启动由 app 写入缺省值；重启生效
)

// DefaultPort 是没设置过面板端口时的缺省值。
const DefaultPort = 9527

// Values 是设置页上的全部设置。
type Values struct {
	NodeAddress string
	Domain      string // 面板基础域名，已小写；订阅地址的前缀是它加面板端口（有证书时用 https）
	Port        int    // 面板监听端口；重启生效
	PanelPath   string // 整个面板挂在 /<PanelPath>/ 下；重启生效
}

// InputError 表示提交的内容不合法，Msg 可以直接给用户看。httpapi 映射成 400。
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }

// panelPathRe：路径段只允许 URL 安全字符。
var panelPathRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// ValidPanelPath 判断 p 能不能当面板路径。"sub" 留给订阅端点 /sub/<令牌>：面板挂在 /sub/ 下时，
// 单段的前端路由（如 /sub/users）会被订阅端点截走。
func ValidPanelPath(p string) bool { return panelPathRe.MatchString(p) && p != "sub" }

func invalid(format string, args ...any) error { return &InputError{Msg: fmt.Sprintf(format, args...)} }

// Getter 是读设置所需的最小能力，*store.Settings 满足；键不存在时返回包装了 store.ErrNotFound 的错误。
type Getter interface {
	Get(ctx context.Context, key string) (string, error)
}

// Load 读出全部设置，缺失的键取缺省值。端口写坏了（不是 1–65535 的整数）时报错：面板拿它监听，宁可拒绝启动也不要悄悄换一个。
func Load(ctx context.Context, g Getter) (Values, error) {
	get := func(key string) (string, error) {
		value, err := g.Get(ctx, key)
		if errors.Is(err, store.ErrNotFound) {
			return "", nil
		}
		return value, err
	}
	var (
		v    Values
		err  error
		port string
	)
	if v.NodeAddress, err = get(KeyNodeAddress); err != nil {
		return Values{}, err
	}
	if v.Domain, err = get(KeyDomain); err != nil {
		return Values{}, err
	}
	if v.PanelPath, err = get(KeyPanelPath); err != nil {
		return Values{}, err
	}
	if port, err = get(KeyPort); err != nil {
		return Values{}, err
	}
	v.Port = DefaultPort
	if port != "" {
		if v.Port, err = strconv.Atoi(port); err != nil || !validPort(v.Port) {
			return Values{}, fmt.Errorf("setting %q = %q: want a port between 1 and 65535", KeyPort, port)
		}
	}
	return v, nil
}

func validPort(p int) bool { return p >= 1 && p <= 65535 }

// normalize 清理空白并校验，同一份规则管创建与更新。
func (v *Values) normalize() error {
	v.NodeAddress = strings.TrimSpace(v.NodeAddress)
	if v.NodeAddress != "" && !hostname.Valid(v.NodeAddress) {
		return invalid("node address must be a host name or an IP address, without scheme or port")
	}

	v.Domain = strings.ToLower(strings.TrimSpace(v.Domain))
	if v.Domain != "" && !hostname.Valid(v.Domain) {
		return invalid("panel domain must be a host name, without scheme, port or path")
	}

	v.Port = cmp.Or(v.Port, DefaultPort) // 漏写按缺省处理，与别的项"漏写即清空"一致
	if !validPort(v.Port) {
		return invalid("panel port must be between 1 and 65535")
	}

	// 前后的斜杠顺手去掉：照着地址栏抄过来的常带着。
	v.PanelPath = strings.Trim(strings.TrimSpace(v.PanelPath), "/")
	if !ValidPanelPath(v.PanelPath) {
		return invalid("panel path must be 1-64 characters of letters, digits, - and _, and not \"sub\"")
	}
	return nil
}

// Writer 是写设置所需的最小能力，在事务里使用。
type Writer interface {
	Set(ctx context.Context, key, value string) error
}

// TxRunner 在一个数据库事务里运行 fn：几项设置要么都写进去，要么都不写。
type TxRunner interface {
	InTx(ctx context.Context, fn func(Writer) error) error
}

// Config 是 Service 的依赖。
type Config struct {
	Store Getter   // 读已提交的设置
	Tx    TxRunner // 写
	// ActivePort 是这次启动时面板实际监听的端口（订阅地址里写它，而不是保存的、重启后才生效的那个）；
	// PortLocked 表示它由 -listen / PANEL_LISTEN 指定，设置里改不了。
	ActivePort int
	PortLocked bool
	// CheckPort 检查 port 能不能给面板用（没被入站或面板自己的其他端口占用、此刻能监听）；错误要能直接给用户看。nil 表示不检查。
	CheckPort func(ctx context.Context, port int) error
	// HTTPS 报告面板此刻是不是在用证书对外提供 HTTPS：是则订阅地址用 https。nil 表示没有。
	HTTPS func(ctx context.Context) (bool, error)
}

// Service 读写设置。
type Service struct{ cfg Config }

func NewService(cfg Config) (*Service, error) {
	if cfg.Store == nil || cfg.Tx == nil {
		return nil, errors.New("settings: Store and Tx are required")
	}
	return &Service{cfg: cfg}, nil
}

func (s *Service) Get(ctx context.Context) (Values, error) { return Load(ctx, s.cfg.Store) }

// Runtime 是这次启动时的端口情况：设置页据此判断保存的端口要不要重启才生效、能不能改。
type Runtime struct {
	ActivePort int
	PortLocked bool
}

func (s *Service) Runtime() Runtime {
	return Runtime{ActivePort: s.cfg.ActivePort, PortLocked: s.cfg.PortLocked}
}

// Update 用 v 替换全部设置。端口改了时先检查它能用，最后落库。
func (s *Service) Update(ctx context.Context, v Values) (Values, error) {
	if err := v.normalize(); err != nil {
		return Values{}, err
	}
	cur, err := s.Get(ctx)
	if err != nil {
		return Values{}, err
	}
	if v.Port != cur.Port {
		if s.cfg.PortLocked {
			return Values{}, invalid("the panel port is fixed by -listen or PANEL_LISTEN; change that and restart instead")
		}
		// 改回此刻在用的端口不必查：它当然是通的。
		if s.cfg.CheckPort != nil && v.Port != s.cfg.ActivePort {
			if err := s.cfg.CheckPort(ctx, v.Port); err != nil {
				return Values{}, invalid("%v", err)
			}
		}
	}
	err = s.cfg.Tx.InTx(ctx, func(w Writer) error {
		for _, kv := range [...][2]string{
			{KeyNodeAddress, v.NodeAddress},
			{KeyDomain, v.Domain},
			{KeyPort, strconv.Itoa(v.Port)},
			{KeyPanelPath, v.PanelPath},
		} {
			if err := w.Set(ctx, kv[0], kv[1]); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return Values{}, err
	}
	return v, nil
}

// PublicURL 是面板对外地址（订阅地址的前缀，scheme://域名[:端口]，不带末尾斜杠）：设置里的基础域名加这次启动的端口，
// 面板此刻在用证书时是 https，否则是 http；默认端口（443、80）省略。没设置基础域名时为空串。
func (s *Service) PublicURL(ctx context.Context) (string, error) {
	v, err := s.Get(ctx)
	if err != nil || v.Domain == "" {
		return "", err
	}
	scheme, def := "http", 80
	if s.cfg.HTTPS != nil {
		on, err := s.cfg.HTTPS(ctx)
		if err != nil {
			return "", err
		}
		if on {
			scheme, def = "https", 443
		}
	}
	host := v.Domain
	if strings.Contains(host, ":") { // IPv6 字面量
		host = "[" + host + "]"
	}
	if port := cmp.Or(s.cfg.ActivePort, v.Port); port != def {
		host += ":" + strconv.Itoa(port)
	}
	return scheme + "://" + host, nil
}

// ErrNodeAddressRequired 表示没有可用的节点地址：设置里没填，面板基础域名也没填，而这次请求的主机又不像公网地址。
var ErrNodeAddressRequired = errors.New("node address is not set and cannot be worked out from this request")

// NodeHost 是分享链接与订阅里写的节点地址：设置里的"节点地址"；没填就取"面板基础域名"；
// 再没有才用这次请求访问面板用的主机（requestHost，可带端口），且只在它像公网地址时：
// 面板在反向代理或容器之后，Host 常常是 127.0.0.1、网关 IP 或内网名，照着它生成的链接看着正常却连不上。
func (s *Service) NodeHost(ctx context.Context, requestHost string) (string, error) {
	v, err := s.Get(ctx)
	if err != nil {
		return "", err
	}
	if v.NodeAddress != "" {
		return v.NodeAddress, nil
	}
	if v.Domain != "" {
		return v.Domain, nil
	}
	if h, err := hostOf(requestHost); err == nil && publicHost(h) {
		return h, nil
	}
	return "", ErrNodeAddressRequired
}

// hostOf 取 hostport（可带端口）里的主机。
func hostOf(hostport string) (string, error) {
	u, err := url.Parse("//" + hostport)
	if err != nil {
		return "", err
	}
	return u.Hostname(), nil
}

// publicHost 判断 h 是不是像能从外网访问的地址：合法主机名或 IP，不是 localhost、回环、私网、链路本地或未指定地址，
// 主机名至少有一个点（单段的名字是内网名）。管理员明确填写的地址不受这条限制。
func publicHost(h string) bool {
	if h == "" || !hostname.Valid(h) {
		return false
	}
	if ip, err := netip.ParseAddr(h); err == nil {
		return ip.IsGlobalUnicast() && !ip.IsPrivate()
	}
	return strings.Contains(h, ".") && !strings.EqualFold(h, "localhost")
}
