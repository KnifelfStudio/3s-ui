package subscription

import (
	"encoding/json"

	"github.com/KnifelfStudio/cantabox/internal/share"
)

// ProbeTag 是连通测试配置里节点出站的 tag。
const ProbeTag = "node"

// ProbeConfig 是只含节点 n 这一个出站的客户端配置，给连通测试（`sing-box tools fetch`）用：
// 出站与订阅同一套生成，测的就是客户端拿到的东西。
func ProbeConfig(n share.Node) ([]byte, error) {
	// 端口跳跃的转发规则在 nft 的 prerouting，本机发出的包不经过它，只能测监听端口。
	n.Inbound.Options.PortRange = ""
	o, err := singBoxOutbound(n, ProbeTag)
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{
		"log":       map[string]any{"level": "error"},
		"dns":       map[string]any{"servers": []any{map[string]any{"type": "local", "tag": "local"}}},
		"outbounds": []any{o},
		"route":     map[string]any{"default_domain_resolver": "local"},
	})
}
