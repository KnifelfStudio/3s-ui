// Package agent 是诊断助手的 AI 对话：AI 设置、OpenAI 兼容的客户端、只读工具与调用循环。
// 发给模型的一切都从这里出去：工具结果按允许清单逐字段构造，日志与错误原文先打码。
// 数据经 Panel 接口取得（由 app 装配）；这个包不修改面板的任何配置。
package agent

import "net/netip"

// Private 是打码要认得的东西：哪些要换掉（用户名），哪些不换（管理员自己的域名与本机地址）。
type Private struct {
	Users map[int64]string // 用户 id → 名称
	Hosts []string         // 管理员自己的域名（面板基础域名、节点地址、证书域名），可以是 *.x
	Local []netip.Addr     // 本机地址
}
