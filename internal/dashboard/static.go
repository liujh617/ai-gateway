package dashboard

import (
	"embed"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"

	"github.com/go-chi/chi/v5"
)

// webFS 嵌入前端构建产物（index.html 与 assets/）。
//
//go:embed web
var webFS embed.FS

// staticHandler 返回 /dashboard 静态页面服务。
// 构建产物是单页应用，未命中的子路径回落到 index.html。
//
// 这里直接读 embed 文件并写出，不使用 http.FileServer：
// FileServer 会把以 /index.html 结尾的请求 301 重定向到 ./，与入口页处理形成循环。
func (a *API) staticHandler() http.HandlerFunc {
	sub, err := fs.Sub(webFS, "web")
	if err != nil {
		panic("dashboard: embedded web assets missing: " + err.Error())
	}
	return func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(chi.URLParam(r, "*"), "/")
		if name == "" {
			// /dashboard/ 与 /dashboard 均返回入口页。
			name = "index.html"
		}
		data, err := fs.ReadFile(sub, name)
		if err != nil {
			// SPA fallback：未知子路径回落到入口页。
			name = "index.html"
			data, err = fs.ReadFile(sub, name)
			if err != nil {
				http.NotFound(w, r)
				return
			}
		}
		w.Header().Set("Content-Type", contentTypeFor(name))
		w.Header().Set("Cache-Control", cacheControlFor(name))
		_, _ = w.Write(data)
	}
}

// contentTypeFor 返回静态资源 mime 类型。
// dashboard Router 的全局中间件会把 Content-Type 预设为 application/json，这里必须覆盖。
func contentTypeFor(name string) string {
	if strings.HasSuffix(name, ".html") {
		return "text/html; charset=utf-8"
	}
	if ctype := mime.TypeByExtension(path.Ext(name)); ctype != "" {
		return ctype
	}
	return "application/octet-stream"
}

// cacheControlFor 对带内容哈希的 assets 使用长缓存，入口页保持不缓存。
func cacheControlFor(name string) string {
	if strings.HasPrefix(name, "assets/") {
		return "public, max-age=31536000, immutable"
	}
	return "no-cache"
}
