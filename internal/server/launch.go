package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/LiQingYu579/agentgate/internal/review"
	"github.com/LiQingYu579/agentgate/internal/sshx"
	"github.com/LiQingYu579/agentgate/internal/store"
)

var launchKey = regexp.MustCompile(`^[0-9a-f]{32}$`)

func (s *Server) launchHost(w http.ResponseWriter, r *http.Request, u *store.User) *store.Host {
	id, ok := pathID(w, r)
	if !ok {
		return nil
	}
	host, err := s.store.GetHost(r.Context(), u.ID, id)
	if err != nil {
		s.writeTaskError(w, err)
		return nil
	}
	if !s.canHandoff(u.ID, store.Task{HostID: &id}) {
		writeErr(w, 403, "这台主机未启用自动主做")
		return nil
	}
	return host
}

func (s *Server) handleLeadOptions(w http.ResponseWriter, r *http.Request, u *store.User) {
	host := s.launchHost(w, r, u)
	if host == nil {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	repo := s.cfg.Reviewer.Repo
	history, err := s.store.LeadHistory(ctx, u.ID, host.ID, repo)
	if err != nil {
		s.internalError(w, err)
		return
	}
	models, _ := s.cfg.Reviewer.Models(ctx)
	writeJSON(w, 200, map[string]any{"project": filepath.Base(repo), "claude_review": review.ClaudeAvailable(), "models": models, "history": history})
}

func validModel(models []review.Model, l store.Launch) bool {
	for _, m := range models {
		if m.Name == l.Model && slices.Contains(m.Efforts, l.Effort) {
			return true
		}
	}
	return false
}

func validReviewer(models []review.Model, l store.Launch, claude bool) bool {
	if l.ReworkLimit < 0 || l.ReworkLimit > 2 || (l.ReworkLimit > 0 && l.ReviewAgent != "" && l.ReviewAgent != "codex") {
		return false
	}
	switch l.ReviewAgent {
	case "", "codex":
		if l.ReviewModel == "" && l.ReviewEffort == "" {
			return true
		}
		return validModel(models, store.Launch{Model: l.ReviewModel, Effort: l.ReviewEffort})
	case "manual", "claude":
		return (l.ReviewAgent == "manual" || claude) && l.ReviewModel == "" && l.ReviewEffort == ""
	default:
		return false
	}
}

func (s *Server) handleLaunch(w http.ResponseWriter, r *http.Request, u *store.User) {
	host := s.launchHost(w, r, u)
	if host == nil {
		return
	}
	var req struct {
		store.Launch
		Title string `json:"title"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	req.Title = strings.TrimSpace(req.Title)
	if req.Title == "" || utf8.RuneCountInString(req.Title) > 120 || !launchKey.MatchString(req.Key) || req.Source < 0 {
		writeErr(w, 400, "请核对任务名称和启动参数")
		return
	}
	s.launchMu.Lock()
	defer s.launchMu.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	task, original, err := s.store.FindLaunch(ctx, u.ID, req.Key)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.internalError(w, err)
		return
	}
	if task.ID != 0 {
		if original != req.Launch || task.HostID == nil || *task.HostID != host.ID || task.Title != req.Title || task.Workspace == nil || !s.repositoryMatches(task.Workspace) {
			writeErr(w, 409, "启动请求与已有任务不符，请刷新任务列表")
			return
		}
		if task.Lead.Identity != "" {
			writeJSON(w, 200, map[string]int64{"id": task.ID})
			return
		}
	}
	runner := s.cfg.Reviewer
	source := ""
	if req.Source != 0 {
		history, err := s.store.LeadHistory(ctx, u.ID, host.ID, runner.Repo)
		if err != nil {
			s.internalError(w, err)
			return
		}
		for _, item := range history {
			if item.ID == req.Source {
				source = item.Thread
				break
			}
		}
		if source == "" {
			writeErr(w, 409, "历史对话不可用，请重新选择")
			return
		}
	}
	models, err := runner.Models(ctx)
	if err != nil || !validModel(models, req.Launch) {
		writeErr(w, 409, "无法确认模型和推理强度，请重新读取可用选项")
		return
	}
	if !validReviewer(models, req.Launch, review.ClaudeAvailable()) {
		writeErr(w, 409, "评审工具、模型或推理强度不可用，请重新读取选项或选择人工评审")
		return
	}
	client, err := s.connectHost(ctx, u, host)
	if err != nil {
		code, msg := describeConnErr(err)
		writeErr(w, code, msg)
		return
	}
	defer client.Close()
	// On a cold boot the default tmux socket directory may not yet exist.
	// Query through the verified SSH account before creating any task.
	if _, err := sshx.ListSessions(ctx, client); err != nil {
		writeErr(w, 502, "无法读取主机上的 tmux 会话")
		return
	}
	if task.ID == 0 {
		base, err := runner.BaseRevision(ctx)
		if err != nil {
			writeErr(w, 409, err.Error())
			return
		}
		var nonce [16]byte
		if _, err = rand.Read(nonce[:]); err != nil {
			s.internalError(w, err)
			return
		}
		task.Lead.Name = "ag-" + hex.EncodeToString(nonce[:])
		task.Workspace = &store.TaskWorkspace{Repo: runner.Repo, Base: base}
		task.ID, err = s.store.CreateTaskWithLaunch(ctx, u.ID, host.ID, req.Title, task.Lead, store.TaskSession{}, task.Workspace, &req.Launch)
		if err != nil {
			s.writeTaskError(w, err)
			return
		}
	}
	dir, err := s.prepareTaskWorktree(ctx, task)
	if err != nil {
		writeErr(w, 409, err.Error())
		return
	}
	// Finish binding after a browser disconnect. A retry reuses the reservation.
	start, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer stop()
	task.Lead.Identity, err = s.cfg.Relay.Launch(start, task.Lead.Name, dir.Directory, runner.Codex, req.Model, req.Effort, source)
	if err != nil {
		writeErr(w, 409, err.Error())
		return
	}
	sessions, err := sshx.ListSessions(start, client)
	if err != nil || !hasTaskSession(sessions, task.Lead) {
		writeErr(w, 409, "无法在原主机核对新终端，请检查 tmux 配置")
		return
	}
	if err = s.cfg.Relay.Activate(start, task.Lead.Name, task.Lead.Identity); err != nil {
		writeErr(w, 409, err.Error())
		return
	}
	if err = s.store.BindLaunch(start, u.ID, task.ID, task.Lead); err != nil {
		s.writeTaskError(w, err)
		return
	}
	writeJSON(w, 201, map[string]int64{"id": task.ID})
}
