// Package web 内嵌前端构建产物（web/dist）。
package web

import (
	"embed"
	"io/fs"
)

// all: 前缀让没有构建前端时（dist 里只有 .gitkeep）也能通过编译，go vet / go test 不依赖 Node。
//
//go:embed all:dist
var dist embed.FS

// FS 返回以 dist 为根的文件系统。
func FS() fs.FS {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err) // 仅在 "dist" 不是合法路径时出错，属于编程错误
	}
	return sub
}
