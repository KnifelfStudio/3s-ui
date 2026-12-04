package cert

import "github.com/libdns/cloudflare"

func init() {
	registerDNSProvider(DNSProviderSpec{
		ID:   "cloudflare",
		Name: "Cloudflare",
		// 只用一个 Token（libdns/cloudflare 的"单 Token"方式）：权限是目标区域的 Zone:DNS:Edit 与 Zone:Zone:Read。
		// 它的 ZoneToken（双 Token 方式，把区域查询与 DNS 编辑拆开）用不着，不暴露。
		Fields: []DNSField{{ID: "api_token", Label: "API Token", Secret: true, Required: true}},
		New: func(c map[string]string) (DNSProvider, error) {
			return &cloudflare.Provider{APIToken: c["api_token"]}, nil
		},
	})
}
