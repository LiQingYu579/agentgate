package main

import (
	"context"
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
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

type bridge struct {
	mu                                sync.Mutex
	ticket, token, phone, fingerprint string
	deadline, expiry                  time.Time
	active                            sync.Map
	homes                             map[string]string
}

func (b *bridge) auth(w http.ResponseWriter, r *http.Request) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	local := r.TLS == nil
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
			b.token = rand.Text()
			b.expiry = time.Now().Add(8 * time.Hour)
			json.NewEncoder(w).Encode(params{"token": b.token})
			return false
		}
	case "/bridge/revoke":
		if local {
			b.deadline = time.Time{}
			b.expiry = time.Time{}
			fmt.Fprint(w, "{}")
			return false
		}
	default:
		if local || (time.Now().Before(b.expiry) && r.Header.Get("Authorization") == "Bearer "+b.token) {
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
	var q struct{ Source, ID, Revision, Text string }
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&q) != nil || b.homes[q.Source] == "" {
		http.Error(w, "来源不可用", 400)
		return
	}
	home := b.homes[q.Source]
	if _, err := os.Stat(filepath.Join(home, "sessions")); err != nil {
		http.Error(w, "找不到此来源的会话目录", 404)
		return
	}
	writing := r.URL.Path == "/bridge/ask"
	if writing {
		if _, busy := b.active.LoadOrStore(q.ID, true); busy {
			http.Error(w, "正在回复", 409)
			return
		}
		defer b.active.Delete(q.ID)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	c, err := connect(ctx, home)
	if err != nil {
		http.Error(w, "无法连接本机 Codex", 502)
		return
	}
	defer c.close()
	var page struct {
		Data       []thread
		NextCursor string
	}
	input := params{"limit": 100, "sourceKinds": []string{"vscode", "cli", "exec"}, "sortKey": "updated_at"}
	list := []params{}
	found := false
	for {
		if err = c.call("thread/list", input, &page); err != nil {
			http.Error(w, "无法读取对话列表", 502)
			return
		}
		for _, t := range page.Data {
			list = append(list, t.summary())
			if t.ID == q.ID {
				found = true
			}
		}
		if found || page.NextCursor == "" {
			break
		}
		input["cursor"] = page.NextCursor
		page.NextCursor = ""
	}
	if r.URL.Path == "/bridge/list" {
		json.NewEncoder(w).Encode(list)
		return
	}
	if !found || !uuid.MatchString(q.ID) {
		http.Error(w, "找不到对话", 404)
		return
	}
	t, err := c.read(q.ID)
	if err != nil {
		http.Error(w, "对话读取失败", 502)
		return
	}
	if writing {
		if strings.TrimSpace(q.Text) == "" || q.Revision == "" || t.view()["revision"] != q.Revision {
			http.Error(w, "对话已更新或未结束，请刷新后查看", 409)
			return
		}
		if c.ask(t, q.Text) != nil {
			http.Error(w, "未确认回复，请先刷新对话", 502)
			return
		}
		t, err = c.read(q.ID)
		if err != nil {
			http.Error(w, "请刷新查看最新消息", 502)
			return
		}
	}
	json.NewEncoder(w).Encode(t.view())
}

func (b *bridge) serve(addr string, config *tls.Config) error {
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
		if r.TLS != nil {
			scheme = "https"
		}
		if r.Host != addr || (r.Method == "POST" && r.Header.Get("Origin") != scheme+"://"+addr) {
			http.Error(w, "拒绝访问", 403)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		mux.ServeHTTP(w, r)
	})
	server := http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 5 * time.Second, TLSConfig: config}
	if config != nil {
		return server.ListenAndServeTLS("", "")
	}
	return server.ListenAndServe()
}
func main() {
	lan := flag.String("lan", "", "private IPv4 for phone pairing")
	flag.Parse()
	dir, err := os.UserHomeDir()
	if err != nil {
		log.Fatal(err)
	}
	b := &bridge{homes: map[string]string{"desktop": filepath.Join(dir, ".codex"), "cursor": filepath.Join(dir, ".codex-cursor-official")}}
	if *lan != "" {
		ip := net.ParseIP(*lan)
		if ip.To4() == nil || !ip.IsPrivate() {
			log.Fatal("需要局域网 IPv4 地址")
		}
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			log.Fatal(err)
		}
		cert := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(24 * time.Hour), IPAddresses: []net.IP{ip}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
		der, err := x509.CreateCertificate(rand.Reader, cert, cert, key.Public(), key)
		if err != nil {
			log.Fatal(err)
		}
		addr := *lan + ":41809"
		b.phone = "https://" + addr
		b.fingerprint = fmt.Sprintf("%X", sha256.Sum256(der))
		config := &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
		go func() { log.Fatal(b.serve(addr, config)) }()
	}
	log.Print("http://127.0.0.1:41818")
	log.Fatal(b.serve("127.0.0.1:41818", nil))
}
