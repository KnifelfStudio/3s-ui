package cert

import (
	"slices"
	"strings"
	"unicode"

	"github.com/libdns/libdns"
)

// DNS-01 提供商用注册表组织：每家一个文件（如 dns_cloudflare.go），在 init 里调 registerDNSProvider 声明自己，
// 新增一家只需要加一个文件。注册表只在启动时由 init 写入，之后只读；Service 经 Config.DNSProviders 注入，测试可以换成假的。

// DNSProvider 是 DNS-01 需要的 libdns 能力：加与删 TXT 记录。
type DNSProvider interface {
	libdns.RecordAppender
	libdns.RecordDeleter
}

// DNSField 描述提供商的一项凭据，前端据此渲染表单。
type DNSField struct {
	ID       string
	Label    string
	Secret   bool // 密码框；任何字段的值都不会经 API 返回，Secret 只影响输入框的形式
	Required bool
}

// DNSProviderSpec 是一家 DNS 提供商的声明。
type DNSProviderSpec struct {
	ID     string
	Name   string
	Fields []DNSField
	// New 用（已通过 merge 校验的）凭据建出 libdns 提供商，不联网；凭据对不对要到签发时才知道。
	New func(creds map[string]string) (DNSProvider, error)
}

var dnsRegistry []DNSProviderSpec

// registerDNSProvider 供各提供商文件的 init 调用。声明写错是编程错误，直接 panic，让测试与启动立刻暴露。
func registerDNSProvider(s DNSProviderSpec) {
	if s.ID == "" || s.Name == "" || s.New == nil || len(s.Fields) == 0 {
		panic("cert: incomplete DNS provider spec " + s.ID)
	}
	for _, f := range s.Fields {
		if f.ID == "" || f.Label == "" {
			panic("cert: DNS provider " + s.ID + " has an incomplete field")
		}
	}
	if slices.ContainsFunc(dnsRegistry, func(o DNSProviderSpec) bool { return o.ID == s.ID }) {
		panic("cert: duplicate DNS provider " + s.ID)
	}
	dnsRegistry = append(dnsRegistry, s)
	slices.SortFunc(dnsRegistry, func(a, b DNSProviderSpec) int { return strings.Compare(a.ID, b.ID) }) // init 顺序取决于文件名，展示顺序不该
}

// DNSProviders 返回已注册的全部提供商，按 id 排序。
func DNSProviders() []DNSProviderSpec { return slices.Clone(dnsRegistry) }

const maxCredentialLen = 512

// merge 把用户提交的 in 合并进已保存的 old，返回完整凭据。空字符串表示"保持原值"（表单不必每次重输 Token），
// 非空才是更换；合并后每个必填项都得有值。错误信息里不含凭据的值。
func (s DNSProviderSpec) merge(old, in map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(s.Fields))
	for _, f := range s.Fields {
		out[f.ID] = old[f.ID]
	}
	for id, v := range in {
		if !slices.ContainsFunc(s.Fields, func(f DNSField) bool { return f.ID == id }) {
			return nil, invalid("unknown field %q for %s", id, s.Name)
		}
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		// 凭据会进 HTTP 头：空白与控制字符不可能是合法的 Token，多半是粘贴时带进来的换行。
		if len(v) > maxCredentialLen || strings.ContainsFunc(v, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
			return nil, invalid("%s must be at most %d characters without spaces or line breaks", id, maxCredentialLen)
		}
		out[id] = v
	}
	for _, f := range s.Fields {
		if f.Required && out[f.ID] == "" {
			return nil, invalid("%s is required", f.ID)
		}
	}
	return out, nil
}

// complete 报告 creds 是否填全了必填项。
func (s DNSProviderSpec) complete(creds map[string]string) bool {
	for _, f := range s.Fields {
		if f.Required && creds[f.ID] == "" {
			return false
		}
	}
	return true
}
