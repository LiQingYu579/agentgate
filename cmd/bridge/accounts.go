package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
)

type account struct {
	ID, Name, Protocol, Endpoint string
	Models                       []string
	Sealed                       []byte `json:",omitempty"`
}

func (a account) compatible(agent string) bool {
	if agent == "api" {
		return a.Protocol == "chat"
	}
	if agent == "claude" {
		return a.Protocol == "messages"
	}
	return (agent == "desktop" || agent == "cursor") && a.Protocol == "responses"
}
func validAccount(a account) bool {
	u, err := url.Parse(a.Endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(a.Endpoint, "\r\n\"\\") {
		return false
	}
	if a.Name == "" || len(a.Models) == 0 || a.Protocol != "messages" && a.Protocol != "responses" && a.Protocol != "chat" {
		return false
	}
	for _, m := range a.Models {
		if !modelName.MatchString(m) {
			return false
		}
	}
	return true
}

func (b *bridge) accounts(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Add         *account
		Key, Remove string
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768)).Decode(&q) != nil {
		http.Error(w, "参数错误", 400)
		return
	}
	b.mu.Lock()
	if q.Add != nil || q.Remove != "" {
		if r.TLS != nil || r.Host != "127.0.0.1:41818" {
			b.mu.Unlock()
			http.Error(w, "请在电脑端管理账号", 403)
			return
		}
		next := b.state
		next.Accounts = slices.Clone(next.Accounts)
		if q.Add != nil {
			a := *q.Add
			if !validAccount(a) || strings.TrimSpace(q.Key) == "" || strings.ContainsAny(q.Key, "\r\n\x00") {
				b.mu.Unlock()
				http.Error(w, "检查 HTTPS 地址、模型名和密钥", 400)
				return
			}
			var err error
			a.ID = rand.Text()
			a.Sealed, err = protect([]byte(q.Key), false)
			if err != nil {
				b.mu.Unlock()
				http.Error(w, "系统无法加密密钥", 500)
				return
			}
			next.Accounts = append(next.Accounts, a)
		} else {
			next.Accounts = slices.DeleteFunc(next.Accounts, func(a account) bool { return a.ID == q.Remove })
		}
		if b.save(next) != nil {
			b.mu.Unlock()
			http.Error(w, "保存账号失败", 500)
			return
		}
	}
	list := append([]account{}, b.state.Accounts...)
	b.mu.Unlock()
	for i := range list {
		list[i].Sealed = nil
	}
	json.NewEncoder(w).Encode(params{"accounts": list})
}

func (b *bridge) detect(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	status := map[string]string{}
	for _, id := range []string{"desktop", "cursor"} {
		cmd := exec.CommandContext(ctx, "codex", "login", "status")
		cmd.Env = append(os.Environ(), "CODEX_HOME="+b.sources[id].Root)
		status[id] = "未确认登录"
		if out, err := cmd.CombinedOutput(); err == nil {
			if strings.Contains(string(out), "ChatGPT") {
				status[id] = "ChatGPT 账号"
			} else if strings.Contains(strings.ToLower(string(out)), "api key") {
				status[id] = "API Key"
			} else {
				status[id] = "已登录"
			}
		} else if errors.Is(err, exec.ErrNotFound) {
			status[id] = "未安装"
		}
	}
	status["claude"] = "未安装"
	if bin := claudeBinary(); bin != "" {
		status["claude"] = "已安装 · 未确认登录"
		var info struct {
			LoggedIn   bool
			AuthMethod string
		}
		if out, err := exec.CommandContext(ctx, bin, "auth", "status").Output(); err == nil && json.Unmarshal(out, &info) == nil && info.LoggedIn {
			status["claude"] = "已登录 · " + info.AuthMethod
		}
	}
	for id, exe := range map[string]string{"Cursor": "cursor", "OpenCode": "opencode"} {
		status[id] = "未检测到命令"
		if _, err := exec.LookPath(exe); err == nil {
			status[id] = "已安装 · 检测到命令"
		}
	}
	json.NewEncoder(w).Encode(status)
}

func (b *bridge) configure(q *prompt) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	resolve := func(id, agent, model, effort string) (account, bool) {
		if !slices.Contains([]string{"", "low", "medium", "high"}, effort) {
			return account{}, false
		}
		if id == "" {
			return account{}, true
		}
		for _, a := range b.state.Accounts {
			if a.ID == id && a.compatible(agent) && slices.Contains(a.Models, model) {
				return a, true
			}
		}
		return account{}, false
	}
	var ok bool
	q.main, ok = resolve(q.Account, q.Source, q.Model, q.Effort)
	if !ok {
		return false
	}
	if q.Reviewer != "" {
		if q.Reviewer == "api" && (q.ReviewAccount == "" || q.ReviewEffort != "") {
			return false
		}
		q.review, ok = resolve(q.ReviewAccount, q.Reviewer, q.ReviewModel, q.ReviewEffort)
	}
	return ok
}

// Each invocation gets its own environment. Never modify the user's global configuration.
func (a account) apply(cmd *exec.Cmd) error {
	if a.ID == "" {
		return nil
	}
	key, err := protect(a.Sealed, true)
	if err != nil {
		return err
	}
	endpoint := strings.TrimRight(a.Endpoint, "/")
	env := cmd.Environ()
	if a.Protocol == "responses" {
		cmd.Args = append([]string{cmd.Args[0], "-c", "model_provider=\"agentgate\"", "-c", `model_providers.agentgate={name="AgentGate",base_url="` + endpoint + `",env_key="AG_PROVIDER_KEY",wire_api="responses"}`}, cmd.Args[1:]...)
		cmd.Env = append(env, "AG_PROVIDER_KEY="+string(key))
	} else {
		cmd.Env = append(env, "ANTHROPIC_BASE_URL="+endpoint, "ANTHROPIC_API_KEY="+string(key), "ANTHROPIC_AUTH_TOKEN=", "CLAUDE_CODE_OAUTH_TOKEN=")
	}
	return nil
}
