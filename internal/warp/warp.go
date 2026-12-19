// Package warp 向 Cloudflare 注册一台 Warp 设备，换回组成 WireGuard 出站的对端参数（实现 route.WarpRegistrar）。
// 它是面板里唯一认识这个接口的地方。
//
// 这个接口没有公开文档，只有 Cloudflare 自己的客户端在用；路径、版本号、请求头与请求体照 wgcf（维护最久的社区实现，
// 2026-09 的 2.3.x）抄来。它并不稳定：版本号随官方客户端变，2025-08 起部分接口返回 500，2026-09 wgcf 因 TLS 指纹
// 变化被 429 拒绝、改用 uTLS 模仿安卓客户端的 ClientHello 才恢复。面板不为此引入 uTLS，只照参考实现用 TLS 1.2 与 HTTP/1.1，
// 所以一键注册是"尽力而为"：失败时把原因分成三类（连不上、被拒、格式变了）交给页面，手动导入 wg-quick 配置是不依赖它的另一条路。
package warp

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/route"
)

// API 是注册接口的官方基址；测试与本机联调（PANEL_WARP_API，只认回环地址）换成假服务。
const API = "https://api.cloudflareclient.com"

const (
	// 与 wgcf 2.3.x 一致：版本号与请求头对应同一个官方安卓客户端版本，Cloudflare 按它们认客户端。
	apiVersion    = "v0a5641"
	userAgent     = "1.1.1.1/6.38.9-5641 (Android 16.0.0)"
	clientVersion = "a-6.38.9-5641"

	defaultTimeout = 20 * time.Second
	maxBody        = 1 << 20 // 注册响应只有几 KB
	defaultPort    = 2408    // Warp 的 WireGuard 端口；响应里的地址常带着 :0
)

// Client 调用注册接口。
type Client struct {
	base    string
	http    *http.Client
	timeout time.Duration
	now     func() time.Time
}

// New 返回请求 base（通常是 API）的客户端，不联网。
func New(base string) *Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	// 参考实现都只用 TLS 1.2 与 HTTP/1.1（官方客户端就是这样，有实现记录接口拒绝 TLS 1.3），照做。
	tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, MaxVersion: tls.VersionTLS12}
	tr.ForceAttemptHTTP2 = false
	tr.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
	return &Client{
		base: strings.TrimSuffix(base, "/"),
		// 不跟随重定向：接口出错时有过重定向循环（wgcf #613），当作被拒并说出来，比悄悄换个地址可靠。
		http:    &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		timeout: defaultTimeout,
		now:     time.Now,
	}
}

// registerRequest 是 wgcf 的 RegisterRequest。tos 是同意服务条款的时间：管理员在页面上勾选同意之后才会发出这个请求。
type registerRequest struct {
	FCMToken     string `json:"fcm_token"`
	InstallID    string `json:"install_id"`
	Key          string `json:"key"`
	Locale       string `json:"locale"`
	Model        string `json:"model"`
	TOS          string `json:"tos"`
	SerialNumber string `json:"serial_number"`
	OSVersion    string `json:"os_version"`
	KeyType      string `json:"key_type"`
	TunnelType   string `json:"tunnel_type"`
}

type regConfig struct {
	ClientID string `json:"client_id"`
	Peers    []struct {
		PublicKey string `json:"public_key"`
		Endpoint  struct {
			Host  string `json:"host"`
			V4    string `json:"v4"`
			V6    string `json:"v6"`
			Ports []int  `json:"ports"`
		} `json:"endpoint"`
	} `json:"peers"`
	Interface struct {
		Addresses struct {
			V4 string `json:"v4"`
			V6 string `json:"v6"`
		} `json:"addresses"`
	} `json:"interface"`
}

// registerResponse 照 wgcf 是设备对象本身；出错时接口用的是 Cloudflare API 通用的 {result, success, errors} 信封，
// 成功的响应哪天也套上信封并不意外，所以两种都认。注册得到的 id 与 token 不留：面板之后不再调用这个接口。
type registerResponse struct {
	Config *regConfig `json:"config"`
	Result *struct {
		Config *regConfig `json:"config"`
	} `json:"result"`
	Errors []struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"errors"`
}

// Register 以 publicKey（base64 的 X25519 公钥）注册一台设备。私钥不经过这里。
func (c *Client) Register(ctx context.Context, publicKey string) (route.WarpRegistration, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	body, err := json.Marshal(registerRequest{
		Key: publicKey, Locale: "en_US", Model: "PC", TOS: c.now().UTC().Format("2006-01-02T15:04:05.000Z07:00"),
		OSVersion: "16.0.0", KeyType: "curve25519", TunnelType: "wireguard",
	})
	if err != nil {
		return route.WarpRegistration{}, fmt.Errorf("encode the WARP registration: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/"+apiVersion+"/reg", bytes.NewReader(body))
	if err != nil {
		return route.WarpRegistration{}, fmt.Errorf("build the WARP registration request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json; charset=UTF-8")
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("CF-Client-Version", clientVersion)
	resp, err := c.http.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // 不带 "Post <地址>:" 的前缀，页面上读起来更直接
		}
		return route.WarpRegistration{}, fail(route.WarpUnreachable, "cannot reach the WARP registration API: %v", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return route.WarpRegistration{}, fail(route.WarpUnreachable, "reading the WARP registration response: %v", err)
	}
	var r registerResponse
	jsonErr := json.Unmarshal(raw, &r)
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		msg := resp.Status
		for i, e := range r.Errors {
			if i == 2 {
				break
			}
			msg += fmt.Sprintf("; %s (code %d)", clip(e.Message, 200), e.Code)
		}
		return route.WarpRegistration{}, fail(route.WarpRejected, "the WARP registration API refused the request: %s", msg)
	}
	if len(raw) > maxBody {
		return route.WarpRegistration{}, fail(route.WarpBadResponse, "the WARP registration response is larger than %d bytes", maxBody)
	}
	if jsonErr != nil {
		return route.WarpRegistration{}, fail(route.WarpBadResponse, "the WARP registration response is not the expected JSON: %v", jsonErr)
	}
	cfg := r.Config
	if r.Result != nil && r.Result.Config != nil {
		cfg = r.Result.Config
	}
	if cfg == nil {
		return route.WarpRegistration{}, fail(route.WarpBadResponse, "the WARP registration response has no config")
	}
	return toRegistration(*cfg)
}

// toRegistration 取出出站要的参数。值本身（密钥、地址的写法）由 route.Normalize 再校验一遍，不合格同样算格式变了。
func toRegistration(cfg regConfig) (route.WarpRegistration, error) {
	if len(cfg.Peers) == 0 || cfg.Peers[0].PublicKey == "" {
		return route.WarpRegistration{}, fail(route.WarpBadResponse, "the WARP registration response has no peer")
	}
	peer := cfg.Peers[0]
	host, port, ok := endpoint(peer.Endpoint.Host, peer.Endpoint.V4, peer.Endpoint.V6)
	if !ok {
		return route.WarpRegistration{}, fail(route.WarpBadResponse, "the WARP registration response has no peer endpoint")
	}
	if port == 0 {
		port = defaultPort
		if len(peer.Endpoint.Ports) > 0 && peer.Endpoint.Ports[0] > 0 {
			port = peer.Endpoint.Ports[0]
		}
	}
	reg := route.WarpRegistration{Server: host, Port: port, PeerPublicKey: peer.PublicKey}
	for _, a := range []struct{ addr, bits string }{{cfg.Interface.Addresses.V4, "/32"}, {cfg.Interface.Addresses.V6, "/128"}} {
		if a.addr == "" {
			continue
		}
		if !strings.Contains(a.addr, "/") {
			a.addr += a.bits
		}
		reg.Address = append(reg.Address, a.addr)
	}
	if len(reg.Address) == 0 {
		return route.WarpRegistration{}, fail(route.WarpBadResponse, "the WARP registration response has no interface address")
	}
	// client_id 解出来不是 3 个字节就不写 reserved：没有它大多数地区照样能连，不值得因此整个失败。
	if b, err := base64.StdEncoding.DecodeString(cfg.ClientID); err == nil && len(b) == 3 {
		reg.Reserved = fmt.Sprintf("%d,%d,%d", b[0], b[1], b[2])
	}
	return reg, nil
}

// endpoint 按 wgcf 的顺序取对端地址：host（域名，如 engage.cloudflareclient.com:2408）优先，其次 v4、v6。
// 端口缺失或是 0（v4/v6 常写成 "162.159.192.1:0"）时返回 0，由调用方补上。
func endpoint(candidates ...string) (string, int, bool) {
	for _, c := range candidates {
		if c == "" {
			continue
		}
		h, p, err := net.SplitHostPort(c)
		if err != nil {
			return strings.Trim(c, "[]"), 0, true
		}
		n, _ := strconv.Atoi(p)
		return h, n, true
	}
	return "", 0, false
}

func fail(kind route.WarpFailure, format string, args ...any) error {
	return &route.WarpError{Kind: kind, Msg: fmt.Sprintf(format, args...)}
}

// clip 截短对方给的文字：它会显示在页面上。
func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
