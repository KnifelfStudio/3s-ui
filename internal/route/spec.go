package route

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// FieldKind 是字段在表单里的样子。
type FieldKind string

const (
	KindText      FieldKind = "text"
	KindPassword  FieldKind = "password" // 凭据：令牌读到的是空串（见 httpapi 的 redactOutbound）
	KindNumber    FieldKind = "number"
	KindBool      FieldKind = "bool"
	KindSelect    FieldKind = "select"    // 从 Options 里选一个，留空取第一个
	KindOutbound  FieldKind = "outbound"  // 另一个出站的 tag，可空
	KindOutbounds FieldKind = "outbounds" // 若干个出站的 tag
	KindMember    FieldKind = "member"    // 本出站 members 里的一个
	KindList      FieldKind = "list"      // 若干个文本值（表单里逗号或空白隔开）
	// KindSecret 只写不读：读取时没有值（会话也一样），编辑时留空即保持原值，所以必填只在还没有值时检查（由 Service）。
	KindSecret FieldKind = "secret"
)

// Field 是一种类型的一个参数。ID 是 Options 的 json 键；前端按字段定义渲染表单，规则只在这里写一遍。
type Field struct {
	ID       string    `json:"id"`
	Label    string    `json:"label"`
	Kind     FieldKind `json:"kind"`
	Required bool      `json:"required"`
	Advanced bool      `json:"advanced"` // 收进"高级"选项卡
	Hint     string    `json:"hint,omitempty"`
	Options  []string  `json:"options,omitempty"` // KindSelect 的取值，第一个是缺省
}

// TypeInfo 是一种出站类型的字段定义。
type TypeInfo struct {
	Type   Type    `json:"type"`
	Name   string  `json:"name"`
	Fields []Field `json:"fields"`
}

// Catalog 是表单需要的全部定义：各类型的字段，以及可以被引用、但不在列表里的内置出站。
type Catalog struct {
	Builtin []string   `json:"builtin"`
	Types   []TypeInfo `json:"types"`
}

// Describe 按界面展示的顺序返回所有类型的字段定义。
func Describe() Catalog {
	types := make([]TypeInfo, 0, len(specs))
	for _, t := range Types() {
		types = append(types, TypeInfo{Type: t, Name: specs[t].name, Fields: slices.Clone(specs[t].fields)})
	}
	return Catalog{Builtin: []string{BuiltinDirect}, Types: types}
}

// spec 描述一种出站类型：有哪些字段（只保留这些，其余清掉），以及补默认值与校验。加类型就是加一条，
// sing-box JSON 的生成在 core 的 outboundKinds 里另加一条（有测试盯着两边对齐）。
type spec struct {
	name   string
	fields []Field
	check  func(*Options) error
}

var (
	fieldServer   = Field{ID: "server", Label: "服务器", Kind: KindText, Required: true, Hint: "域名或 IP"}
	fieldPort     = Field{ID: "port", Label: "端口", Kind: KindNumber, Required: true}
	fieldUsername = Field{ID: "username", Label: "用户名", Kind: KindText}
	fieldPassword = Field{ID: "password", Label: "密码", Kind: KindPassword}
	fieldDetour   = Field{ID: "detour", Label: "前置出站", Kind: KindOutbound, Advanced: true, Hint: "链式代理：先经这个出站，再连到上面的服务器"}
	fieldMembers  = Field{ID: "members", Label: "成员", Kind: KindOutbounds, Required: true}
)

// ssMethods 是 Shadowsocks 出站可选的加密方式：2022 系列与 AEAD。不提供 none 与已过时的流加密。
var ssMethods = []string{
	"2022-blake3-aes-128-gcm", "2022-blake3-aes-256-gcm", "2022-blake3-chacha20-poly1305",
	"aes-128-gcm", "aes-256-gcm", "chacha20-ietf-poly1305", "xchacha20-ietf-poly1305",
}

const (
	defaultTestURL   = "https://www.gstatic.com/generate_204"
	defaultInterval  = 180 // 秒，与 sing-box 的缺省 3m 一致
	defaultTolerance = 50  // 毫秒，与 sing-box 的缺省一致
	maxMembers       = 64
)

var specs = map[Type]spec{
	SOCKS: {name: "SOCKS5", fields: []Field{fieldServer, fieldPort, fieldUsername, fieldPassword, fieldDetour}, check: checkProxy},
	HTTP: {name: "HTTP", fields: []Field{fieldServer, fieldPort, fieldUsername, fieldPassword,
		{ID: "tls", Label: "TLS（HTTPS 代理）", Kind: KindBool, Advanced: true, Hint: "证书总是校验"}, fieldDetour}, check: checkProxy},
	Shadowsocks: {name: "Shadowsocks", fields: []Field{fieldServer, fieldPort,
		{ID: "method", Label: "加密方式", Kind: KindSelect, Required: true, Options: ssMethods},
		{ID: "password", Label: "密码", Kind: KindPassword, Required: true, Hint: "2022 系列是 base64 密钥"}, fieldDetour}, check: checkShadowsocks},
	Selector: {name: "手动选择", fields: []Field{fieldMembers,
		{ID: "default", Label: "缺省选中", Kind: KindMember, Hint: "留空即第一个成员"}}, check: checkSelector},
	URLTest: {name: "自动选择（测速）", fields: []Field{fieldMembers,
		{ID: "url", Label: "测速地址", Kind: KindText, Advanced: true, Hint: defaultTestURL},
		{ID: "interval", Label: "测速间隔（秒）", Kind: KindNumber, Advanced: true, Hint: fmt.Sprint(defaultInterval)},
		{ID: "tolerance", Label: "切换容差（毫秒）", Kind: KindNumber, Advanced: true, Hint: fmt.Sprint(defaultTolerance)}}, check: checkURLTest},
	WireGuard: {name: "WireGuard", fields: []Field{
		{ID: "server", Label: "对端地址", Kind: KindText, Required: true, Hint: "WireGuard 服务器的域名或 IP（wg-quick 的 Endpoint）"},
		{ID: "port", Label: "对端端口", Kind: KindNumber, Required: true},
		{ID: "address", Label: "本端地址", Kind: KindList, Required: true, Hint: "带前缀，如 172.16.0.2/32, 2606:4700:110::2/128（wg-quick 的 Address）"},
		{ID: "private_key", Label: "私钥", Kind: KindSecret, Required: true, Hint: "base64（wg-quick 的 PrivateKey）；加密保存，之后只能更换、不能查看"},
		{ID: "peer_public_key", Label: "对端公钥", Kind: KindText, Required: true, Hint: "base64（[Peer] 的 PublicKey）"},
		{ID: "allowed_ips", Label: "允许的地址段", Kind: KindList, Advanced: true, Hint: "缺省 0.0.0.0/0, ::/0，即全部流量"},
		{ID: "mtu", Label: "MTU", Kind: KindNumber, Advanced: true, Hint: fmt.Sprint(defaultMTU)},
		{ID: "reserved", Label: "Reserved", Kind: KindText, Advanced: true, Hint: "Warp 的 client_id：3 个 0-255 的数（如 12,34,56）或它的 base64"}}, check: checkWireGuard},
	Tor: {name: "Tor", fields: []Field{
		{ID: "detour", Label: "前置出站", Kind: KindOutbound, Advanced: true, Hint: "tor 先经这个出站再连入 Tor 网络（本机网络封锁 Tor 时用）"}}, check: checkTor},
	Direct: {name: "直连", fields: []Field{
		{ID: "inet4_bind_address", Label: "IPv4 出口地址", Kind: KindText, Hint: "本机的 IPv4 地址，多 IP 的服务器选出口用"},
		{ID: "inet6_bind_address", Label: "IPv6 出口地址", Kind: KindText, Hint: "本机的 IPv6 地址"},
		{ID: "bind_interface", Label: "出口网卡", Kind: KindText, Advanced: true, Hint: "如 eth0"}}, check: checkDirect},
}

// tagRe 收得很窄：tag 会原样进 sing-box 配置、分组成员与（5.2 的）路由规则，只用小写免得 "HK" 与 "hk" 看着像一个。
var tagRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// reservedTags 不能作出站的 tag：direct 是内置出站；block、dns 是被删除的特殊出站、reject 是路由动作，
// 用它们作 tag 会让规则看起来像内置行为。
var reservedTags = []string{BuiltinDirect, "block", "dns", "reject"}

// validTag 也用于引用（detour、成员）：用户的出站与内置的 direct 都符合它。引用的出站是否真的存在由 Service 在事务里查。
func validTag(t string) bool { return tagRe.MatchString(t) }

// Normalize 补全默认值并校验 o：创建与编辑都走它。它是幂等的。对不适用于所选类型的字段直接清掉而不是报错，
// 前端切换类型后不必逐个字段清理。引用的出站是否存在、有没有环要查库，见 Service。
func Normalize(o *Outbound) error {
	sp, ok := specs[o.Type]
	if !ok {
		return invalid(fmt.Sprintf("unsupported outbound type %q", o.Type))
	}
	if err := normalizeTag(&o.Tag); err != nil {
		return err
	}
	if err := keepFields(&o.Options, sp.fields); err != nil {
		return err
	}
	return sp.check(&o.Options)
}

// normalizeTag 是出站 tag 的规则（Normalize 与要先查 tag 再联网的 RegisterWarp 共用）。
func normalizeTag(t *string) error {
	*t = strings.TrimSpace(*t)
	switch {
	case !validTag(*t):
		return invalid("tag must be 1-32 characters of lowercase letters, digits, - and _, starting with a letter or digit")
	case slices.Contains(reservedTags, *t):
		return invalid(fmt.Sprintf("tag %q is reserved", *t))
	}
	return nil
}

// keepFields 只留下 fields 里列出的参数并检查必填项。借 json 的往返按字段 id 过滤，
// 这样"一种类型有哪些字段"只在 specs（与 DNS 服务器的 dnsSpecs）里写一遍；omitempty 让零值不出现，没出现的必填项就是没填。
func keepFields[T any](o *T, fields []Field) error {
	raw, err := json.Marshal(o)
	if err != nil {
		return fmt.Errorf("encode options: %w", err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return fmt.Errorf("decode options: %w", err)
	}
	kept := map[string]json.RawMessage{}
	for _, f := range fields {
		v, ok := m[f.ID]
		switch {
		case ok:
			kept[f.ID] = v
		case f.Required && f.Kind != KindSelect && f.Kind != KindSecret: // 下拉留空取第一个，由 check 补上；只写的值留空是保持原值
			return invalid(f.ID + " is required")
		}
	}
	if raw, err = json.Marshal(kept); err != nil {
		return fmt.Errorf("encode options: %w", err)
	}
	var zero T
	*o = zero
	if err := json.Unmarshal(raw, o); err != nil {
		return fmt.Errorf("decode options: %w", err)
	}
	return nil
}

// hostRe 是主机名（RFC 1123 的标签），已转成小写。服务器地址会原样写进 sing-box 配置。
var hostRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)*[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// checkServer 规范化服务器地址：IP 取规范写法，主机名转小写。回环与内网地址照样允许：
// 本机的 warp-cli 之类的代理（127.0.0.1:40000）正是链式代理的常见上游，创建与编辑只认登录会话。
func checkServer(o *Options) error {
	h, err := normalizeHost(o.Server)
	if err != nil {
		return err
	}
	o.Server = h
	if o.Port < 1 || o.Port > 65535 {
		return invalid("port must be between 1 and 65535")
	}
	if o.Detour != "" && !validTag(o.Detour) {
		return invalid(fmt.Sprintf("detour %q is not a valid outbound tag", o.Detour))
	}
	return nil
}

// normalizeHost 是出站与 DNS 服务器共用的服务器地址规则：IP 取规范写法（不许 zone），主机名转小写；不带 scheme 与端口。
func normalizeHost(v string) (string, error) {
	h := strings.ToLower(strings.TrimSpace(v))
	if a, err := netip.ParseAddr(h); err == nil {
		if a.Zone() != "" {
			return "", invalid("server must not carry an IPv6 zone")
		}
		return a.String(), nil
	}
	if len(h) > 253 || !hostRe.MatchString(h) {
		return "", invalid("server must be a host name or an IP address, without scheme or port")
	}
	return h, nil
}

// checkSecret 检查用户名、密码这类原样写进配置的值：不许控制字符（多半是粘贴带进来的换行），长度有上限。
func checkSecret(name, v string, max int) error {
	if len(v) > max {
		return invalid(fmt.Sprintf("%s must be at most %d bytes", name, max))
	}
	if strings.ContainsFunc(v, unicode.IsControl) {
		return invalid(name + " must not contain control characters")
	}
	return nil
}

// checkProxy 是 socks 与 http：服务器加可选的用户名密码（SOCKS5 规定各自至多 255 字节）。
func checkProxy(o *Options) error {
	if err := checkServer(o); err != nil {
		return err
	}
	if o.Password != "" && o.Username == "" {
		return invalid("a password needs a username")
	}
	if err := checkSecret("username", o.Username, 255); err != nil {
		return err
	}
	return checkSecret("password", o.Password, 255)
}

func checkShadowsocks(o *Options) error {
	if err := checkServer(o); err != nil {
		return err
	}
	if o.Method == "" {
		o.Method = ssMethods[0]
	}
	if !slices.Contains(ssMethods, o.Method) {
		return invalid(fmt.Sprintf("unsupported shadowsocks method %q", o.Method))
	}
	if err := checkSecret("password", o.Password, 1024); err != nil {
		return err
	}
	keyLen, ok := map[string]int{"2022-blake3-aes-128-gcm": 16, "2022-blake3-aes-256-gcm": 32, "2022-blake3-chacha20-poly1305": 32}[o.Method]
	if !ok {
		return nil
	}
	// 2022 的密码是 base64 编码的定长密钥；多用户服务端要 "服务端密钥:用户密钥"，每一段都一样长。
	// sing-box check 也会拒绝，但这里能说清楚应该是多长。
	for _, part := range strings.Split(o.Password, ":") {
		if k, err := base64.StdEncoding.DecodeString(part); err != nil || len(k) != keyLen {
			return invalid(fmt.Sprintf("%s needs a base64-encoded %d-byte key as the password (e.g. from `sing-box generate rand --base64 %d`)", o.Method, keyLen, keyLen))
		}
	}
	return nil
}

// checkTor 只有前置出站一项：tor 的其余参数用缺省（数据目录由 core 定，见 torOutbound）。
func checkTor(o *Options) error {
	if o.Detour != "" && !validTag(o.Detour) {
		return invalid(fmt.Sprintf("detour %q is not a valid outbound tag", o.Detour))
	}
	return nil
}

var ifaceRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,15}$`) // Linux 的网卡名至多 15 个字符

func checkDirect(o *Options) error {
	if o.BindInterface != "" && !ifaceRe.MatchString(o.BindInterface) {
		return invalid("bind interface must be a network interface name such as eth0")
	}
	for _, b := range []struct {
		name string
		v    *string
		v4   bool
	}{{"inet4_bind_address", &o.Inet4Bind, true}, {"inet6_bind_address", &o.Inet6Bind, false}} {
		if *b.v == "" {
			continue
		}
		a, err := netip.ParseAddr(strings.TrimSpace(*b.v))
		if err != nil || a.Zone() != "" || a.Is4() != b.v4 || a.Is4In6() {
			return invalid(fmt.Sprintf("%s must be an IPv%s address", b.name, map[bool]string{true: "4", false: "6"}[b.v4]))
		}
		*b.v = a.String()
	}
	return nil
}

func checkMembers(o *Options) error {
	if len(o.Members) > maxMembers {
		return invalid(fmt.Sprintf("a group can have at most %d members", maxMembers))
	}
	for i, m := range o.Members {
		if !validTag(m) {
			return invalid(fmt.Sprintf("member %q is not a valid outbound tag", m))
		}
		if slices.Contains(o.Members[:i], m) {
			return invalid(fmt.Sprintf("member %q is listed twice", m))
		}
	}
	return nil
}

func checkSelector(o *Options) error {
	if err := checkMembers(o); err != nil {
		return err
	}
	if o.Default != "" && !slices.Contains(o.Members, o.Default) {
		return invalid(fmt.Sprintf("default %q must be one of the members", o.Default))
	}
	return nil
}

func checkURLTest(o *Options) error {
	if err := checkMembers(o); err != nil {
		return err
	}
	if o.URL == "" {
		o.URL = defaultTestURL
	}
	if u, err := url.Parse(o.URL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || len(o.URL) > 512 {
		return invalid("test url must be an http or https URL")
	}
	if o.Interval == 0 {
		o.Interval = defaultInterval
	}
	if o.Interval < 10 || o.Interval > 86400 {
		return invalid("test interval must be between 10 and 86400 seconds")
	}
	if o.Tolerance == 0 {
		o.Tolerance = defaultTolerance
	}
	if o.Tolerance < 1 || o.Tolerance > 10000 {
		return invalid("tolerance must be between 1 and 10000 milliseconds")
	}
	return nil
}
