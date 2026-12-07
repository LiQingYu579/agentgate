package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/LiQingYu579/agentgate/internal/store"
	"github.com/LiQingYu579/agentgate/internal/vault"
)

type testEnv struct {
	srv   *Server
	ts    *httptest.Server
	c     *http.Client
	store *store.Store
}

func newEnv(t *testing.T) *testEnv {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ks, _ := vault.GenerateKey()
	k, _ := vault.ParseKey(ks)
	v, _ := vault.New(k)
	static := fstest.MapFS{
		"index.html":           {Data: []byte("<html>app</html>")},
		"manifest.webmanifest": {Data: []byte(`{"name":"AgentGate"}`)},
	}
	srv := New(Config{Store: st, Vault: v, Static: static, Logger: log.New(io.Discard, "", 0)})
	t.Cleanup(srv.Shutdown)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	jar, _ := cookiejar.New(nil)
	return &testEnv{srv: srv, ts: ts, c: &http.Client{Jar: jar}, store: st}
}

func (e *testEnv) do(t *testing.T, method, path string, body any, csrf bool) (int, map[string]any) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, e.ts.URL+path, rd)
	req.Header.Set("Content-Type", "application/json")
	if csrf {
		req.Header.Set(csrfHeader, "1")
	}
	resp, err := e.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out
}

func TestSetupLoginFlow(t *testing.T) {
	e := newEnv(t)
	code, st := e.do(t, "GET", "/api/status", nil, false)
	if code != 200 || st["setup_needed"] != true {
		t.Fatalf("新系统应该需要初始化: %d %v", code, st)
	}
	tok := e.srv.NewSetupToken()

	if code, _ := e.do(t, "POST", "/api/setup", map[string]string{"token": tok, "username": "me", "password": "long-enough-pw"}, false); code != 403 {
		t.Fatalf("没有 CSRF 头应该被拒绝，得到 %d", code)
	}
	if code, _ := e.do(t, "POST", "/api/setup", map[string]string{"token": "wrong", "username": "me", "password": "long-enough-pw"}, true); code != 403 {
		t.Fatalf("令牌错误应该被拒绝，得到 %d", code)
	}
	if code, _ := e.do(t, "POST", "/api/setup", map[string]string{"token": tok, "username": "me", "password": "short"}, true); code != 400 {
		t.Fatalf("密码太短应该被拒绝，得到 %d", code)
	}
	if code, body := e.do(t, "POST", "/api/setup", map[string]string{"token": tok, "username": "me", "password": "long-enough-pw"}, true); code != 200 {
		t.Fatalf("初始化应该成功: %d %v", code, body)
	}
	if code, _ := e.do(t, "POST", "/api/setup", map[string]string{"token": tok, "username": "me2", "password": "long-enough-pw"}, true); code != 409 {
		t.Fatalf("不能初始化两次，得到 %d", code)
	}
	// 初始化后已经登录
	if code, _ := e.do(t, "GET", "/api/hosts", nil, false); code != 200 {
		t.Fatalf("初始化后应该已登录，得到 %d", code)
	}

	e.do(t, "POST", "/api/logout", nil, true)
	if code, _ := e.do(t, "GET", "/api/hosts", nil, false); code != 401 {
		t.Fatalf("登出后应该 401，得到 %d", code)
	}
	if code, _ := e.do(t, "POST", "/api/login", map[string]string{"username": "me", "password": "bad-password"}, true); code != 401 {
		t.Fatalf("错误密码应该 401，得到 %d", code)
	}
	if code, _ := e.do(t, "POST", "/api/login", map[string]string{"username": "me", "password": "long-enough-pw"}, true); code != 200 {
		t.Fatalf("正确密码应该登录成功，得到 %d", code)
	}
}

func TestLoginRateLimit(t *testing.T) {
	e := newEnv(t)
	tok := e.srv.NewSetupToken()
	e.do(t, "POST", "/api/setup", map[string]string{"token": tok, "username": "me", "password": "long-enough-pw"}, true)
	for i := 0; i < 5; i++ {
		e.do(t, "POST", "/api/login", map[string]string{"username": "me", "password": "wrong"}, true)
	}
	if code, _ := e.do(t, "POST", "/api/login", map[string]string{"username": "me", "password": "long-enough-pw"}, true); code != 429 {
		t.Fatalf("连续失败后即使密码正确也应该先被限速，得到 %d", code)
	}
}

func TestHostsCRUDAndSecretNeverLeaks(t *testing.T) {
	e := newEnv(t)
	tok := e.srv.NewSetupToken()
	e.do(t, "POST", "/api/setup", map[string]string{"token": tok, "username": "me", "password": "long-enough-pw"}, true)

	code, body := e.do(t, "POST", "/api/hosts", map[string]any{
		"name": "vm", "address": "10.1.130.42", "username": "user", "auth_type": "password", "password": "ssh-secret-123",
	}, true)
	if code != 201 {
		t.Fatalf("添加主机应该成功: %d %v", code, body)
	}
	if body["port"] != float64(22) {
		t.Fatalf("端口应该默认 22: %v", body["port"])
	}

	// 数据库里是密文
	hosts, _ := e.store.ListHosts(context.Background(), 1)
	if len(hosts) != 1 || bytes.Contains(hosts[0].Secret, []byte("ssh-secret-123")) {
		t.Fatal("数据库里不应该有明文密码")
	}

	// 接口返回里没有密码
	req, _ := http.NewRequest("GET", e.ts.URL+"/api/hosts", nil)
	resp, _ := e.c.Do(req)
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if strings.Contains(string(raw), "ssh-secret") || strings.Contains(string(raw), "secret\"") {
		t.Fatalf("主机列表不应该包含凭据: %s", raw)
	}

	if code, _ := e.do(t, "POST", "/api/hosts", map[string]any{"name": "x", "address": "a b", "username": "u", "auth_type": "password", "password": "p"}, true); code != 400 {
		t.Fatalf("带空格的地址应该被拒绝，得到 %d", code)
	}
	if code, _ := e.do(t, "POST", "/api/hosts", map[string]any{"name": "x", "address": "a", "username": "u", "auth_type": "key", "private_key": "not a key"}, true); code != 400 {
		t.Fatalf("不合法的私钥应该被拒绝，得到 %d", code)
	}
	if code, _ := e.do(t, "GET", "/api/hosts/1/terminal?session=bad;name", nil, false); code != 400 {
		t.Fatalf("不合法的会话名应该被拒绝，得到 %d", code)
	}
	if code, _ := e.do(t, "DELETE", "/api/hosts/1", nil, true); code != 200 {
		t.Fatalf("删除应该成功，得到 %d", code)
	}
	if code, _ := e.do(t, "DELETE", "/api/hosts/1", nil, true); code != 404 {
		t.Fatalf("重复删除应该 404，得到 %d", code)
	}
}

func TestStaticFallbackAndHeaders(t *testing.T) {
	e := newEnv(t)
	resp, err := e.c.Get(e.ts.URL + "/some/route")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(b), "app") {
		t.Fatal("未知路径应该返回 index.html")
	}
	if resp.Header.Get("X-Frame-Options") != "DENY" || resp.Header.Get("Content-Security-Policy") == "" {
		t.Fatal("缺少安全响应头")
	}
	if code, _ := e.do(t, "GET", "/api/nope", nil, false); code != 404 {
		t.Fatalf("未知接口应该 404，得到 %d", code)
	}
}

func TestManifestContentType(t *testing.T) {
	e := newEnv(t)
	resp, err := e.c.Get(e.ts.URL + "/manifest.webmanifest")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if got := resp.Header.Get("Content-Type"); resp.StatusCode != http.StatusOK || got != "application/manifest+json" {
		t.Fatalf("manifest: status %d, Content-Type %q", resp.StatusCode, got)
	}
}
