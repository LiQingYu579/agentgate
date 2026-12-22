package server

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/LiQingYu579/agentgate/internal/sshx"
	"github.com/LiQingYu579/agentgate/internal/store"
)

var gitRevision = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
var errTaskSessionGone = errors.New("原 tmux 会话已结束或已被替换")

func (s *Server) handleListTasks(w http.ResponseWriter, r *http.Request, u *store.User) {
	tasks, err := s.store.ListTasks(r.Context(), u.ID)
	if err != nil {
		s.internalError(w, err)
		return
	}
	for i := range tasks {
		s.labelProject(&tasks[i].Task)
	}
	writeJSON(w, http.StatusOK, tasks)
}

func (s *Server) handleCreateTask(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req struct {
		Title    string            `json:"title"`
		HostID   int64             `json:"host_id"`
		Lead     store.TaskSession `json:"lead"`
		Reviewer store.TaskSession `json:"reviewer"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	req.Title = strings.TrimSpace(req.Title)
	if req.Title == "" || utf8.RuneCountInString(req.Title) > 120 {
		writeErr(w, http.StatusBadRequest, "任务名称需要 1 到 120 个字符")
		return
	}
	if !validTaskSession(req.Lead) {
		writeErr(w, http.StatusBadRequest, "请选择一个现有主做会话")
		return
	}
	hasReviewer := req.Reviewer != (store.TaskSession{})
	if hasReviewer && (!validTaskSession(req.Reviewer) || req.Lead.Name == req.Reviewer.Name) {
		writeErr(w, http.StatusBadRequest, "请选择与主做不同的评审会话")
		return
	}
	host, err := s.store.GetHost(r.Context(), u.ID, req.HostID)
	if err != nil {
		s.writeTaskError(w, err)
		return
	}
	if !hasReviewer && !s.canHandoff(u.ID, store.Task{HostID: &host.ID}) {
		writeErr(w, http.StatusBadRequest, "这台主机需要绑定评审会话")
		return
	}
	client, err := s.connectHost(r.Context(), u, host)
	if err != nil {
		code, msg := describeConnErr(err)
		writeErr(w, code, msg)
		return
	}
	defer client.Close()
	sessions, err := sshx.ListSessions(r.Context(), client)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "无法核对主机上的 tmux 会话")
		return
	}
	if !hasTaskSession(sessions, req.Lead) || (hasReviewer && !hasTaskSession(sessions, req.Reviewer)) {
		writeErr(w, http.StatusConflict, "tmux 会话已变化，请重新选择")
		return
	}
	var workspace *store.TaskWorkspace
	if s.canHandoff(u.ID, store.Task{HostID: &host.ID}) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		base, err := s.cfg.Reviewer.BaseRevision(ctx)
		cancel()
		if err != nil {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		workspace = &store.TaskWorkspace{Repo: s.cfg.Reviewer.Repo, Base: base}
	}
	id, err := s.store.CreateTaskWithWorkspace(r.Context(), u.ID, host.ID, req.Title, req.Lead, req.Reviewer, workspace)
	if err != nil {
		s.writeTaskError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]int64{"id": id})
}

func validTaskSession(binding store.TaskSession) bool {
	return sshx.ValidSessionName(binding.Name) && sshx.ValidSessionIdentity(binding.Identity)
}

func hasTaskSession(sessions []sshx.TmuxSession, binding store.TaskSession) bool {
	for _, session := range sessions {
		if session.Name == binding.Name && session.Identity == binding.Identity {
			return true
		}
	}
	return false
}

func (s *Server) handleGetTask(w http.ResponseWriter, r *http.Request, u *store.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	task, err := s.store.GetTask(r.Context(), u.ID, id)
	if err != nil {
		s.writeTaskError(w, err)
		return
	}
	history, err := s.store.TaskHistory(r.Context(), u.ID, id)
	if err != nil {
		s.internalError(w, err)
		return
	}
	if len(history) != 0 {
		task.Latest = &history[0]
	}
	var submission int64
	for _, event := range history {
		if event.Kind == "submit" {
			submission = event.ID
			break
		}
	}
	items, err := s.store.ReviewItems(r.Context(), u.ID, id, submission)
	if err != nil {
		s.internalError(w, err)
		return
	}
	handoffs, err := s.store.TaskHandoffs(r.Context(), u.ID, id)
	if err != nil {
		s.internalError(w, err)
		return
	}
	dispatches, err := s.store.TaskDispatches(r.Context(), u.ID, id)
	if err != nil {
		s.internalError(w, err)
		return
	}
	var command string
	workspace := s.taskWorktree(id, task.Workspace)
	canDispatch := s.canHandoff(u.ID, task) && (task.Workspace == nil || s.repositoryMatches(task.Workspace))
	s.labelProject(&task)
	var pending *pendingLaunch
	if canDispatch && task.Lead.Identity == "" && task.Latest == nil {
		launch, err := s.store.PendingLaunch(r.Context(), u.ID, id)
		if launch != nil {
			pending = &pendingLaunch{*launch, s.selection(task.Workspace)}
		}
		if err != nil {
			s.internalError(w, err)
			return
		}
	}
	if canDispatch && pending == nil && (workspace == nil || workspace.Ready) {
		switch {
		case task.Latest == nil:
			command = s.handoffCommand(id, 0, task.Lead.Identity, task.Workspace)
		case task.Latest.Kind == "changes_requested":
			command = s.handoffCommand(id, task.Latest.ID, task.Lead.Identity, task.Workspace)
		}
	}
	reviewRepo := ""
	if runner := s.taskRunner(task.Workspace); task.ReviewAgent != "manual" && runner != nil && s.cfg.ReviewOwner == u.ID {
		reviewRepo = filepath.Base(runner.Repo)
	}
	receipt, err := s.store.MergeReceipt(r.Context(), u.ID, id)
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		store.Task
		Merge          *store.MergeReceipt    `json:"merge,omitempty"`
		History        []store.TaskEvent      `json:"history"`
		ReviewRepo     string                 `json:"review_repo,omitempty"`
		CanRelay       bool                   `json:"can_relay,omitempty"`
		HandoffCommand string                 `json:"handoff_command,omitempty"`
		Handoffs       []store.TaskHandoff    `json:"handoffs,omitempty"`
		CanDispatch    bool                   `json:"can_dispatch,omitempty"`
		Dispatches     []store.TaskDispatch   `json:"dispatches,omitempty"`
		Worktree       *taskWorktree          `json:"worktree,omitempty"`
		ReviewItems    []store.TaskReviewItem `json:"review_items,omitempty"`
		PendingLaunch  *pendingLaunch         `json:"pending_launch,omitempty"`
	}{task, receipt, history, reviewRepo, s.canRelay(u.ID, task), command, handoffs, canDispatch && task.Latest == nil, dispatches, workspace, items, pending})
}

func (s *Server) handleLeadStatus(w http.ResponseWriter, r *http.Request, u *store.User) {
	w.Header().Set("Cache-Control", "no-store")
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	task, err := s.store.GetTask(ctx, u.ID, id)
	if err != nil {
		s.writeTaskError(w, err)
		return
	}
	if !s.canRelay(u.ID, task) {
		writeErr(w, http.StatusForbidden, "该任务未启用主做投递")
		return
	}
	source, thread, err := s.store.LeadThread(ctx, u.ID, id)
	if err != nil {
		s.writeTaskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.cfg.Relay.Inspect(ctx, task.Lead.Name, task.Lead.Identity, id, source, thread))
}

func (s *Server) handleTaskDispatch(w http.ResponseWriter, r *http.Request, u *store.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct {
		Note   string `json:"note"`
		Thread string `json:"thread"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	req.Note = strings.TrimSpace(req.Note)
	if req.Note == "" || utf8.RuneCountInString(req.Note) > 3000 {
		writeErr(w, http.StatusBadRequest, "请填写任务要求，最多 3000 个字符")
		return
	}
	task, err := s.store.GetTask(r.Context(), u.ID, id)
	if err != nil {
		s.writeTaskError(w, err)
		return
	}
	if !s.canHandoff(u.ID, task) {
		writeErr(w, http.StatusForbidden, "当前任务未启用网页派工")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	target, err := s.cfg.Relay.Resolve(ctx, task.Lead.Name, task.Lead.Identity)
	if err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	if req.Thread != "" && req.Thread != target.Thread {
		writeErr(w, http.StatusConflict, "主做对话已切换，未派工。请重新检查并确认对话。")
		return
	}
	cancel()
	prepareCtx, stop := context.WithTimeout(r.Context(), 30*time.Second)
	defer stop()
	if task.Workspace != nil {
		if _, err := s.prepareTaskWorktree(prepareCtx, task); err != nil {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
	}
	dispatch, err := s.store.QueueDispatch(prepareCtx, u.ID, s.cfg.RelayHost, id, target.Thread, s.taskRunner(task.Workspace).Repo, req.Note)
	if errors.Is(err, store.ErrTaskConflict) {
		writeErr(w, http.StatusConflict, "任务已有交付或派工记录，请刷新查看")
		return
	}
	if err != nil {
		s.writeTaskError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]int64{"id": dispatch})
}

func (s *Server) handleTaskEvent(w http.ResponseWriter, r *http.Request, u *store.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct {
		After     int64                 `json:"after"`
		Kind      string                `json:"kind"`
		Revision  string                `json:"revision"`
		Note      string                `json:"note"`
		Automatic bool                  `json:"automatic"`
		Deliver   bool                  `json:"deliver"`
		Comments  []store.ReviewComment `json:"comments"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	req.Note = strings.TrimSpace(req.Note)
	req.Revision = strings.ToLower(strings.TrimSpace(req.Revision))
	if utf8.RuneCountInString(req.Note) > 3000 || (req.Note == "" && req.Kind != "approved" && len(req.Comments) == 0) {
		writeErr(w, http.StatusBadRequest, "请填写交付或评审说明，最多 3000 个字符")
		return
	}
	if len(req.Comments) > 0 {
		if req.Kind != "changes_requested" {
			writeErr(w, http.StatusBadRequest, "逐行意见随发回修改提交")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		err := s.validateReviewComments(ctx, u.ID, id, req.After, req.Comments)
		cancel()
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				s.writeTaskError(w, err)
			} else {
				writeErr(w, http.StatusBadRequest, err.Error())
			}
			return
		}
	}
	var reviewRepo string
	if req.Automatic && req.Kind != "submit" {
		writeErr(w, 403, "仅提交时可请求自动评审")
		return
	}
	if req.Kind == "submit" && !gitRevision.MatchString(req.Revision) {
		writeErr(w, http.StatusBadRequest, "请填写完整 Git 提交号，可用 git rev-parse HEAD 获取")
		return
	}
	if req.Kind == "submit" {
		task, err := s.store.GetTask(r.Context(), u.ID, id)
		if err != nil {
			s.writeTaskError(w, err)
			return
		}
		if req.Automatic && task.ReviewAgent == "manual" {
			writeErr(w, 409, "本任务选择了人工评审")
			return
		}
		if task.Workspace != nil {
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			err := s.verifyTaskRevision(ctx, task, req.Revision)
			cancel()
			if err != nil {
				writeErr(w, http.StatusConflict, err.Error())
				return
			}
		}
		if req.Automatic {
			runner := s.taskRunner(task.Workspace)
			if runner == nil || s.cfg.ReviewOwner != u.ID {
				writeErr(w, http.StatusForbidden, "当前账号或操作未启用自动评审")
				return
			}
			reviewRepo = runner.Repo
		}
	}
	thread := ""
	if req.Deliver {
		task, err := s.store.GetTask(r.Context(), u.ID, id)
		if err != nil {
			s.writeTaskError(w, err)
			return
		}
		if req.Kind != "changes_requested" || !s.canRelay(u.ID, task) {
			writeErr(w, http.StatusForbidden, "当前任务未启用评审意见投递")
			return
		}
		if task.Latest == nil || task.Latest.ID != req.After || task.Latest.Kind != "submit" {
			s.writeTaskError(w, store.ErrTaskConflict)
			return
		}
		thread, err = s.store.FeedbackThread(r.Context(), u.ID, id)
		if err != nil {
			s.writeTaskError(w, err)
			return
		}
		if thread == "" {
			ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
			target, err := s.cfg.Relay.Resolve(ctx, task.Lead.Name, task.Lead.Identity)
			cancel()
			if err != nil {
				writeErr(w, http.StatusConflict, err.Error())
				return
			}
			thread = target.Thread
		}
	}
	event, err := s.store.AppendTaskEvent(r.Context(), u.ID, id, req.After,
		store.TaskEvent{Kind: req.Kind, Revision: req.Revision, Note: req.Note, Comments: req.Comments}, reviewRepo, thread)
	if err != nil {
		s.writeTaskError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, event)
}

func (s *Server) writeTaskError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, "任务或主机不存在")
	case errors.Is(err, store.ErrReviewItemsOpen), errors.Is(err, store.ErrReviewResponses):
		writeErr(w, http.StatusConflict, err.Error())
	case errors.Is(err, store.ErrTaskConflict):
		writeErr(w, http.StatusConflict, "任务状态已变化，或这次交付的提交号与上一版相同，请刷新后核对")
	default:
		s.internalError(w, err)
	}
}
