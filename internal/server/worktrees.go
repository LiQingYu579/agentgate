package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/LiQingYu579/agentgate/internal/store"
)

type taskWorktree struct {
	Directory string `json:"directory"`
	Branch    string `json:"branch"`
	Base      string `json:"base"`
	Ready     bool   `json:"ready"`
}

func (s *Server) taskWorktree(id int64, workspace *store.TaskWorkspace) *taskWorktree {
	if workspace == nil {
		return nil
	}
	name := fmt.Sprintf("task-%d", id)
	root := filepath.Join(filepath.Dir(s.cfg.HandoffSocket), "worktrees")
	path := filepath.Join(root, name)
	info, err := os.Lstat(path)
	return &taskWorktree{Directory: path, Branch: "agentgate/" + name, Base: workspace.Base, Ready: err == nil && info.IsDir()}
}

func (s *Server) repositoryMatches(workspace *store.TaskWorkspace) bool {
	return workspace != nil && s.taskRunner(workspace) != nil && filepath.IsAbs(s.cfg.HandoffSocket)
}

func (s *Server) prepareTaskWorktree(ctx context.Context, task store.Task) (*taskWorktree, error) {
	if task.Workspace == nil || !s.repositoryMatches(task.Workspace) {
		return nil, errors.New("此任务的原 Git 仓库配置不可用")
	}
	s.worktreeMu.Lock()
	defer s.worktreeMu.Unlock()
	workspace := s.taskWorktree(task.ID, task.Workspace)
	if err := s.taskRunner(task.Workspace).PrepareWorktree(ctx, workspace.Directory, workspace.Branch, workspace.Base); err != nil {
		return nil, err
	}
	workspace.Ready = true
	return workspace, nil
}

func (s *Server) verifyTaskRevision(ctx context.Context, task store.Task, revision string) error {
	if task.Workspace == nil {
		if !s.cfg.Reviewer.HasRevision(ctx, revision) {
			return errors.New("评审仓库中找不到该提交")
		}
		return nil
	}
	if !s.repositoryMatches(task.Workspace) {
		return errors.New("此任务的原 Git 仓库配置不可用")
	}
	workspace := s.taskWorktree(task.ID, task.Workspace)
	head, err := s.taskRunner(task.Workspace).WorktreeHead(ctx, workspace.Directory, workspace.Branch, workspace.Base)
	if err != nil {
		return err
	}
	if revision != head || revision == workspace.Base {
		return errors.New("请先在该任务分支上创建新提交，再交付该分支的当前提交")
	}
	return nil
}

func (s *Server) handlePrepareWorktree(w http.ResponseWriter, r *http.Request, u *store.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	task, err := s.store.GetTask(ctx, u.ID, id)
	if err != nil {
		s.writeTaskError(w, err)
		return
	}
	if !s.canHandoff(u.ID, task) || task.Workspace == nil || (task.Latest != nil && task.Latest.Kind == "approved") {
		writeErr(w, http.StatusConflict, "当前任务无法准备独立工作目录")
		return
	}
	workspace, err := s.prepareTaskWorktree(ctx, task)
	if err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, workspace)
}
