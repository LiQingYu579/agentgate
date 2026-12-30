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
	proxy := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(gateway) }}
	mux := http.NewServeMux()
	for _, route := range []string{"GET /api/status", "POST /api/login", "POST /api/logout", "GET /api/tasks", "GET /api/tasks/{id}/chat", "POST /api/tasks/{id}/chat", "POST /api/tasks/{id}/chat/read", "GET /api/attention"} {
		mux.Handle(route, proxy)
	}
	mux.HandleFunc("/api/", http.NotFound)
	mux.Handle("/", http.FileServer(http.Dir("studio/mobile-dist")))
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'")
		if r.Host != *addr || (r.Method == "POST" && (r.Header.Get("Origin") != "http://"+*addr || r.Header.Get("X-Agentgate") != "1")) {
			http.Error(w, "禁止跨站访问", 403)
			return
		}
		mux.ServeHTTP(w, r)
	})
	server := http.Server{Handler: handler, Addr: *addr, ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(server.ListenAndServe())
}
