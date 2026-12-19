package user

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"regexp"
	"strings"

	"github.com/KnifelfStudio/cantabox/internal/inbound"
)

// credentialKind 说明一种协议的用户用什么登录。byPassword 表示服务端靠密码认出是谁（Trojan、Hysteria2、AnyTLS）：
// 同一入站里两个用户的密码相同就分不清了，手填的凭据因此要查重；有 UUID 的协议靠 UUID 认人，Naive 靠用户名。
type credentialKind struct{ uuid, password, byPassword bool }

var credentialKinds = map[inbound.Protocol]credentialKind{
	inbound.VLESS:     {uuid: true},
	inbound.VMess:     {uuid: true},
	inbound.Trojan:    {password: true, byPassword: true},
	inbound.Hysteria2: {password: true, byPassword: true},
	inbound.TUIC:      {uuid: true, password: true},
	inbound.AnyTLS:    {password: true, byPassword: true},
	// Naive 的用户名由 core 用用户的 sing-box 名称填，这里只需要密码。
	inbound.Naive: {password: true},
	// Snell 多用户模式下 sing-box 靠 userkey 认出是谁（psk 是全体共用的服务端密钥，在入站上），所以 userkey 同样要查重。
	// 凭据里存成 Password：规则与密码一样（字符集、长度、随机生成），不为它另开一个字段。
	inbound.Snell: {password: true, byPassword: true},
}

// NewCredential 为 p 协议的入站生成一份新的随机凭据，只填该协议用到的字段。
func NewCredential(p inbound.Protocol) (Credential, error) {
	kind, ok := credentialKinds[p]
	if !ok {
		return Credential{}, fmt.Errorf("no credential rule for protocol %q", p)
	}
	var c Credential
	var err error
	if kind.uuid {
		if c.UUID, err = newUUID(); err != nil {
			return Credential{}, err
		}
	}
	if kind.password {
		if c.Password, err = newPassword(); err != nil {
			return Credential{}, err
		}
	}
	return c, nil
}

// newUUID 生成 RFC 4122 的 version 4 UUID。自己写这几行，不为它把 google/uuid 从间接依赖提升成直接依赖。
func newUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("random uuid: %w", err)
	}
	b[6] = b[6]&0x0f | 0x40 // version 4
	b[8] = b[8]&0x3f | 0x80 // variant 10
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

// newPassword 返回 16 个随机字节的 URL-safe base64（22 个字符）。它会出现在分享链接的用户信息里，
// 所以不能含需要转义的字符。
func newPassword() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("random password: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

// NewSubToken 生成订阅令牌：24 个随机字节（192 位，无法枚举），32 个 URL-safe 字符，可以原样放进 URL 路径。
// 创建用户时由 Service 调用，重置时由 subscription 调用：令牌的形状只在这里定义。
func NewSubToken() (string, error) {
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("random subscription token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

// 手填的密码要原样进分享链接、各种 YAML/JSON，所以字符集收在 URL 的"非保留字符"里（自动生成的也在其中）；
// 下限与备份口令一致。
var passwordRe = regexp.MustCompile(`^[A-Za-z0-9._~-]{8,64}$`)

const passwordRule = "password must be 8-64 characters from A-Z, a-z, 0-9, '.', '_', '~' and '-'"

var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// normalizeUUID 校验手填的 UUID 并转成小写的规范写法。
func normalizeUUID(s string) (string, bool) {
	if !uuidRe.MatchString(s) {
		return "", false
	}
	return strings.ToLower(s), true
}
