package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

type bridge struct {
	publicHost, writable       string
	file                       string
	state                      settings
	tasks                      map[string]*task
	testThreads                map[string]bool
	mu                         sync.Mutex
	ticket, phone, fingerprint string
	deadline                   time.Time
	active                     sync.Map
	sources                    map[string]source
}

func (b *bridge) auth(w http.ResponseWriter, r *http.Request) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	local := r.TLS == nil && r.Host == "127.0.0.1:41818"
	switch r.URL.Path {
	case "/bridge/pair":
		if local && b.phone != "" {
			b.ticket = rand.Text()
			b.deadline = time.Now().Add(2 * time.Minute)
			json.NewEncoder(w).Encode(params{"url": b.phone + "/#pair=" + b.ticket, "fingerprint": b.fingerprint})
			return false
		}
	case "/bridge/connect":
		if !local && time.Now().Before(b.deadline) && r.Header.Get("Authorization") == "Bearer "+b.ticket {
			b.deadline = time.Time{}
			token := rand.Text()
			next := b.state
			next.Subscription = nil
			next.Device = deviceHash(token)
			next.Expires = time.Now().Add(30 * 24 * time.Hour)
			if b.save(next) != nil {
				http.Error(w, "配对保存失败", 500)
				return false
			}
			http.SetCookie(w, &http.Cookie{Name: "__Host-AgentGate", Value: token, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 30 * 86400})
			fmt.Fprint(w, "{}")
			return false
		}
	case "/bridge/revoke":
		if local {
			b.deadline = time.Time{}
			next := b.state
			next.Subscription = nil
			next.Device = ""
			next.Expires = time.Time{}
			if b.save(next) != nil {
				http.Error(w, "撤销失败", 500)
				return false
			}
			fmt.Fprint(w, "{}")
			return false
		}
	default:
		cookie, err := r.Cookie("__Host-AgentGate")
		if local || err == nil && time.Now().Before(b.state.Expires) && deviceHash(cookie.Value) == b.state.Device {
			return true
		}
	}
	http.Error(w, "请在电脑上重新扫码配对", 401)
	return false
}

var uuid = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")

func (b *bridge) api(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" || r.Header.Get("X-Agentgate") != "1" {
		http.Error(w, "拒绝访问", 403)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if !b.auth(w, r) {
		return
	}
	if r.URL.Path == "/bridge/notifications" {
		b.notifications(w, r)
		return
	}
	if r.URL.Path == "/bridge/sources" {
		labels := map[string]string{}
		for k, s := range b.sources {
			labels[k] = s.Label
		}
		json.NewEncoder(w).Encode(labels)
		return
	}
	if r.URL.Path == "/bridge/sync" {
		b.syncState(w, r)
		return
	}
	if r.URL.Path == "/bridge/accounts" {
		b.accounts(w, r)
		return
	}
	if r.URL.Path == "/bridge/detect" {
		b.detect(w, r)
		return
	}
	var q prompt
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 6<<20)).Decode(&q) != nil || b.sources[q.Source].Root == "" {
		http.Error(w, "来源不可用", 400)
		return
	}
	s := b.sources[q.Source]
	if r.URL.Path == "/bridge/models" {
		s.models(w, r)
		return
	}
	origin := s
	if q.ProjectSource != "" && (r.URL.Path == "/bridge/stream" || r.URL.Path == "/bridge/start") {
		origin = b.sources[q.ProjectSource]
		if origin.Root == "" || origin.Pattern != "" && q.ProjectSource != "claude" {
			http.Error(w, "项目来源无效", 400)
			return
		}
	}
	entries, err := origin.list(r.Context())
	if err != nil {
		http.Error(w, "无法读取本地索引", 503)
		return
	}
	if r.URL.Path == "/bridge/list" {
		list := []params{}
		for _, e := range entries {
			item := e.summary()
			item["test"] = b.testThreads[e.ID]
			if s.Pattern == "" || e.session != "" {
				item["directory"] = strings.TrimPrefix(e.Cwd, `\\?\`)
			}
			list = append(list, item)
		}
		json.NewEncoder(w).Encode(list)
		return
	}
	var selected entry
	for _, e := range entries {
		if e.ID == q.ID {
			selected = e
			break
		}
	}
	if selected.ID == "" {
		http.Error(w, "找不到对话", 404)
		return
	}
	if r.URL.Path == "/bridge/images" {
		json.NewEncoder(w).Encode(selected.images(s, q.Before))
		return
	}
	if r.URL.Path == "/bridge/read" {
		v, err := selected.page(s, q.Before)
		if err != nil {
			http.Error(w, "对话读取失败", 502)
			return
		}
		json.NewEncoder(w).Encode(v)
		return
	}
	if r.URL.Path != "/bridge/start" && r.URL.Path != "/bridge/ask" && r.URL.Path != "/bridge/stream" || s.Pattern != "" && q.Source != "claude" {
		http.Error(w, "仅浏览", 403)
		return
	}
	// For new conversations q.ID identifies a folder selection, not the new thread.
	if q.ProjectSource == "" && r.URL.Path != "/bridge/start" {
		key := q.Source + ":" + q.ID
		if _, busy := b.active.LoadOrStore(key, true); busy {
			http.Error(w, "正在回复", 409)
			return
		}
		defer b.active.Delete(key)
	}
	if q.Write && (r.URL.Path != "/bridge/start" || s.Pattern != "" || !b.canWrite(selected.Cwd)) {
		http.Error(w, "电脑未授权修改此文件夹", 403)
		return
	}
	if !b.configure(&q) {
		http.Error(w, "账号或模型不可用，请重新选择", 400)
		return
	}
	s.send(w, r, selected, q, b)
}

func (b *bridge) handler(addr string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		page, err := os.ReadFile("studio/mobile-dist/index.html")
		if err != nil {
			http.Error(w, "请先构建 mobile", 503)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, strings.Replace(string(page), "<body>", `<body data-bridge="windows">`, 1))
	})
	mux.HandleFunc("/bridge/", b.api)
	mux.Handle("/", http.FileServer(http.Dir("studio/mobile-dist")))
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scheme := "http"
		host := addr
		if addr == "127.0.0.1:41819" {
			host = b.publicHost
			scheme = "https"
		} else if r.TLS != nil {
			scheme = "https"
		}
		if host == "" || r.Host != host || (r.Method == "POST" && r.Header.Get("Origin") != scheme+"://"+host) {
			http.Error(w, "拒绝访问", 403)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		mux.ServeHTTP(w, r)
	})
	return handler
}
func (b *bridge) serve(addr string, config *tls.Config) error {
	server := http.Server{Addr: addr, Handler: b.handler(addr), ReadHeaderTimeout: 5 * time.Second, TLSConfig: config}
	if config != nil {
		return server.ListenAndServeTLS("", "")
	}
	return server.ListenAndServe()
}
func main() {
	lan := flag.String("lan", "", "private IPv4 for phone pairing")
	public := flag.String("public", "", "trusted HTTPS origin forwarded to 127.0.0.1:41819")
	writeDir := flag.String("allow-write", "", "one local directory eligible for approved Codex writes")
	flag.Parse()
	dir, err := os.UserHomeDir()
	if err != nil {
		log.Fatal(err)
	}
	b := &bridge{sources: sources(dir), testThreads: map[string]bool{}}
	if err = b.loadState(); err != nil {
		log.Fatal(err)
	}
	for _, id := range strings.Split(os.Getenv("AG_TEST_THREADS"), ",") {
		b.testThreads[id] = true
	}
	if *writeDir != "" {
		path, err := filepath.EvalSymlinks(*writeDir)
		if err != nil || !filepath.IsAbs(path) || filepath.Dir(path) == path || strings.HasPrefix(path, `\\`) {
			log.Fatal("请指定本机项目绝对路径")
		}
		b.writable = path
	}
	if *public != "" {
		u, err := url.Parse(*public)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || *public != "https://"+u.Host || !strings.Contains(u.Hostname(), ".") {
			log.Fatal("请指定固定 HTTPS 域名")
		}
		b.publicHost = u.Host
		b.phone = *public
		go func() { log.Fatal(b.serve("127.0.0.1:41819", nil)) }()
	} else if *lan != "" {
		ip := net.ParseIP(*lan)
		if ip.To4() == nil || !ip.IsPrivate() {
			log.Fatal("需要局域网 IPv4 地址")
		}
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			log.Fatal(err)
		}
		cert := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(90 * 24 * time.Hour), IPAddresses: []net.IP{ip}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
		der, err := x509.CreateCertificate(rand.Reader, cert, cert, key.Public(), key)
		if err != nil {
			log.Fatal(err)
		}
		addr := *lan + ":41809"
		b.phone = "https://" + addr
		identity, err := b.certificate(ip, key, der)
		if err != nil {
			log.Fatal(err)
		}
		der = identity.Certificate[0]
		b.fingerprint = fmt.Sprintf("%X", sha256.Sum256(der))
		config := &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{identity}}
		go func() { log.Fatal(b.serve(addr, config)) }()
	}
	log.Print("http://127.0.0.1:41818")
	log.Fatal(b.serve("127.0.0.1:41818", nil))
}
func (b *bridge) canWrite(dir string) bool {
	if b.writable == "" {
		return false
	}
	resolved, err := filepath.EvalSymlinks(strings.TrimPrefix(dir, `\\?\`))
	return err == nil && strings.EqualFold(resolved, b.writable)
}
