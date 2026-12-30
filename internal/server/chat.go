package server

import (
	"context"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/LiQingYu579/agentgate/internal/relay"
	"github.com/LiQingYu579/agentgate/internal/store"
)

func (s *Server) handleChat(w http.ResponseWriter, r *http.Request, u *store.User) {
	w.Header().Set("Cache-Control", "private, no-store")
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	task, err := s.store.GetTask(ctx, u.ID, id)
	if err != nil {
		s.writeTaskError(w, err)
		return
	}
	if !task.Chat || !s.canHandoff(u.ID, task) || task.Workspace == nil || !s.repositoryMatches(task.Workspace) {
		writeErr(w, 409, "仅支持已派工的独立主做，请返回任务页核对")
		return
	}
	receipt := strings.HasSuffix(r.URL.Path, "/chat/read")
	post := r.Method == http.MethodPost && !receipt
	var req struct{ Thread, After, Key, Text string }
	if post {
		if !readJSON(w, r, &req) {
			return
		}
		req.Text = strings.TrimSpace(req.Text)
		if req.Text == "" || utf8.RuneCountInString(req.Text) > 6000 || !launchKey.MatchString(req.Key) || req.After == "" || req.Thread != task.ChatThread {
			writeErr(w, 400, "请核对收件对话和消息，最多 6000 个字符")
			return
		}
	}
	cursor := r.URL.Query().Get("cursor")
	if len(cursor) > 2048 || (post && cursor != "") {
		writeErr(w, 400, "无效的分页请求")
		return
	}
	target, err := s.cfg.Relay.ResolveChat(ctx, task.Lead.Name, task.Lead.Identity, task.ChatThread)
	if err != nil || target.Thread != task.ChatThread {
		writeErr(w, 409, "原主做已断开或切换，请回任务页检查终端")
		return
	}
	page, err := s.cfg.Relay.Chat(ctx, target, cursor, receipt || post || r.URL.Query().Get("preview") == "1")
	if err != nil {
		writeErr(w, 409, err.Error())
		return
	}
	if receipt {
		var seen struct{ Thread, Reply string }
		if !readJSON(w, r, &seen) {
			return
		}
		if cursor != "" || seen.Thread != task.ChatThread || seen.Reply == "" || seen.Reply != page.Reply {
			writeErr(w, 409, "对话有更新，请重新查看")
			return
		}
		if err := s.store.MarkChatRead(ctx, u.ID, id, seen.Thread, seen.Reply); err != nil {
			writeErr(w, 500, "保存阅读状态失败")
			return
		}
		writeJSON(w, 200, true)
		return
	}
	approved := task.Latest != nil && task.Latest.Kind == "approved"
	if !post {
		read, err := s.store.ChatRead(ctx, u.ID, id, task.ChatThread, page.Reply)
		if err != nil {
			writeErr(w, 500, "读取阅读状态失败")
			return
		}
		writeJSON(w, 200, struct {
			relay.ChatPage
			Approved bool `json:"approved"`
			Read     bool `json:"read"`
		}{page, approved, read})
		return
	}
	if page.Last != req.After || page.Status != "idle" || approved {
		writeErr(w, 409, "主做正忙、对话有更新或任务已通过，请查看最新状态")
		return
	}
	workspace := s.taskWorktree(id, task.Workspace)
	if _, err = s.taskRunner(task.Workspace).WorktreeHead(ctx, workspace.Directory, workspace.Branch, workspace.Base); err != nil {
		writeErr(w, 409, "任务工作目录已变化，未发送")
		return
	}
	state, _, turn := s.cfg.Relay.Deliver(ctx, target, req.Text, workspace.Directory, func() bool {
		current, err := s.cfg.Relay.ResolveChat(ctx, task.Lead.Name, task.Lead.Identity, task.ChatThread)
		if err != nil || current != target {
			return false
		}
		claimed, err := s.store.ClaimChat(ctx, u.ID, id, req.Thread, req.After, req.Key)
		return err == nil && claimed
	})
	switch state {
	case "sent":
		writeJSON(w, 200, map[string]string{"turn": turn})
	case "failed":
		release, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		if err := s.store.ReleaseRejectedChat(release, id, req.Key); err != nil {
			s.internalError(w, err)
			return
		}
		writeErr(w, 409, "Codex 拒绝接收，请核对主做终端")
	case "unknown":
		writeErr(w, 502, "发送回执不明，请核对原终端。系统不会自动重发。")
	default:
		writeErr(w, 409, "对话已变化、忙碌或本轮已发送，请核对原终端")
	}
}
