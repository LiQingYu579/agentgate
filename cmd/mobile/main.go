// Mobile serves the Studio preview alongside an existing AgentGate gateway.
package main

import (
	"flag"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"time"
)

func main() {
	addr := flag.String("listen", "127.0.0.1:8081", "preview address")
	flag.Parse()
	gateway, _ := url.Parse("http://127.0.0.1:8080")
	proxy := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(gateway)
		r.Out.Host = r.In.Host
	}}
	mux := http.NewServeMux()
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
