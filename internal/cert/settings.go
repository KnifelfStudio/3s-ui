package cert

import (
	"net/mail"
	"strings"
)

// CA 是可选的证书颁发机构。
type CA string

const (
	CALetsEncrypt CA = "letsencrypt"
	CAZeroSSL     CA = "zerossl"
)

// CAInfo 描述一个可选的 CA，给设置页展示用。
type CAInfo struct {
	ID       CA
	Name     string
	TermsURL string // 服务条款（用户要显式同意）
}

// CAs 返回全部可选的 CA，顺序即展示顺序。
func CAs() []CAInfo {
	return []CAInfo{
		{CALetsEncrypt, "Let's Encrypt", "https://letsencrypt.org/repository/"},
		{CAZeroSSL, "ZeroSSL", "https://zerossl.com/legal/tos/"},
	}
}

func (c CA) valid() bool {
	for _, i := range CAs() {
		if i.ID == c {
			return true
		}
	}
	return false
}

// SettingKey 是 settings 表里存 ACME 设置（Settings 的 JSON）的键。
const SettingKey = "cert.acme"

// DefaultHTTPPort 是 HTTP-01 验证默认监听的端口：ACME 服务器只会访问域名的 80 端口，所以缺省直接用 80
// （挑战期间 certmagic 临时监听；systemd 与 Docker 部署已给面板绑定低端口的权限）。
// 前面有端口转发时改成转发的目标端口。
const DefaultHTTPPort = 80

// Settings 是证书申请的 ACME 设置，在 settings 表里存成一个 JSON（整体读写，保存是原子的）。
type Settings struct {
	// Email 是 ACME 账号邮箱，CA 用它发到期提醒。
	Email string `json:"email"`
	// CA 缺省是 Let's Encrypt。
	CA CA `json:"ca"`
	// Agreed 表示用户已阅读并同意所选 CA 的服务条款。必须由用户显式勾选，面板不替他同意。
	Agreed bool `json:"agreed"`
	// HTTPPort 是 HTTP-01 验证的监听端口（见 DefaultHTTPPort）。
	HTTPPort int `json:"http_port"`
}

// DefaultSettings 是还没保存过设置时的取值。
func DefaultSettings() Settings {
	return Settings{CA: CALetsEncrypt, HTTPPort: DefaultHTTPPort}
}

// Normalize 清理空白并校验。邮箱可以暂时留空（表单先存一半），要不要齐全由 Ready 在申请时检查。
func (s *Settings) Normalize() error {
	s.Email = strings.TrimSpace(s.Email)
	if s.Email != "" {
		// 只接受裸地址：带显示名（"A <a@b.c>"）的写法 CA 不认。
		if a, err := mail.ParseAddress(s.Email); err != nil || a.Address != s.Email {
			return invalid("email must be a plain address like admin@example.com")
		}
	}
	if s.CA == "" {
		s.CA = DefaultSettings().CA
	}
	if !s.CA.valid() {
		return invalid("unknown CA %q", s.CA)
	}
	if s.HTTPPort == 0 {
		s.HTTPPort = DefaultHTTPPort
	}
	if s.HTTPPort < 1 || s.HTTPPort > 65535 {
		return invalid("HTTP-01 port must be between 1 and 65535")
	}
	return nil
}

// Ready 在设置不足以申请证书时返回 ErrACMENotConfigured：没有邮箱，或没有同意服务条款。
func (s Settings) Ready() error {
	if s.Email == "" || !s.Agreed {
		return ErrACMENotConfigured
	}
	return nil
}
