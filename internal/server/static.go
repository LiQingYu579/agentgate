package server

import (
	"errors"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// staticHandler 提供前端页面。前端是单页应用，路由在 URL 的 # 后面，
// 所以除了真实存在的文件，其余路径都返回 index.html。
func (s *Server) staticHandler() http.Handler {
	if s.cfg.Static == nil {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "前端未打包：请先运行 make web", http.StatusNotFound)
		})
	}
	files := http.FileServerFS(s.cfg.Static)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if p != "" {
			if info, err := fs.Stat(s.cfg.Static, p); err == nil && !info.IsDir() {
				if strings.HasPrefix(p, "assets/") {
					// Vite 生成的文件名带内容哈希，内容变了名字就变，可以长期缓存。
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				if p == "manifest.webmanifest" {
					w.Header().Set("Content-Type", "application/manifest+json")
					w.Header().Set("Cache-Control", "no-cache")
				}
				if p == "sw.js" {
					w.Header().Set("Cache-Control", "no-cache")
				}
				files.ServeHTTP(w, r)
				return
			}
		}
		b, err := fs.ReadFile(s.cfg.Static, "index.html")
		if errors.Is(err, fs.ErrNotExist) {
			http.Error(w, "前端未打包：请先运行 make web", http.StatusNotFound)
			return
		}
		if err != nil {
			http.Error(w, "读取页面失败", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(b)
	})
}
