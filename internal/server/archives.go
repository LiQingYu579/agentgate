package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/LiQingYu579/agentgate/internal/store"
)

type archiveRequest struct {
	Event    int64  `json:"event"`
	Revision string `json:"revision"`
	Version  int64  `json:"version"`
}

func (s *Server) archiveTask(w http.ResponseWriter, r *http.Request, u *store.User, req archiveRequest) (store.Task, bool) {
	id, ok := pathID(w, r)
	if !ok {
		return store.Task{}, false
	}
	t, err := s.store.GetTask(r.Context(), u.ID, id)
	if err != nil {
		s.writeTaskError(w, err)
		return t, false
	}
	if t.Latest == nil || t.Latest.Kind != "approved" || t.Latest.ID != req.Event || t.Latest.Revision != req.Revision || t.Generation != req.Version || t.Cleaning {
		writeErr(w, 409, "任务状态已变化，请刷新后核对")
		return t, false
	}
	return t, true
}

func (s *Server) handleArchive(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req struct {
		archiveRequest
		Archive *bool `json:"archive"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.Archive == nil {
		writeErr(w, 400, "请指定归档或取消归档")
		return
	}
	s.worktreeMu.Lock()
	defer s.worktreeMu.Unlock()
	t, ok := s.archiveTask(w, r, u, req.archiveRequest)
	if !ok {
		return
	}
	if err := s.store.SetArchived(r.Context(), u.ID, t.ID, req.Event, req.Version, *req.Archive); err != nil {
		if errors.Is(err, store.ErrTaskConflict) {
			writeErr(w, 409, "只有合并并复测通过的任务可归档，请刷新后核对")
			return
		}
		s.internalError(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"archived": *req.Archive})
}

type idleChecker interface {
	CheckIdle(context.Context, string, string, string) error
}

func (s *Server) cleanupProof(owner int64, t store.Task, dir string, expires int64) string {
	mac := hmac.New(sha256.New, s.mergeKey[:])
	fmt.Fprintf(mac, "cleanup\n%d\n%d\n%d\n%d\n%d\n%q\n%q\n%q\n%s", owner, t.ID, t.Latest.ID, t.Generation, expires, dir, t.Workspace.Repo, t.Target, t.Latest.Revision)
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *Server) handleCleanup(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req struct {
		archiveRequest
		Confirm bool   `json:"confirm"`
		Proof   string `json:"proof"`
		Expires int64  `json:"expires"`
	}
	w.Header().Set("Cache-Control", "no-store")
	if !readJSON(w, r, &req) {
		return
	}
	s.worktreeMu.Lock()
	defer s.worktreeMu.Unlock()
	t, ok := s.archiveTask(w, r, u, req.archiveRequest)
	if !ok {
		return
	}
	ws := t.Workspace
	checker, supported := s.cfg.Relay.(idleChecker)
	if !supported || t.ArchivedAt == 0 || t.CleanedAt != 0 || !s.canHandoff(u.ID, t) || !s.repositoryMatches(ws) || ws.Target == "" {
		writeErr(w, 409, "请先归档已合并且复测通过的任务，并核对项目配置")
		return
	}
	receipt, err := s.store.MergeReceipt(r.Context(), u.ID, t.ID)
	if err != nil {
		s.internalError(w, err)
		return
	}
	if receipt == nil || receipt.State != "passed" {
		writeErr(w, 409, "还未通过合并后复测")
		return
	}
	work := s.taskWorktree(t.ID, ws)
	valid := func() bool {
		return req.Expires > time.Now().Unix() && hmac.Equal([]byte(req.Proof), []byte(s.cleanupProof(u.ID, t, work.Directory, req.Expires)))
	}
	if req.Confirm && !valid() {
		writeErr(w, 409, "请重新检查任务目录并确认清理")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	runner := s.taskRunner(ws)
	if err = runner.CheckCleanup(ctx, work.Directory, work.Branch, ws.Base, ws.Target, req.Revision); err != nil {
		writeErr(w, 409, err.Error())
		return
	}
	if err = checker.CheckIdle(ctx, t.Lead.Name, t.Lead.Identity, work.Directory); err != nil {
		writeErr(w, 409, err.Error())
		return
	}
	if !req.Confirm {
		expires := time.Now().Add(2 * time.Minute).Unix()
		writeJSON(w, 200, map[string]any{"directory": work.Directory, "branch": work.Branch, "expires": expires, "proof": s.cleanupProof(u.ID, t, work.Directory, expires)})
		return
	}
	if !valid() {
		writeErr(w, 409, "检查已过期，请重新检查")
		return
	}
	if err = s.store.SetCleaning(ctx, u.ID, t.ID, t.Generation, true, false); err != nil {
		s.writeTaskError(w, err)
		return
	}
	// Finish the local operation even if the user locks their phone.
	run, stop := context.WithTimeout(context.Background(), 30*time.Second)
	defer stop()
	removeErr := runner.RemoveWorktree(run, work.Directory)
	save, done := context.WithTimeout(context.Background(), 5*time.Second)
	defer done()
	if err = s.store.SetCleaning(save, u.ID, t.ID, t.Generation, false, removeErr == nil); err != nil {
		s.internalError(w, err)
		return
	}
	if removeErr != nil {
		writeErr(w, 409, "Git 未确认清理完成，请在电脑上核对目录和工作树锁。未使用强制删除。")
		return
	}
	writeJSON(w, 200, map[string]bool{"cleaned": true})
}
