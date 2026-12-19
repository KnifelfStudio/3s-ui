// Package config 读取面板自身的配置（监听地址、数据目录）。
// 其余设置（面板路径、对外地址等）属于运行期数据，存在数据库里，不在这里。
package config

import (
	"errors"
	"flag"
	"fmt"
	"net"
	"net/url"
	"strconv"
)

const (
	envListen        = "PANEL_LISTEN"
	envDataDir       = "PANEL_DATA_DIR"
	envProxyProtocol = "PANEL_PROXY_PROTOCOL"
	envTelegramAPI   = "PANEL_TELEGRAM_API"
	envWarpAPI       = "PANEL_WARP_API"

	defaultDataDir = "data"
)

// Config 是面板进程启动所需的全部配置。
type Config struct {
	// Listen 是显式指定的面板监听地址；空表示监听所有地址，端口取设置页里的「面板端口」（缺省 9527，装好即可从浏览器访问）。
	// 只想本机可达就把 PANEL_LISTEN 设成 127.0.0.1:9527，此时设置页里的端口不再起作用。
	Listen string
	// DataDir 存放数据库、证书、sing-box 二进制和备份。
	DataDir string
	// ProxyProtocol 为 true 时面板监听器要求每条连接带 PROXY protocol 头（面板在发它的前置代理之后才开）。
	// 只能由环境变量或命令行参数设置：开错了进不了面板，改环境变量重启即可恢复，不必碰数据库。
	ProxyProtocol bool
	// PassphraseFile 是 restore 命令读备份口令的文件（"-" 为标准输入）；口令不走命令行参数，免得进 shell 历史。
	PassphraseFile string
	// Args 是参数之后的位置参数（restore 命令的归档路径）。
	Args []string
	// TelegramAPI 非空时替换 Telegram Bot API 的基址，只用于本机联调（假的 Bot API）。只认回环地址：
	// Bot Token 在请求路径里，这个口子不能变成"把 Token 发到任意地址"；能改面板环境变量的人本来就能读整个数据目录。
	TelegramAPI string
	// WarpAPI 非空时替换 Cloudflare Warp 注册接口的基址，只用于本机联调（假的注册接口）。同样只认回环地址，
	// 而且没有对应的设置项：被盗的会话不能借它让面板去请求任意地址。
	WarpAPI string
}

// Load 按"命令行参数 > 环境变量 > 默认值"的优先级解析配置。
// getenv 由调用方注入（通常是 os.Getenv），便于测试。
func Load(args []string, getenv func(string) string) (Config, error) {
	cfg := Config{
		Listen:      getenv(envListen),
		DataDir:     orDefault(getenv(envDataDir), defaultDataDir),
		TelegramAPI: getenv(envTelegramAPI),
		WarpAPI:     getenv(envWarpAPI),
	}
	if v := getenv(envProxyProtocol); v != "" {
		// 写错时直接报错：悄悄按"关"处理会让登录限速看到的全是代理的地址。
		b, err := strconv.ParseBool(v)
		if err != nil {
			return Config{}, fmt.Errorf("invalid config: $%s=%q: want true or false", envProxyProtocol, v)
		}
		cfg.ProxyProtocol = b
	}

	fs := flag.NewFlagSet("cantabox", flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "Usage:\n  cantabox [flags]                  run the panel\n  cantabox reset-admin [flags]      reset the admin to the default credentials (admin/admin), revoke sessions and tokens, and exit\n  cantabox restore [flags] ARCHIVE  stage a backup; it replaces the data when the panel starts next\n  cantabox version                  print the version and exit\n\nFlags:\n")
		fs.PrintDefaults()
	}
	fs.StringVar(&cfg.Listen, "listen", cfg.Listen, "panel listen address; default: all addresses on the panel port from the settings, 9527 at first ($"+envListen+")")
	fs.StringVar(&cfg.DataDir, "data", cfg.DataDir, "data directory ($"+envDataDir+")")
	fs.BoolVar(&cfg.ProxyProtocol, "proxy-protocol", cfg.ProxyProtocol, "require PROXY protocol on the panel listener ($"+envProxyProtocol+")")
	fs.StringVar(&cfg.PassphraseFile, "passphrase-file", "", "restore: read the backup passphrase from this file (- for stdin)")
	if err := fs.Parse(args); err != nil {
		return Config{}, err // 含 flag.ErrHelp，由调用方决定退出码
	}
	cfg.Args = fs.Args()

	if err := cfg.validate(); err != nil {
		return Config{}, fmt.Errorf("invalid config: %w", err)
	}
	return cfg, nil
}

func (c Config) validate() error {
	if c.Listen != "" {
		_, port, err := net.SplitHostPort(c.Listen)
		if err != nil {
			return fmt.Errorf("listen %q: %w", c.Listen, err)
		}
		if n, err := strconv.Atoi(port); err != nil || n < 0 || n > 65535 {
			return fmt.Errorf("listen %q: invalid port", c.Listen)
		}
	}
	if c.DataDir == "" {
		return errors.New("data directory must not be empty")
	}
	if !loopbackURL(c.TelegramAPI) {
		return fmt.Errorf("$%s must be an http(s) URL on a loopback address (it is only for testing against a local fake Bot API)", envTelegramAPI)
	}
	if !loopbackURL(c.WarpAPI) {
		return fmt.Errorf("$%s must be an http(s) URL on a loopback address (it is only for testing against a local fake WARP registration API)", envWarpAPI)
	}
	return nil
}

// loopbackURL 说明 v 是不是空，或者是回环地址上、不带凭据与查询串的 http(s) 地址：只给本机联调换上假服务用的环境变量都要满足它。
func loopbackURL(v string) bool {
	if v == "" {
		return true
	}
	u, err := url.Parse(v)
	if err != nil {
		return false
	}
	host := u.Hostname()
	ip := net.ParseIP(host)
	return (u.Scheme == "http" || u.Scheme == "https") && u.User == nil && u.RawQuery == "" && (host == "localhost" || ip != nil && ip.IsLoopback())
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
