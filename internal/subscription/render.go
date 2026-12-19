package subscription

import (
	"fmt"

	"github.com/KnifelfStudio/cantabox/internal/rules"
	"github.com/KnifelfStudio/cantabox/internal/share"
)

// Renderer 把一个用户的订阅渲染成一种客户端的格式。每种格式一个实现，都在本包里（renderers 表）。
// 节点已经选好（只有启用的入站），渲染器只管格式。
type Renderer interface {
	// Unsupported 说明这种格式为什么没法表示节点 n，能表示时返回空串。Service 在渲染前先用它滤掉并记日志，
	// 所以 Render 拿到的节点都是支持的：一个客户端不认的协议只让它自己缺席，不会让整份订阅失败。
	Unsupported(n share.Node) string
	Render(p Profile) ([]byte, error)
	ContentType() string
	// RuleSetFormat 是这种客户端读的规则集文件格式：Service 据此判断分流表里的规则集有没有可给的文件。
	// 为空表示这种格式不带分流（v2ray）。
	RuleSetFormat() rules.Format
}

// Profile 是渲染一份订阅的输入，与客户端格式无关，由 Service 填好。分流表在 Table 里：带分流的格式都照它渲染。
type Profile struct {
	Nodes []share.Node // 顺序同绑定（按入站 id），节点地址已填好
	// RuleSets 是分流表引用的、已缓存了这种格式的 Loyalsoldier 规则集 → 下载地址（面板经订阅地址提供的缓存，见 Service.RuleSet）；
	// 地址为空表示文件有、但没设置面板对外地址给不出地址。不在其中的规则集（还没下载到）一律省略，
	// 对应的分流规则也随之不写：Loyalsoldier 的规则集没有客户端内置的同名数据可以退回。没有节点时渲染器不用它。
	RuleSets map[rules.Set]string
	// Custom 是管理员写的自定义规则（rules.ParseCustom），排在分流表之前；渲染器表示不了的类型略过。没有节点时渲染器不用它。
	Custom []rules.Entry
	// Table 是管理员管理的分流表（启用的行，最后一条是兜底 MATCH），自上而下第一条命中的生效；Service 总会填好。没有节点时渲染器不用它。
	Table []rules.Entry
}

// format 是订阅的输出格式。
type format string

const (
	formatSingBox format = "sing-box"
	formatClash   format = "clash"
	formatV2Ray   format = "v2ray"
)

// renderers 一种格式一条。只做 sing-box（2.2）、Clash Meta（2.3）与只有节点链接的 v2ray 三种；选哪种见 pickFormat（detect.go）。
var renderers = map[format]Renderer{
	formatSingBox: singBox{},
	formatClash:   clash{},
	formatV2Ray:   v2ray{},
}

// uniqueTags 给每个节点一个在配置里不重复的名字，客户端界面上显示的就是它。入站名称本身不重复，
// 但可能和配置里固定的名字（策略组、直连）撞上，撞上的加序号。各格式的节点名都有这条约束，所以放在这里。
func uniqueTags(nodes []share.Node, reserved ...string) []string {
	taken := make(map[string]bool, len(nodes)+len(reserved))
	for _, r := range reserved {
		taken[r] = true
	}
	tags := make([]string, len(nodes))
	for i, n := range nodes {
		tag := n.Inbound.Name
		for k := 2; taken[tag]; k++ {
			tag = fmt.Sprintf("%s (%d)", n.Inbound.Name, k)
		}
		taken[tag] = true
		tags[i] = tag
	}
	return tags
}
