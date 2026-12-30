// Package server 是 HTTP 层：路由、登录、主机管理，以及把浏览器的
// WebSocket 接到 SSH 终端上。
package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/LiQingYu579/agentgate/internal/auth"
	"github.com/LiQingYu579/agentgate/internal/relay"
	"github.com/LiQingYu579/agentgate/internal/review"
	"github.com/LiQingYu579/agentgate/internal/store"
	"github.com/LiQingYu579/agentgate/internal/term"
	"github.com/LiQingYu579/agentgate/internal/vault"
)

const (
	cookieName  = "ag_session"
	sessionLife = 30 * 24 * time.Hour
	// csrfHeader：所有会修改数据的请求都必须带这个头。浏览器不允许别的网站
	// 跨域给请求加自定义头（除非我们开 CORS，而我们不开），所以恶意网页
	// 没法冒充用户发请求。配合 SameSite=Strict 的 Cookie，是两道防线。
	csrfHeader = "X-Agentgate"
)

// LeadAgent keeps session identity and delivery receipts in the same adapter.
type LeadAgent interface {
	Launch(context.Context, string, string, string, string, string, string) (string, error)
	Activate(context.Context, string, string) error
	Resolve(context.Context, string, string) (relay.Target, error)
	ResolveBound(context.Context, string, string, string) (relay.Target, error)
	ResolveChat(context.Context, string, string, string) (relay.Target, error)
	Chat(context.Context, relay.Target, string, bool) (relay.ChatPage, error)
	Inspect(context.Context, string, string, int64, int64, string) relay.LeadStatus
	Deliver(context.Context, relay.Target, string, string, func() bool) (string, string, string)
	FindReceipt(context.Context, relay.Target, string) (string, error)
}

type Config struct {
	Store *store.Store
	Vault *vault.Vault
	// Static 是打包进二进制的前端文件（web/dist 目录的内容）。
	Static fs.FS
	// SecureCookie 为 true 时 Cookie 只走 HTTPS。放在 HTTPS 反向代理后面时打开。
	SecureCookie bool
	// IdleTimeout：常驻会话没有任何浏览器查看超过这么久，网关就断开 SSH（tmux 照常运行）。
	// 0 表示用默认值 12 小时。
	IdleTimeout   time.Duration
	Logger        *log.Logger
	Version       string
	Reviewer      *review.Runner
	ReviewOwner   int64
	Relay         LeadAgent
	RelayOwner    int64
	RelayHost     int64
	Projects      []Project
	HandoffPlan   *review.CheckPlan
	HandoffSocket string
	HandoffBinary string
	HandoffKey    []byte
}

type Server struct {
	cfg     Config
	store   *store.Store
	vault   *vault.Vault
	limiter *auth.Limiter
	log     *log.Logger
	terms   *term.Manager
	push    *pushService

	mergeKey   [32]byte
	setupMu    sync.Mutex
	worktreeMu sync.Mutex
	launchMu   sync.Mutex
	setupToken string // 首次启动时的一次性令牌；创建管理员后清空
}

func New(cfg Config) *Server {
	lg := cfg.Logger
	if lg == nil {
		lg = log.Default()
	}
	idle := cfg.IdleTimeout
	if idle <= 0 {
		idle = 12 * time.Hour
	}
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		panic(err)
	}
	return &Server{
		mergeKey: key,
		cfg:      cfg,
		store:    cfg.Store,
		vault:    cfg.Vault,
		limiter:  auth.NewLimiter(5, 15*time.Minute), // 15 分钟内最多失败 5 次
		log:      lg,
		terms:    term.NewManager(idle),
	}
}

// Shutdown 在网关停止前调用：关闭所有常驻会话，通知浏览器稍后重连。
func (s *Server) Shutdown() { s.terms.Shutdown() }

// NewSetupToken 生成首次启动用的一次性令牌，只打印在服务器日志里。
// 这样只有能看到服务器日志的人（也就是你）才能创建第一个管理员。
func (s *Server) NewSetupToken() string {
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	s.setupToken = randomToken(24)
	return s.setupToken
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	// Go 1.22+ 的路由支持 "方法 路径/{参数}" 写法，不需要第三方路由库。
	mux.HandleFunc("GET /api/status", s.handleStatus)
	mux.HandleFunc("POST /api/setup", s.handleSetup)
	mux.HandleFunc("POST /api/login", s.handleLogin)
	mux.HandleFunc("POST /api/logout", s.handleLogout)

	mux.HandleFunc("GET /api/hosts", s.requireUser(s.handleListHosts))
	mux.HandleFunc("GET /api/attention", s.requireUser(s.handleAttention))
	mux.HandleFunc("GET /api/tasks", s.requireUser(s.handleListTasks))
	mux.HandleFunc("POST /api/tasks", s.requireUser(s.handleCreateTask))
	mux.HandleFunc("GET /api/hosts/{id}/lead-options", s.requireUser(s.handleLeadOptions))
	mux.HandleFunc("POST /api/hosts/{id}/launch", s.requireUser(s.handleLaunch))
	mux.HandleFunc("GET /api/tasks/{id}", s.requireUser(s.handleGetTask))
	mux.HandleFunc("GET /api/tasks/{id}/submissions/{submission}/diff", s.requireUser(s.handleSubmissionDiff))
	mux.HandleFunc("POST /api/tasks/{id}/review-items/{item}", s.requireUser(s.handleReviewItemDecision))
	mux.HandleFunc("POST /api/tasks/{id}/events", s.requireUser(s.handleTaskEvent))
	mux.HandleFunc("POST /api/tasks/{id}/stop-rework", s.requireUser(s.handleStopRework))
	mux.HandleFunc("POST /api/tasks/{id}/dispatch", s.requireUser(s.handleTaskDispatch))
	mux.HandleFunc("GET /api/tasks/{id}/lead-status", s.requireUser(s.handleLeadStatus))
	mux.HandleFunc("GET /api/tasks/{id}/chat", s.requireUser(s.handleChat))
	mux.HandleFunc("POST /api/tasks/{id}/chat", s.requireUser(s.handleChat))
	mux.HandleFunc("POST /api/tasks/{id}/chat/read", s.requireUser(s.handleChat))
	mux.HandleFunc("POST /api/tasks/{id}/feedback-delivery", s.requireUser(s.handleFeedbackDelivery))
	mux.HandleFunc("POST /api/tasks/{id}/archive", s.requireUser(s.handleArchive))
	mux.HandleFunc("POST /api/tasks/{id}/cleanup", s.requireUser(s.handleCleanup))
	mux.HandleFunc("POST /api/tasks/{id}/merge", s.requireUser(s.handleMerge))
	mux.HandleFunc("POST /api/tasks/{id}/merge-preview", s.requireUser(s.handleMergePreview))
	mux.HandleFunc("POST /api/tasks/{id}/worktree", s.requireUser(s.handlePrepareWorktree))
	mux.HandleFunc("GET /api/push/config", s.requireUser(s.handlePushConfig))
	mux.HandleFunc("PUT /api/push/device", s.requireUser(s.handlePushDevice))
	mux.HandleFunc("POST /api/push/device", s.requireUser(s.handlePushDevice))
	mux.HandleFunc("DELETE /api/push/device", s.requireUser(s.handlePushDevice))
	mux.HandleFunc("POST /api/hosts", s.requireUser(s.handleCreateHost))
	mux.HandleFunc("DELETE /api/hosts/{id}", s.requireUser(s.handleDeleteHost))
	mux.HandleFunc("DELETE /api/hosts/{id}/hostkey", s.requireUser(s.handleResetHostKey))
	mux.HandleFunc("GET /api/hosts/{id}/sessions", s.requireUser(s.handleListSessions))
	mux.HandleFunc("GET /api/hosts/{id}/terminal", s.requireUser(s.handleTerminal))

	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, http.StatusNotFound, "没有这个接口")
	})
	mux.Handle("/", s.staticHandler())
	return securityHeaders(csrfCheck(mux))
}

// ---------- 中间件 ----------

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy",
			"default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self' ws: wss:; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

func csrfCheck(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") && r.Method != http.MethodGet && r.Header.Get(csrfHeader) != "1" {
			writeErr(w, http.StatusForbidden, "缺少请求头 "+csrfHeader)
			return
		}
		next.ServeHTTP(w, r)
	})
}

type userHandler func(w http.ResponseWriter, r *http.Request, u *store.User)

// requireUser 从 Cookie 找出当前用户；找不到就返回 401。
func (s *Server) requireUser(h userHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u := s.currentUser(r)
		if u == nil {
			writeErr(w, http.StatusUnauthorized, "请先登录")
			return
		}
		h(w, r, u)
	}
}

func (s *Server) currentUser(r *http.Request) *store.User {
	c, err := r.Cookie(cookieName)
	if err != nil || c.Value == "" {
		return nil
	}
	u, err := s.store.UserBySession(r.Context(), hashToken(c.Value), time.Now())
	if err != nil {
		return nil
	}
	return u
}

// ---------- 登录相关 ----------

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	n, err := s.store.CountUsers(r.Context())
	if err != nil {
		s.internalError(w, err)
		return
	}
	resp := map[string]any{"setup_needed": n == 0, "version": s.cfg.Version}
	if u := s.currentUser(r); u != nil {
		resp["user"] = u
	}
	writeJSON(w, http.StatusOK, resp)
}

type credentials struct {
	Token    string `json:"token"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// validUsername：字母、数字、_ - .，1 到 32 个字符。
func validUsername(s string) bool {
	if len(s) < 1 || len(s) > 32 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.') {
			return false
		}
	}
	return true
}

func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	var c credentials
	if !readJSON(w, r, &c) {
		return
	}
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	n, err := s.store.CountUsers(r.Context())
	if err != nil {
		s.internalError(w, err)
		return
	}
	if n > 0 || s.setupToken == "" {
		writeErr(w, http.StatusConflict, "已经初始化过了，请直接登录")
		return
	}
	if subtle.ConstantTimeCompare([]byte(c.Token), []byte(s.setupToken)) != 1 {
		writeErr(w, http.StatusForbidden, "初始化令牌不对，请使用服务器日志里打印的链接")
		return
	}
	if !validUsername(c.Username) {
		writeErr(w, http.StatusBadRequest, "用户名只能包含字母、数字、_ - .，最长 32 个字符")
		return
	}
	if len([]rune(c.Password)) < 10 || len(c.Password) > 256 {
		writeErr(w, http.StatusBadRequest, "密码至少 10 个字符")
		return
	}
	hash, err := auth.HashPassword(c.Password)
	if err != nil {
		s.internalError(w, err)
		return
	}
	uid, err := s.store.CreateUser(r.Context(), c.Username, hash)
	if err != nil {
		s.internalError(w, err)
		return
	}
	s.setupToken = ""
	s.log.Printf("已创建管理员 %q", c.Username)
	if err := s.startLoginSession(w, r, uid); err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": store.User{ID: uid, Username: c.Username}})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if !s.limiter.Allow(ip) {
		writeErr(w, http.StatusTooManyRequests, "失败次数太多，请 15 分钟后再试")
		return
	}
	var c credentials
	if !readJSON(w, r, &c) {
		return
	}
	u, err := s.store.UserByName(r.Context(), c.Username)
	ok := false
	switch {
	case err == nil:
		ok = auth.CheckPassword(c.Password, u.PasswordHash)
	case errors.Is(err, store.ErrNotFound):
		auth.CheckDummy(c.Password) // 用户不存在也花同样的时间
	default:
		s.internalError(w, err)
		return
	}
	if !ok {
		s.limiter.Fail(ip)
		s.log.Printf("登录失败：用户 %q，来源 %s", c.Username, ip)
		writeErr(w, http.StatusUnauthorized, "用户名或密码不对")
		return
	}
	s.limiter.Reset(ip)
	if err := s.startLoginSession(w, r, u.ID); err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": u})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(cookieName); err == nil {
		_ = s.store.DeleteLoginSession(r.Context(), hashToken(c.Value))
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: s.secure(r)})
	writeJSON(w, http.StatusOK, map[string]any{})
}

// startLoginSession 生成随机 token 放进 Cookie，数据库里只存它的哈希。
func (s *Server) startLoginSession(w http.ResponseWriter, r *http.Request, uid int64) error {
	tok := randomToken(32)
	if err := s.store.CreateLoginSession(r.Context(), hashToken(tok), uid, time.Now().Add(sessionLife)); err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    tok,
		Path:     "/",
		MaxAge:   int(sessionLife.Seconds()),
		HttpOnly: true,                    // 页面里的 JS 读不到，XSS 偷不走
		SameSite: http.SameSiteStrictMode, // 别的网站发起的请求不带这个 Cookie
		Secure:   s.secure(r),
	})
	return nil
}

func (s *Server) secure(r *http.Request) bool { return s.cfg.SecureCookie || r.TLS != nil }

// CleanupLoop 定期删除过期的登录会话。
func (s *Server) CleanupLoop(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		_ = s.store.DeleteExpiredSessions(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// ---------- 工具函数 ----------

func randomToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err) // 系统随机数都坏了，没法安全地继续
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashToken(tok string) []byte {
	sum := sha256.Sum256([]byte(tok))
	return sum[:]
}

// clientIP 取连接的对端 IP。第一阶段不信任 X-Forwarded-For（可以被伪造）；
// 将来放到反向代理后面时，再加"可信代理"配置。
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式不对")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

// internalError 把真实错误只写进服务器日志，返回给浏览器的是固定文字，
// 避免把内部细节（路径、SQL 等）暴露出去。
func (s *Server) internalError(w http.ResponseWriter, err error) {
	s.log.Printf("内部错误: %v", err)
	writeErr(w, http.StatusInternalServerError, "服务器内部错误")
}
