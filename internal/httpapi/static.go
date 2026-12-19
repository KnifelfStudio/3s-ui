package httpapi

import (
	"bytes"
	"html"
	"io/fs"
	"net/http"
	"path"
	"slices"
	"strings"
)

// spa 提供前端静态文件，并对前端路由（无扩展名的未知路径）回退到 index.html。
// 它挂在面板路径前缀之后（前缀已被剥掉），base 是 "/<面板路径>/"，会被注入到 index.html 里。
func spa(static fs.FS, base string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return
		}

		// 显式拒绝 ".." 段：fs.FS 本身逃不出根，但回退到 index.html 的路径不经过 ServeFileFS，
		// 不能指望它替我们拒绝。
		if slices.Contains(strings.FieldsFunc(r.URL.Path, func(c rune) bool { return c == '/' || c == '\\' }), "..") {
			http.Error(w, "invalid URL path", http.StatusBadRequest)
			return
		}

		// Clean 先在根下归一化，../ 无法逃出 static。
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		// index.html 必须走注入逻辑，不能被当作普通文件原样送出。
		if name != "index.html" {
			if info, err := fs.Stat(static, name); err == nil && !info.IsDir() {
				http.ServeFileFS(w, r, static, name)
				return
			}
			// 缺失的资源文件（如 /assets/x.js）要如实 404，回退成 HTML 会让浏览器报出难懂的 MIME 错误。
			if path.Ext(name) != "" {
				http.NotFound(w, r)
				return
			}
		}
		serveIndex(w, r, static, base)
	})
}

// serveIndex 送出注入了 <base href> 的 index.html。
//
// 面板路径可变（缺省 cantabox，可在设置里改），前端构建产物用相对路径引用资源（Vite base: './'），
// 而 history 模式下 /<路径>/inbounds/3 这样的深层地址会让相对路径解析错位。
// <base href="/<路径>/"> 让所有相对 URL 都以面板根为基准；前端的路由基路径和 API 地址
// 也由 document.baseURI 推出，因此同一份构建产物可以挂在任意前缀下。
func serveIndex(w http.ResponseWriter, r *http.Request, static fs.FS, base string) {
	page, err := fs.ReadFile(static, "index.html")
	if err != nil {
		http.Error(w, "frontend not built: run `make build`", http.StatusServiceUnavailable)
		return
	}
	page, ok := injectHead(page, baseHref(base))
	if !ok {
		// 找不到注入点就别送一个必然在深层路由下坏掉的页面。
		http.Error(w, "index.html has no <head> to inject <base> into", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// 页面内容随面板路径而变，且引用带哈希的资源名：不缓存才能在升级后拿到新的入口。
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(page)
	}
}

// baseHref 是指向 base 的 <base> 元素。
func baseHref(base string) string { return `<base href="` + html.EscapeString(base) + `">` }

// injectHead 把 snippet 插到页面的 <head> 之后；页面里没有 <head> 时返回 false。
func injectHead(page []byte, snippet string) ([]byte, bool) {
	const head = "<head>"
	if !bytes.Contains(page, []byte(head)) {
		return nil, false
	}
	return bytes.Replace(page, []byte(head), []byte(head+snippet), 1), true
}
