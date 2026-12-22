// agentgate：自托管的 Agent 终端网关（第一阶段：Web 终端 + tmux 持久会话）。
package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/mail"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/LiQingYu579/agentgate/internal/relay"
	"github.com/LiQingYu579/agentgate/internal/review"
	"github.com/LiQingYu579/agentgate/internal/server"
	"github.com/LiQingYu579/agentgate/internal/store"
	"github.com/LiQingYu579/agentgate/internal/vault"
	"github.com/LiQingYu579/agentgate/web"
)

var version = "dev"

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version", "--version":
			fmt.Println(version)
			return
		case "genkey":
			k, err := vault.GenerateKey()
			if err != nil {
				log.Fatal(err)
			}
			fmt.Println(k)
			return
		case "backup", "verify-backup", "restore", "doctor":
			if err := maintenance(os.Args[1:]); err != nil {
				log.Fatal(err)
			}
			return
		case "handoff":
			if err := handoff(os.Args[2:]); err != nil {
				log.Fatal(err)
			}
			return
		case "serve":
		default:
			fmt.Fprintln(os.Stderr, "用法: agentgate [serve|genkey|version|handoff|backup|verify-backup|restore|doctor]")
			os.Exit(2)
		}
	}
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func run() error {
	addr := env("AG_ADDR", "127.0.0.1:8080")
	dataDir := env("AG_DATA_DIR", "./data")
	publicURL := env("AG_PUBLIC_URL", "http://"+addr)

	keyText := os.Getenv("AG_MASTER_KEY")
	if keyText == "" {
		return errors.New("缺少环境变量 AG_MASTER_KEY。先运行 `agentgate genkey` 生成一个，并妥善保存（丢了就解不开已保存的 SSH 凭据）")
	}
	key, err := vault.ParseKey(keyText)
	if err != nil {
		return err
	}
	v, err := vault.New(key)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return err
	}
	st, err := store.Open(filepath.Join(dataDir, "agentgate.db"))
	if err != nil {
		return fmt.Errorf("打开数据库失败: %w", err)
	}
	defer st.Close()

	idle := 12 * time.Hour
	if s := os.Getenv("AG_IDLE_TIMEOUT"); s != "" {
		d, err := time.ParseDuration(s)
		if err != nil || d < time.Minute {
			return fmt.Errorf("AG_IDLE_TIMEOUT 格式不对（例如 30m、12h），且不能小于 1m: %q", s)
		}
		idle = d
	}

	var reviewer *review.Runner
	var reviewOwner int64
	if repo := os.Getenv("AG_REVIEW_REPO"); repo != "" {
		reviewOwner, err = strconv.ParseInt(os.Getenv("AG_REVIEW_OWNER_ID"), 10, 64)
		if err != nil || reviewOwner <= 0 {
			return errors.New("启用自动评审时需要有效的 AG_REVIEW_OWNER_ID")
		}
		reviewer, err = review.New(repo, env("AG_REVIEW_CODEX", "codex"))
		if err != nil {
			return fmt.Errorf("配置自动评审: %w", err)
		}
	}
	var sender server.LeadAgent
	var relayHost, relayOwner int64
	if socket := os.Getenv("AG_RELAY_TMUX_SOCKET"); socket != "" {
		relayHost, _ = strconv.ParseInt(os.Getenv("AG_RELAY_HOST_ID"), 10, 64)
		relayOwner, _ = strconv.ParseInt(os.Getenv("AG_RELAY_OWNER_ID"), 10, 64)
		if !filepath.IsAbs(socket) || relayHost <= 0 || relayOwner <= 0 {
			return errors.New("配置投递需要本机 tmux 套接字绝对路径、主机 ID 和账号 ID")
		}
		sender = &relay.Local{TmuxSocket: socket}
	}
	var handoffPlan *review.CheckPlan
	var handoffSocket, handoffBinary string
	var handoffKey []byte
	if raw := os.Getenv("AG_HANDOFF_CHECKS"); raw != "" {
		if sender == nil || reviewer == nil || reviewOwner != relayOwner {
			return errors.New("主做自动交付需要在同一账号下启用本地 Codex 投递和自动评审")
		}
		handoffPlan, err = review.ParseCheckPlan(raw)
		if err != nil {
			return err
		}
		handoffSocket, err = filepath.Abs(filepath.Join(dataDir, "handoff.sock"))
		if err != nil {
			return err
		}
		handoffBinary, err = os.Executable()
		if err != nil {
			return err
		}
		keyDerivation := hmac.New(sha256.New, key)
		keyDerivation.Write([]byte("agentgate-handoff-v1"))
		handoffKey = keyDerivation.Sum(nil)
	}
	projects, err := server.ParseProjects(os.Getenv("AG_PROJECTS"), reviewer, handoffPlan)
	if err != nil {
		return err
	}
	srv := server.New(server.Config{
		Projects:      projects,
		Store:         st,
		Vault:         v,
		Static:        web.Dist(),
		SecureCookie:  os.Getenv("AG_SECURE_COOKIE") == "1",
		IdleTimeout:   idle,
		Version:       version,
		Reviewer:      reviewer,
		ReviewOwner:   reviewOwner,
		Relay:         sender,
		RelayOwner:    relayOwner,
		RelayHost:     relayHost,
		HandoffPlan:   handoffPlan,
		HandoffSocket: handoffSocket,
		HandoffBinary: handoffBinary,
		HandoffKey:    handoffKey,
	})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if handoffPlan != nil {
		closeListener, err := srv.ListenHandoffs(ctx)
		if err != nil {
			return fmt.Errorf("启动主做交付: %w", err)
		}
		done := make(chan struct{})
		go func() { defer close(done); srv.RunHandoffs(ctx) }()
		defer func() { stop(); closeListener(); <-done }()
	}
	if reviewer != nil {
		done := make(chan struct{})
		go func() { defer close(done); srv.RunReviews(ctx) }()
		defer func() { stop(); <-done }()
	}
	if sender != nil {
		done := make(chan struct{})
		go func() { defer close(done); srv.RunDeliveries(ctx) }()
		defer func() { stop(); <-done }()
	}
	if subject := pushSubject(publicURL, os.Getenv("AG_WEB_PUSH_CONTACT")); subject != "" {
		if err := srv.ConfigurePush(ctx, subject); err != nil {
			return fmt.Errorf("初始化 Web Push: %w", err)
		}
		go srv.RunPush(ctx)
	}

	if n, err := st.CountUsers(ctx); err != nil {
		return err
	} else if n == 0 {
		tok := srv.NewSetupToken()
		log.Printf("首次启动。用浏览器打开下面的链接创建管理员（链接只在本次运行有效）：\n\n    %s/#/setup?token=%s\n", publicURL, tok)
	}
	go srv.CleanupLoop(ctx)

	hs := &http.Server{
		Addr:              addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	errc := make(chan error, 1)
	go func() {
		log.Printf("agentgate 正在监听 %s", addr)
		errc <- hs.ListenAndServe()
	}()

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	log.Printf("正在停止……（tmux 里的程序不受影响）")
	// 先关常驻会话：浏览器会收到"网关正在重启"，然后自动重连。
	srv.Shutdown()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return hs.Shutdown(shutdownCtx)
}

func pushSubject(publicURL, contact string) string {
	u, err := url.Parse(publicURL)
	if err != nil || u.Hostname() == "" || u.User != nil {
		return ""
	}
	name := u.Hostname()
	loopback := name == "localhost" || net.ParseIP(name).IsLoopback()
	if u.Scheme == "http" && (!loopback || contact == "") {
		return ""
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return ""
	}
	if contact != "" {
		if address, err := mail.ParseAddress(contact); err == nil && address.Address == contact {
			return contact
		}
		return ""
	}
	if loopback {
		return ""
	}
	return "https://" + u.Host
}
