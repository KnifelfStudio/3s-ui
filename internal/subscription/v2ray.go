package subscription

import (
	"encoding/base64"
	"strings"

	"github.com/KnifelfStudio/cantabox/internal/inbound"
	"github.com/KnifelfStudio/cantabox/internal/rules"
	"github.com/KnifelfStudio/cantabox/internal/share"
)

// v2ray 是 v2rayN 一系的通用订阅：每个节点一行分享链接（与面板里分享的同一条，share.Build），整体 base64。
// 只有节点，没有分流、DNS 与策略组，给认得分享链接、自己管路由的客户端（v2rayN/v2rayNG、NekoBox、Shadowrocket…）。
type v2ray struct{}

func (v2ray) ContentType() string { return "text/plain; charset=utf-8" }

// RuleSetFormat 为空：这种格式不带分流，用不到规则集。
func (v2ray) RuleSetFormat() rules.Format { return "" }

// Unsupported 跳过 Snell：它的链接是面板自定的格式（见 share.snellLink），没有客户端认得，放进来只会是一行导入失败。
func (v2ray) Unsupported(n share.Node) string {
	if n.Inbound.Protocol == inbound.Snell {
		return "snell has no standard share link"
	}
	return ""
}

func (v2ray) Render(p Profile) ([]byte, error) {
	links := make([]string, len(p.Nodes))
	for i, n := range p.Nodes {
		l, err := share.Build(n)
		if err != nil {
			return nil, err
		}
		links[i] = l
	}
	return []byte(base64.StdEncoding.EncodeToString([]byte(strings.Join(links, "\n")))), nil
}
