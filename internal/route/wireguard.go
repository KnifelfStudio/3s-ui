package route

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"unicode"
)

const (
	// defaultMTU 与 wgcf 生成的 Warp 配置一致：IPv6 要求的最小 MTU，经 Warp 这类多一层封装的隧道也不容易分片。
	defaultMTU     = 1280
	maxWGAddresses = 8
	maxAllowedIPs  = 64
)

// defaultAllowedIPs 是"全部流量都经这个对端"：出站只承载路由交给它的连接，按地址段再筛一遍没有意义。
var defaultAllowedIPs = []string{"0.0.0.0/0", "::/0"}

// checkWireGuard 是 WireGuard 出站的校验。私钥可以为空（编辑时保持原值，由 Service 处理）；填了就规范化并算出公钥，
// 公钥不是可填的字段（keepFields 把它清掉了），总是由私钥算出，所以 Normalize 仍是幂等的。
func checkWireGuard(o *Options) error {
	if err := checkServer(o); err != nil {
		return err
	}
	if o.PrivateKey != "" {
		key, err := parseKey("private_key", o.PrivateKey)
		if err != nil {
			return err
		}
		priv, err := ecdh.X25519().NewPrivateKey(key)
		if err != nil {
			return invalid("private_key must be a base64-encoded 32-byte WireGuard key")
		}
		o.PrivateKey = base64.StdEncoding.EncodeToString(key)
		o.PublicKey = base64.StdEncoding.EncodeToString(priv.PublicKey().Bytes())
	}
	peer, err := parseKey("peer_public_key", o.PeerPublicKey)
	if err != nil {
		return err
	}
	o.PeerPublicKey = base64.StdEncoding.EncodeToString(peer)

	if len(o.Address) == 0 || len(o.Address) > maxWGAddresses {
		return invalid(fmt.Sprintf("address needs 1 to %d local addresses", maxWGAddresses))
	}
	for i, a := range o.Address {
		p, err := parsePrefix(a, true)
		if err != nil {
			return invalid(fmt.Sprintf("address %q must be an IP address with a prefix length, such as 172.16.0.2/32", a))
		}
		o.Address[i] = p.String()
	}
	if len(o.AllowedIPs) == 0 {
		o.AllowedIPs = append([]string(nil), defaultAllowedIPs...)
	}
	if len(o.AllowedIPs) > maxAllowedIPs {
		return invalid(fmt.Sprintf("allowed_ips can have at most %d entries", maxAllowedIPs))
	}
	for i, a := range o.AllowedIPs {
		p, err := parsePrefix(a, false)
		if err != nil {
			return invalid(fmt.Sprintf("allowed_ips entry %q must be a network such as 0.0.0.0/0", a))
		}
		o.AllowedIPs[i] = p.Masked().String()
	}
	if o.MTU == 0 {
		o.MTU = defaultMTU
	}
	if o.MTU < 576 || o.MTU > 9000 {
		return invalid("mtu must be between 576 and 9000")
	}
	if o.Reserved != "" {
		b, err := ParseReserved(o.Reserved)
		if err != nil {
			return err
		}
		o.Reserved = fmt.Sprintf("%d,%d,%d", b[0], b[1], b[2])
	}
	return nil
}

// parseKey 解出一把 base64 的 WireGuard 密钥。错误里只有字段名，没有值：私钥绝不进错误与日志。
func parseKey(name, v string) ([]byte, error) {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(v))
	if err != nil || len(b) != 32 {
		return nil, invalid(name + " must be a base64-encoded 32-byte WireGuard key (as printed by `wg genkey` / `wg pubkey`)")
	}
	return b, nil
}

// parsePrefix 解析一个地址段。bare 为真时也收不带前缀的地址（本端地址常被写成单个 IP），当作单个主机。
func parsePrefix(v string, bare bool) (netip.Prefix, error) {
	v = strings.TrimSpace(v)
	if strings.Contains(v, "%") { // IPv6 zone：ParseAddr 收下 "fe80::1%eth0/64"，PrefixFrom 又悄悄丢掉 zone
		return netip.Prefix{}, errors.New("zone")
	}
	p, err := netip.ParsePrefix(v)
	if err != nil && bare {
		a, aerr := netip.ParseAddr(v)
		if aerr != nil {
			return netip.Prefix{}, err
		}
		p = netip.PrefixFrom(a, a.BitLen())
		err = nil
	}
	if err != nil || p.Addr().Is4In6() {
		return netip.Prefix{}, errors.New("not a prefix")
	}
	return p, nil
}

// ParseReserved 解出 WireGuard 的 reserved 三个字节（Cloudflare 用它区分客户端）。认两种写法：
// 三个 0-255 的十进制数（逗号或空白隔开，可带方括号），或 Warp 的 client_id（3 个字节的 base64，各种生成工具里常见）。
func ParseReserved(v string) ([]int, error) {
	t := strings.Trim(strings.TrimSpace(v), "[]")
	if b, err := base64.StdEncoding.DecodeString(t); err == nil && len(b) == 3 {
		return []int{int(b[0]), int(b[1]), int(b[2])}, nil
	}
	parts := strings.FieldsFunc(t, func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
	if len(parts) != 3 {
		return nil, invalid("reserved must be three numbers from 0 to 255 (such as 12,34,56) or a base64 client_id")
	}
	out := make([]int, 3)
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || n > 255 {
			return nil, invalid("reserved must be three numbers from 0 to 255 (such as 12,34,56) or a base64 client_id")
		}
		out[i] = n
	}
	return out, nil
}

// keyAAD 把 WireGuard 私钥的密文绑在这个用途上：别处（DNS 凭据、备份口令）的密文挪到这里打不开，反之亦然。
var keyAAD = []byte("route.wireguard.private_key")

// Opener 解密面板存进库里的凭据，由 *secret.Box 实现（与 DNS 凭据、备份口令同一把主密钥）。
type Opener interface {
	Open(sealed, aad []byte) ([]byte, error)
}

// Sealer 加密凭据，由 *secret.Box 实现。
type Sealer interface {
	Opener
	Seal(plaintext, aad []byte) ([]byte, error)
}

// OpenPrivateKey 解密 o 的 WireGuard 私钥。只给 core.Builder 写配置用：私钥只在那一刻、以明文出现在 sing-box 的配置里。
func OpenPrivateKey(op Opener, o Outbound) (string, error) {
	if op == nil {
		return "", errors.New("no secret key to decrypt it with")
	}
	if o.SealedKey == "" {
		return "", errors.New("the private key is not set")
	}
	raw, err := base64.StdEncoding.DecodeString(o.SealedKey)
	if err != nil {
		return "", fmt.Errorf("decode the sealed private key: %w", err)
	}
	plain, err := op.Open(raw, keyAAD)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// sealKey 把 WireGuard 私钥换成密文：新填的加密存放（公钥已由 Normalize 算出），留空沿用 old 的（old 也是 WireGuard 时）。
// 其他类型没有私钥。从这里之后明文不再出现在 Outbound 里：库里只有密文，API 响应只有公钥。
func (s *Service) sealKey(o *Outbound, old *Outbound) error {
	o.SealedKey = ""
	if o.Type != WireGuard {
		return nil
	}
	if o.Options.PrivateKey == "" {
		if old == nil || old.Type != WireGuard || old.SealedKey == "" {
			return invalid("private_key is required")
		}
		o.SealedKey, o.Options.PublicKey = old.SealedKey, old.Options.PublicKey
		return nil
	}
	sealed, err := s.cfg.Secrets.Seal([]byte(o.Options.PrivateKey), keyAAD)
	if err != nil {
		return fmt.Errorf("seal the private key: %w", err)
	}
	o.SealedKey, o.Options.PrivateKey = base64.StdEncoding.EncodeToString(sealed), ""
	return nil
}

// WarpRegistration 是 Cloudflare 给一台新设备分配的 WireGuard 参数。没有私钥：私钥在本机生成，从不离开。
type WarpRegistration struct {
	Server        string
	Port          int
	Address       []string // 带前缀
	PeerPublicKey string
	Reserved      string // 可以为空
}

// WarpRegistrar 向 Cloudflare 注册一台 Warp 设备，由 internal/warp 实现（测试换成假的）。失败返回 *WarpError。
type WarpRegistrar interface {
	Register(ctx context.Context, publicKey string) (WarpRegistration, error)
}

// RegisterWarp 在 Cloudflare 注册一台 Warp 设备，并以 tag 建一个 WireGuard 出站。密钥对在这里生成，只有公钥发出去。
// acceptTerms 是管理员显式同意 Cloudflare 的服务条款（注册请求里带着同意的时间），面板不替他同意。
// 能在联网之前查的（条款、tag 的格式与重复）先查：不要为一个注定建不成的出站去注册设备。注册在事务之外：
// 不为一次网络请求占着数据库的写锁。
func (s *Service) RegisterWarp(ctx context.Context, tag string, acceptTerms bool) (Outbound, error) {
	if s.cfg.Warp == nil {
		return Outbound{}, errors.New("route: WARP registration is not available")
	}
	if !acceptTerms {
		return Outbound{}, invalid("accept Cloudflare's WARP terms of service first")
	}
	if err := normalizeTag(&tag); err != nil {
		return Outbound{}, err
	}
	all, err := s.cfg.Store.List(ctx)
	if err != nil {
		return Outbound{}, fmt.Errorf("list outbounds: %w", err)
	}
	if err := check(Outbound{Tag: tag}, all); err != nil {
		return Outbound{}, err
	}
	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return Outbound{}, fmt.Errorf("generate a WireGuard key: %w", err)
	}
	reg, err := s.cfg.Warp.Register(ctx, base64.StdEncoding.EncodeToString(priv.PublicKey().Bytes()))
	if err != nil {
		return Outbound{}, err
	}
	o := Outbound{Tag: tag, Type: WireGuard, Options: Options{
		Server: reg.Server, Port: reg.Port, Address: reg.Address, PeerPublicKey: reg.PeerPublicKey, Reserved: reg.Reserved,
		PrivateKey: base64.StdEncoding.EncodeToString(priv.Bytes()),
	}}
	// 注册接口未公开、随时可能改：它给的值过不了校验，是"格式变了"，不是管理员填错了。
	probe := o
	if err := Normalize(&probe); err != nil {
		return Outbound{}, &WarpError{Kind: WarpBadResponse, Msg: "the WARP registration API returned an unusable configuration: " + err.Error()}
	}
	return s.Create(ctx, o)
}
