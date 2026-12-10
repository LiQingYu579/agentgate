package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/crypto/ssh"

	"github.com/LiQingYu579/agentgate/internal/sshx"
	"github.com/LiQingYu579/agentgate/internal/store"
)

type createHostReq struct {
	Name       string `json:"name"`
	Address    string `json:"address"`
	Port       int    `json:"port"`
	Username   string `json:"username"`
	AuthType   string `json:"auth_type"` // "password" 或 "key"
	Password   string `json:"password"`
	PrivateKey string `json:"private_key"`
}

func (s *Server) handleListHosts(w http.ResponseWriter, r *http.Request, u *store.User) {
	hosts, err := s.store.ListHosts(r.Context(), u.ID)
	if err != nil {
		s.internalError(w, err)
		return
	}
	type hostResponse struct {
		*store.Host
		TaskAutomatic bool `json:"task_automatic,omitempty"`
	}
	result := make([]hostResponse, 0, len(hosts))
	for _, host := range hosts {
		result = append(result, hostResponse{host, s.canHandoff(u.ID, store.Task{HostID: &host.ID})})
	}
	writeJSON(w, http.StatusOK, result) // Secret 字段带 json:"-"，不会被发出去
}

func (s *Server) handleCreateHost(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req createHostReq
	if !readJSON(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Address = strings.TrimSpace(req.Address)
	req.Username = strings.TrimSpace(req.Username)
	if req.Port == 0 {
		req.Port = 22
	}
	if msg := validateHost(&req); msg != "" {
		writeErr(w, http.StatusBadRequest, msg)
		return
	}
	var secret []byte
	if req.AuthType == "key" {
		secret = []byte(req.PrivateKey)
		if _, err := ssh.ParsePrivateKey(secret); err != nil {
			var missing *ssh.PassphraseMissingError
			if errors.As(err, &missing) {
				writeErr(w, http.StatusBadRequest, "暂不支持带密码短语的私钥，请换一把没有密码短语的密钥")
			} else {
				writeErr(w, http.StatusBadRequest, "私钥格式无法识别（需要 OpenSSH 或 PEM 格式的私钥）")
			}
			return
		}
	} else {
		secret = []byte(req.Password)
	}

	h := &store.Host{UserID: u.ID, Name: req.Name, Address: req.Address, Port: req.Port, Username: req.Username, AuthType: req.AuthType}
	id, err := s.store.CreateHost(r.Context(), h, func(id int64) ([]byte, error) {
		return s.vault.Seal(secret, hostAAD(id))
	})
	if err != nil {
		s.internalError(w, err)
		return
	}
	h.ID = id
	writeJSON(w, http.StatusCreated, h)
}

func validateHost(req *createHostReq) string {
	switch {
	case req.Name == "" || len(req.Name) > 64:
		return "名称需要 1 到 64 个字符"
	case req.Address == "" || len(req.Address) > 255 || strings.ContainsFunc(req.Address, unicode.IsSpace):
		return "地址不合法"
	case req.Port < 1 || req.Port > 65535:
		return "端口需要在 1 到 65535 之间"
	case !validUsername(req.Username):
		return "SSH 用户名不合法"
	case req.AuthType == "password" && req.Password == "":
		return "请填写 SSH 密码"
	case req.AuthType == "key" && strings.TrimSpace(req.PrivateKey) == "":
		return "请粘贴私钥"
	case req.AuthType != "password" && req.AuthType != "key":
		return "认证方式只能是 password 或 key"
	case len(req.Password) > 1024 || len(req.PrivateKey) > 16<<10:
		return "凭据太长"
	}
	return ""
}

// hostAAD 把密文绑定到主机所在的行。
func hostAAD(id int64) []byte { return []byte(fmt.Sprintf("agentgate:host-secret:%d", id)) }

func (s *Server) handleDeleteHost(w http.ResponseWriter, r *http.Request, u *store.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteHost(r.Context(), u.ID, id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "主机不存在")
			return
		}
		s.internalError(w, err)
		return
	}
	s.terms.CloseHost(u.ID, id, "主机已删除")
	writeJSON(w, http.StatusOK, map[string]any{})
}

// handleResetHostKey 清除记住的主机指纹。用于确认主机确实重装过之后，
// 让下一次连接重新"首次信任"。
func (s *Server) handleResetHostKey(w http.ResponseWriter, r *http.Request, u *store.User) {
	h, ok := s.hostFromPath(w, r, u)
	if !ok {
		return
	}
	if err := s.store.SetHostKey(r.Context(), u.ID, h.ID, ""); err != nil {
		s.internalError(w, err)
		return
	}
	s.log.Printf("用户 %q 重置了主机 %q 的指纹", u.Username, h.Name)
	writeJSON(w, http.StatusOK, map[string]any{})
}

func (s *Server) handleListSessions(w http.ResponseWriter, r *http.Request, u *store.User) {
	h, ok := s.hostFromPath(w, r, u)
	if !ok {
		return
	}
	client, err := s.connectHost(r.Context(), u, h)
	if err != nil {
		code, msg := describeConnErr(err)
		writeErr(w, code, msg)
		return
	}
	defer client.Close()
	list, err := sshx.ListSessions(r.Context(), client)
	if errors.Is(err, sshx.ErrNoTmux) {
		writeJSON(w, http.StatusOK, map[string]any{"tmux": false, "sessions": []sshx.TmuxSession{}})
		return
	}
	if err != nil {
		s.log.Printf("列出 tmux 会话失败（主机 %d）: %v", h.ID, err)
		writeErr(w, http.StatusBadGateway, "无法列出 tmux 会话")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tmux": true, "sessions": list})
}

// connectHost 解密凭据并连接主机。第一次连接成功时记下主机指纹。
func (s *Server) connectHost(ctx context.Context, u *store.User, h *store.Host) (*ssh.Client, error) {
	secret, err := s.vault.Open(h.Secret, hostAAD(h.ID))
	if err != nil {
		return nil, fmt.Errorf("解密凭据失败: %w", err)
	}
	t := sshx.Target{Address: h.Address, Port: h.Port, User: h.Username, KnownFingerprint: h.HostKey}
	if h.AuthType == "key" {
		t.PrivateKey = secret
	} else {
		t.Password = string(secret)
	}
	res, err := sshx.Dial(ctx, t)
	if err != nil {
		s.log.Printf("连接主机 %d (%s:%d) 失败: %v", h.ID, h.Address, h.Port, err)
		return nil, err
	}
	if h.HostKey == "" {
		if err := s.store.SetHostKey(ctx, u.ID, h.ID, res.Fingerprint); err != nil {
			res.Client.Close()
			return nil, err
		}
		h.HostKey = res.Fingerprint
		s.log.Printf("首次连接主机 %q，记下指纹 %s", h.Name, res.Fingerprint)
	}
	return res.Client, nil
}

// describeConnErr 把连接错误归成几类固定的提示。
func describeConnErr(err error) (int, string) {
	switch {
	case errors.Is(err, sshx.ErrHostKeyChanged):
		return http.StatusConflict, "主机公钥和第一次连接时不一样。如果你确认主机重装过，可以在主机列表里点“重置指纹”。"
	case errors.Is(err, sshx.ErrAuthFailed):
		return http.StatusBadGateway, "SSH 认证失败：用户名、密码或私钥不对"
	case errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "i/o timeout"):
		return http.StatusGatewayTimeout, "连接超时：检查地址、端口和网络"
	case strings.Contains(err.Error(), "connection refused"):
		return http.StatusBadGateway, "连接被拒绝：目标主机的 SSH 服务没开，或端口不对"
	case strings.Contains(err.Error(), "no route to host") || strings.Contains(err.Error(), "network is unreachable"):
		return http.StatusBadGateway, "网络不通：网关到不了这台主机"
	case strings.Contains(err.Error(), "no such host"):
		return http.StatusBadGateway, "域名解析失败"
	}
	return http.StatusBadGateway, "无法连接这台主机（详情见网关日志）"
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "主机 id 不对")
		return 0, false
	}
	return id, true
}

func (s *Server) hostFromPath(w http.ResponseWriter, r *http.Request, u *store.User) (*store.Host, bool) {
	id, ok := pathID(w, r)
	if !ok {
		return nil, false
	}
	h, err := s.store.GetHost(r.Context(), u.ID, id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return nil, false
	}
	if err != nil {
		s.internalError(w, err)
		return nil, false
	}
	return h, true
}
