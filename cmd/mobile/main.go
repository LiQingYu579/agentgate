// Mobile serves the Studio preview alongside an existing AgentGate gateway.
package main

import (
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"github.com/LiQingYu579/agentgate/internal/studiochat"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"strconv"
	"time"
)

func main() {
	addr := flag.String("listen", "127.0.0.1:8081", "preview address")
	projects := map[string]string{}
	flag.Func("project", "allowed local project directory", func(path string) error {
		dir, err := filepath.Abs(path)
		if err == nil {
			projects[fmt.Sprintf("%x", sha256.Sum256([]byte(dir)))] = dir
		}
		return err
	})
	flag.Parse()
	gateway, _ := url.Parse("http://127.0.0.1:8080")
	proxy := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(gateway)
		r.Out.Host = r.In.Host
	}}
	mux := http.NewServeMux()
	mux.Handle("GET /api/hosts/{id}/sessions", proxy)
	mux.HandleFunc("POST /api/hosts/{id}/ask", func(w http.ResponseWriter, r *http.Request) {
		host, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || host < 1 {
			http.Error(w, "主机无效", 400)
			return
		}
		req, err := http.NewRequestWithContext(r.Context(), "GET", fmt.Sprintf("%s/api/hosts/%d/lead-options", gateway, host), nil)
		if err != nil {
			http.Error(w, "网关配置无效", 500)
			return
		}
		req.Header.Set("Cookie", r.Header.Get("Cookie"))
		client := http.Client{Timeout: 25 * time.Second}
		resp, err := client.Do(req)
		if err != nil {
			http.Error(w, "网关不可用", 502)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			http.Error(w, "请重新登录或检查主机授权", resp.StatusCode)
			return
		}
		var options struct {
			Projects []struct{ ID string }
			Models   []struct{ Model string }
		}
		if json.NewDecoder(resp.Body).Decode(&options) != nil {
			http.Error(w, "项目读取失败", 502)
			return
		}
		var dir, model string
		for _, p := range options.Projects {
			if p.ID == r.URL.Query().Get("project") {
				dir = projects[p.ID]
			}
		}
		for _, m := range options.Models {
			if m.Model == r.URL.Query().Get("model") {
				model = m.Model
			}
		}
		if dir == "" || model == "" {
			http.Error(w, "项目或模型不可用", 403)
			return
		}
		studiochat.Answer(w, r, dir, model, nil)
	})
	for _, route := range []string{
		"GET /api/status", "POST /api/login", "POST /api/logout", "GET /api/attention",
		"GET /api/hosts", "GET /api/hosts/{id}/lead-options", "POST /api/hosts/{id}/launch",
		"GET /api/hosts/{id}/terminal", "GET /api/tasks", "GET /api/tasks/{id}",
		"GET /api/tasks/{id}/chat", "POST /api/tasks/{id}/chat", "POST /api/tasks/{id}/chat/read",
		"GET /api/tasks/{id}/lead-status", "GET /api/tasks/{id}/submissions/{submission}/diff",
		"POST /api/tasks/{id}/review-items/{item}",
	} {
		mux.Handle(route, proxy)
	}
	for _, action := range []string{"dispatch", "events", "stop-rework", "feedback-delivery", "archive", "cleanup", "merge", "merge-preview", "worktree"} {
		mux.Handle("POST /api/tasks/{id}/"+action, proxy)
	}
	mux.HandleFunc("/api/", http.NotFound)
	mux.Handle("/", http.FileServer(http.Dir("studio/mobile-dist")))
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self' ws://"+*addr+"; frame-ancestors 'none'")
		if r.Host != *addr || (r.Method == "POST" && (r.Header.Get("Origin") != "http://"+*addr || r.Header.Get("X-Agentgate") != "1")) {
			http.Error(w, "禁止跨站访问", 403)
			return
		}
		mux.ServeHTTP(w, r)
	})
	server := http.Server{Handler: handler, Addr: *addr, ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(server.ListenAndServe())
}
