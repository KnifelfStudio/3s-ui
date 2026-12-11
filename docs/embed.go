// Package docs 内嵌使用指南：诊断助手把整份放进系统提示词，模型据此说明去哪里配置什么。
package docs

import _ "embed"

//go:embed guide.md
var Guide string
