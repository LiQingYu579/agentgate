package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/LiQingYu579/agentgate/internal/sshx"
	"github.com/LiQingYu579/agentgate/internal/store"
)

type handoffPeer struct {
	pid int
	uid uint32
}

type handoffPeerKey struct{}

func (s *Server) canHandoff(owner int64, task store.Task) bool {
	return s.cfg.HandoffPlan != nil && s.cfg.Reviewer != nil && owner == s.cfg.ReviewOwner && s.canRelay(owner, task)
}

func (s *Server) handoffProof(id, after int64, identity string, workspace *store.TaskWorkspace) []byte {
	repo := s.cfg.Reviewer.Repo
	if workspace != nil {
		repo = workspace.Repo
	}
	mac := hmac.New(sha256.New, s.cfg.HandoffKey)
	fmt.Fprintf(mac, "%d\n%d\n%d\n%d\n%s\n%s", s.cfg.ReviewOwner, s.cfg.RelayHost, id, after, identity, repo)
	if workspace != nil {
		fmt.Fprintf(mac, "\n%s\n%s", s.taskWorktree(id, workspace).Directory, workspace.Base)
	}
	return mac.Sum(nil)
}

func (s *Server) handoffCommand(id, after int64, identity string, workspace *store.TaskWorkspace) string {
	proof := base64.RawURLEncoding.EncodeToString(s.handoffProof(id, after, identity, workspace))
	dir := s.cfg.Reviewer.Repo
	if worktree := s.taskWorktree(id, workspace); worktree != nil {
		dir = worktree.Directory
	}
	return fmt.Sprintf("cd %s && %s handoff --socket %s --task %d --after %d --proof %s", sshx.QuoteShell(dir),
		sshx.QuoteShell(s.cfg.HandoffBinary), sshx.QuoteShell(s.cfg.HandoffSocket), id, after, proof)
}

func (s *Server) handleHandoff(w http.ResponseWriter, r *http.Request) {
	peer, _ := r.Context().Value(handoffPeerKey{}).(handoffPeer)
	if peer.pid <= 1 || int(peer.uid) != os.Getuid() {
		writeErr(w, http.StatusForbidden, "仅允许本机主做 Codex 交付")
		return
	}
	var req struct {
		Task      int64                  `json:"task"`
		After     int64                  `json:"after"`
		Repo      string                 `json:"repo"`
		Revision  string                 `json:"revision"`
		Proof     string                 `json:"proof"`
		Responses []store.ReviewResponse `json:"responses"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.Task <= 0 || req.After < 0 || !gitRevision.MatchString(req.Revision) ||
		!filepath.IsAbs(req.Repo) {
		writeErr(w, http.StatusBadRequest, "请在该任务配置的评审仓库内交付一个本地提交")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	task, err := s.store.GetTask(ctx, s.cfg.ReviewOwner, req.Task)
	if err != nil {
		s.writeTaskError(w, err)
		return
	}
	if !s.canHandoff(s.cfg.ReviewOwner, task) {
		writeErr(w, http.StatusForbidden, "当前任务未启用主做自动交付")
		return
	}
	dir := s.cfg.Reviewer.Repo
	if workspace := s.taskWorktree(task.ID, task.Workspace); workspace != nil {
		dir = workspace.Directory
	}
	if filepath.Clean(req.Repo) != dir {
		writeErr(w, http.StatusConflict, "请在此任务自己的 Git 工作目录交付")
		return
	}
	proof, err := base64.RawURLEncoding.DecodeString(req.Proof)
	if err != nil || !hmac.Equal(proof, s.handoffProof(task.ID, req.After, task.Lead.Identity, task.Workspace)) {
		writeErr(w, http.StatusForbidden, "交付凭证无效，请使用该任务当前提供的命令")
		return
	}
	if _, err := s.cfg.Relay.ResolveBound(ctx, task.Lead.Name, task.Lead.Identity, task.ChatThread); err != nil {
		writeErr(w, http.StatusConflict, "请让原主做 Codex 接回任务绑定的终端")
		return
	}
	if err := s.verifyTaskRevision(ctx, task, req.Revision); err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	for i := range req.Responses {
		response := &req.Responses[i]
		response.Note = strings.TrimSpace(response.Note)
		if response.ItemID < 1 || utf8.RuneCountInString(response.Note) > 600 {
			writeErr(w, http.StatusBadRequest, "逐条回应用有效意见编号，说明最多 600 字")
			return
		}
	}
	id, err := s.store.QueueHandoff(ctx, s.cfg.ReviewOwner, s.cfg.RelayHost, task.ID, req.After, s.taskRunner(task.Workspace).Repo, req.Revision, req.Responses...)
	if err != nil {
		s.writeTaskError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]int64{"id": id})
}

func (s *Server) RunHandoffs(ctx context.Context) {
	repos := s.repoPaths()
	owner, host := s.cfg.ReviewOwner, s.cfg.RelayHost
	if err := s.store.RecoverMerges(ctx, owner, host, repos); err != nil {
		s.log.Printf("无法恢复合并复测队列 %v", err)
		return
	}
	if err := s.store.ResetInterruptedHandoffs(ctx, owner, host, repos...); err != nil {
		s.log.Printf("无法恢复主做自测队列: %v", err)
		return
	}
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		job, err := s.store.ClaimMergeCheck(ctx, owner, host, repos)
		retest := err == nil
		if errors.Is(err, store.ErrNotFound) {
			job, err = s.store.ClaimHandoff(ctx, owner, host, repos...)
		}
		if err == nil {
			deadline, cancel := context.WithTimeout(ctx, 5*time.Minute)
			project := s.repoProject(job.Repo)
			commands, failure := project.Runner.RunChecks(deadline, project.Plan, job.Revision)
			cancel()
			save, stop := context.WithTimeout(context.Background(), 5*time.Second)
			if retest {
				if err := s.store.FinishMergeCheck(save, job.ID, commands, failure); err != nil {
					s.log.Printf("无法保存合并复测 %d %v", job.ID, err)
				}
			} else if err := s.store.FinishHandoff(save, owner, host, job.Repo, job, commands, failure); err != nil {
				s.log.Printf("无法保存主做自测 %d: %v", job.ID, err)
			}
			stop()
			continue
		}
		if !errors.Is(err, store.ErrNotFound) && ctx.Err() == nil {
			s.log.Printf("无法读取主做自测队列: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
