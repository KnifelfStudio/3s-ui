// Package settings 是面板设置页管理的那几项：对外地址（订阅与分享链接用）、面板路径、PROXY protocol、核心二进制路径。
// 键值存在 settings 表，各项的规则（取值范围、谁能改）都集中在这里。
package settings

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/knifelf/3s-ui/internal/core"
	"github.com/knifelf/3s-ui/internal/hostname"
	"github.com/knifelf/3s-ui/internal/store"
)

// settings 表里这几项的键。
const (
	KeyNodeAddress   = "node.address"         // 分享链接与订阅里的节点地址（主机名或 IP），空表示自动
	KeyPublicURL     = "panel.public_url"     // 面板对外地址（订阅链接前缀），如 https://panel.example.com
	KeyPanelPath     = "panel.path"           // 面板路径段（不带斜杠），首次启动由 app 写入缺省值；重启生效
	KeyProxyProtocol = "panel.proxy_protocol" // "true"/"false"，缺省为关
	KeyBinaryPath    = core.SettingBinaryPath // 核心二进制路径，空表示由核心版本管理决定
)

// Values 是设置页上的全部设置。
type Values struct {
	NodeAddress    string
	PublicURL      string
	PanelPath      string // 整个面板挂在 /<PanelPath>/ 下；重启生效
	ProxyProtocol  bool   // 面板在发 PROXY protocol 的前置代理之后时开启；重启生效
	CoreBinaryPath string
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

// Load 读出全部设置，缺失的键取缺省值。值不合法（比如布尔写成了别的）时报错：PROXY protocol 是安全相关的开关，
// 宁可拒绝启动也不要悄悄按"关"处理。
func Load(ctx context.Context, g Getter) (Values, error) {
	get := func(key string) (value string, found bool, err error) {
		value, err = g.Get(ctx, key)
		if errors.Is(err, store.ErrNotFound) {
			return "", false, nil
		}
		return value, err == nil, err
	}
	var (
		v   Values
		err error
	)
	if v.NodeAddress, _, err = get(KeyNodeAddress); err != nil {
		return Values{}, err
	}
	if v.PublicURL, _, err = get(KeyPublicURL); err != nil {
		return Values{}, err
	}
	if v.CoreBinaryPath, _, err = get(KeyBinaryPath); err != nil {
		return Values{}, err
	}
	if v.PanelPath, _, err = get(KeyPanelPath); err != nil {
		return Values{}, err
	}
	// 只有键不存在才是缺省的"关"；存在却不是布尔（包括空串）就是写坏了。
	proxy, found, err := get(KeyProxyProtocol)
	if err != nil {
		return Values{}, err
	}
	if found {
		if v.ProxyProtocol, err = strconv.ParseBool(proxy); err != nil {
			return Values{}, fmt.Errorf("setting %q = %q: want true or false", KeyProxyProtocol, proxy)
		}
	}
	return v, nil
}

// normalize 清理空白并校验，同一份规则管创建与更新。
func (v *Values) normalize() error {
	v.NodeAddress = strings.TrimSpace(v.NodeAddress)
	if v.NodeAddress != "" && !hostname.Valid(v.NodeAddress) {
		return invalid("node address must be a host name or an IP address, without scheme or port")
	}

	v.PublicURL = strings.TrimSpace(v.PublicURL)
	if v.PublicURL != "" {
		u, err := url.Parse(v.PublicURL)
		switch {
		case err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "":
			return invalid("public URL must look like https://panel.example.com")
		case u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/"):
			return invalid("public URL must be just the scheme, host and optional port")
		}
		v.PublicURL = u.Scheme + "://" + u.Host // 去掉末尾的斜杠，拼订阅路径时不必再处理
	}

	// 前后的斜杠顺手去掉：照着地址栏抄过来的常带着。
	v.PanelPath = strings.Trim(strings.TrimSpace(v.PanelPath), "/")
	if !ValidPanelPath(v.PanelPath) {
		return invalid("panel path must be 1-64 characters of letters, digits, - and _, and not \"sub\"")
	}

	v.CoreBinaryPath = strings.TrimSpace(v.CoreBinaryPath)
	if v.CoreBinaryPath != "" {
		if !filepath.IsAbs(v.CoreBinaryPath) {
			return invalid("core binary path must be absolute")
		}
		v.CoreBinaryPath = filepath.Clean(v.CoreBinaryPath)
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
	// CheckFile 与 CheckRun 一起验证一个核心二进制路径能用（core.CheckBinaryFile、core.CheckBinary）。
	// CheckFile 只看文件（存在、可执行），不运行任何东西，先做：路径打错就不必去运行它。
	// CheckRun 会运行这个程序，Update 在 CheckFile 通过之后才调用。
	CheckFile func(path string) error
	CheckRun  func(ctx context.Context, path string) error
}

// Service 读写设置。
type Service struct{ cfg Config }

func NewService(cfg Config) (*Service, error) {
	if cfg.Store == nil || cfg.Tx == nil || cfg.CheckFile == nil || cfg.CheckRun == nil {
		return nil, errors.New("settings: Store, Tx, CheckFile and CheckRun are required")
	}
	return &Service{cfg: cfg}, nil
}

func (s *Service) Get(ctx context.Context) (Values, error) { return Load(ctx, s.cfg.Store) }

// Update 用 v 替换全部设置。核心路径改了时先做不运行程序的检查（CheckFile），再运行核心二进制校验（CheckRun），最后落库。
func (s *Service) Update(ctx context.Context, v Values) (Values, error) {
	if err := v.normalize(); err != nil {
		return Values{}, err
	}
	cur, err := s.Get(ctx)
	if err != nil {
		return Values{}, err
	}
	binaryChanged := v.CoreBinaryPath != cur.CoreBinaryPath && v.CoreBinaryPath != ""
	if binaryChanged {
		if err := s.cfg.CheckFile(v.CoreBinaryPath); err != nil {
			return Values{}, invalid("core binary: %v", err)
		}
	}
	if binaryChanged {
		if err := s.cfg.CheckRun(ctx, v.CoreBinaryPath); err != nil {
			return Values{}, invalid("core binary: %v", err)
		}
	}
	err = s.cfg.Tx.InTx(ctx, func(w Writer) error {
		for _, kv := range [...][2]string{
			{KeyNodeAddress, v.NodeAddress},
			{KeyPublicURL, v.PublicURL},
			{KeyPanelPath, v.PanelPath},
			{KeyProxyProtocol, strconv.FormatBool(v.ProxyProtocol)},
			{KeyBinaryPath, v.CoreBinaryPath},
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

// PublicURL 是设置里的面板对外地址（订阅地址的前缀，scheme://host[:port]，不带末尾斜杠），没设置时为空串。
func (s *Service) PublicURL(ctx context.Context) (string, error) {
	v, err := s.Get(ctx)
	return v.PublicURL, err
}

// ErrNodeAddressRequired 表示没有可用的节点地址：设置里没填，面板对外地址也没填，而这次请求的主机又不像公网地址。
var ErrNodeAddressRequired = errors.New("node address is not set and cannot be worked out from this request")

// NodeHost 是分享链接与订阅里写的节点地址：设置里的"节点地址"；没填就取"面板对外地址"的主机；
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
	if v.PublicURL != "" {
		if u, err := url.Parse(v.PublicURL); err == nil && u.Hostname() != "" {
			return u.Hostname(), nil
		}
	}
	if u, err := url.Parse("//" + requestHost); err == nil && publicHost(u.Hostname()) {
		return u.Hostname(), nil
	}
	return "", ErrNodeAddressRequired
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
