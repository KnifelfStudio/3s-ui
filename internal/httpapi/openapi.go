package httpapi

import (
	_ "embed"
	"net/http"

	"github.com/KnifelfStudio/cantabox/internal/auth"
)

// openAPISpec 是 API 的 OpenAPI 描述，手写、随二进制发布。它就放在 Go 包里（而不是 docs/）：go:embed 只能取包目录下的文件，
// 与其在 docs/ 里再放一份副本，不如只维护这一份。openapi_test.go 核对它与实际注册的路由一致。
//
//go:embed openapi.yaml
var openAPISpec []byte

// handleOpenAPI 提供 OpenAPI 文档。里面没有凭据与部署信息（面板路径用 {panelPath} 变量表示），令牌也可以读。
func (s *server) handleOpenAPI(w http.ResponseWriter, _ *http.Request, _ auth.Principal) {
	w.Header().Set("Content-Type", "application/yaml")
	w.Header().Set("Cache-Control", "no-cache") // 随面板版本变化，要让升级后拿到新的
	_, _ = w.Write(openAPISpec)
}
