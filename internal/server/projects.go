package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/LiQingYu579/agentgate/internal/review"
	"github.com/LiQingYu579/agentgate/internal/store"
)

type Project struct {
	Name   string
	Runner *review.Runner
	Plan   *review.CheckPlan
}

func (p Project) id() string {
	sum := sha256.Sum256([]byte(p.Runner.Repo))
	return hex.EncodeToString(sum[:])
}

// Only the administrator supplies filesystem paths and check commands.
func ParseProjects(raw string, primary *review.Runner, plan *review.CheckPlan) ([]Project, error) {
	if raw == "" {
		return nil, nil
	}
	var entries []struct {
		Name   string          `json:"name"`
		Repo   string          `json:"repo"`
		Checks json.RawMessage `json:"checks"`
	}
	if primary == nil || plan == nil || json.Unmarshal([]byte(raw), &entries) != nil || entries == nil || len(entries) > 16 {
		return nil, errors.New("AG_PROJECTS 需要启用自动交付并提供最多 16 个附加项目的 JSON 数组")
	}
	names := map[string]bool{filepath.Base(primary.Repo): true}
	repos := map[string]bool{primary.Repo: true}
	var result []Project
	for _, entry := range entries {
		name := strings.TrimSpace(entry.Name)
		runner, err := review.New(entry.Repo, primary.Codex)
		checks, e := review.ParseCheckPlan(string(entry.Checks))
		if name == "" || utf8.RuneCountInString(name) > 80 || strings.IndexFunc(name, unicode.IsControl) >= 0 || names[name] || err != nil || repos[runner.Repo] || e != nil {
			return nil, errors.New("请核对 AG_PROJECTS，每个项目需要独立的名称、Git 根目录和自测命令")
		}
		names[name], repos[runner.Repo] = true, true
		result = append(result, Project{name, runner, checks})
	}
	return result, nil
}

func (s *Server) projects() []Project {
	if s.cfg.Reviewer == nil {
		return nil
	}
	return append([]Project{{filepath.Base(s.cfg.Reviewer.Repo), s.cfg.Reviewer, s.cfg.HandoffPlan}}, s.cfg.Projects...)
}

func (s *Server) repoPaths() []string {
	var paths []string
	for _, p := range s.projects() {
		paths = append(paths, p.Runner.Repo)
	}
	return paths
}

func (s *Server) repoProject(repo string) Project {
	for _, p := range s.projects() {
		if p.Runner.Repo == repo {
			return p
		}
	}
	return Project{}
}

func (s *Server) taskRunner(ws *store.TaskWorkspace) *review.Runner {
	if ws == nil {
		return s.cfg.Reviewer
	}
	return s.repoProject(ws.Repo).Runner
}

func (s *Server) labelProject(t *store.Task) {
	if t.Workspace != nil {
		t.Project = s.repoProject(t.Workspace.Repo).Name
		if t.Project == "" {
			t.Project = "原项目不可用"
		}
	}
}

type LaunchSelection struct {
	ProjectID string `json:"project_id,omitempty"`
	Target    string `json:"target,omitempty"`
	Base      string `json:"base,omitempty"`
}

type pendingLaunch struct {
	store.Launch
	LaunchSelection
}

func (s *Server) selection(ws *store.TaskWorkspace) LaunchSelection {
	if ws == nil || ws.Target == "" {
		return LaunchSelection{}
	}
	p := s.repoProject(ws.Repo)
	if p.Runner == nil {
		return LaunchSelection{}
	}
	return LaunchSelection{p.id(), ws.Target, ws.Base}
}

func (s *Server) selectedRunner(sel LaunchSelection) *review.Runner {
	// Clients predating project selection use the primary checkout.
	if sel == (LaunchSelection{}) {
		return s.cfg.Reviewer
	}
	if sel.Target != "" && gitRevision.MatchString(sel.Base) {
		for _, p := range s.projects() {
			if p.id() == sel.ProjectID {
				return p.Runner
			}
		}
	}
	return nil
}

func (sel LaunchSelection) startCommit(ctx context.Context, r *review.Runner) (string, error) {
	if sel.Target == "" {
		return r.BaseRevision(ctx)
	}
	head, err := r.Target(ctx, sel.Target)
	if err != nil {
		return "", err
	}
	if head != sel.Base {
		return "", errors.New("目标分支已更新，请刷新后重新选择")
	}
	return head, nil
}

func (s *Server) handleMergePreview(w http.ResponseWriter, r *http.Request, u *store.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct {
		Event    int64  `json:"event"`
		Revision string `json:"revision"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	current := func(t store.Task) bool {
		return t.Latest != nil && t.Latest.ID == req.Event && t.Latest.Revision == req.Revision && (t.Latest.Kind == "submit" || t.Latest.Kind == "approved")
	}
	t, err := s.store.GetTask(ctx, u.ID, id)
	if err != nil {
		s.writeTaskError(w, err)
		return
	}
	ws := t.Workspace
	if !current(t) || !s.canHandoff(u.ID, t) || ws == nil || ws.Target == "" || !s.repositoryMatches(ws) {
		writeErr(w, 409, "当前交付或项目不可预演，请刷新后核对目标分支和提交号")
		return
	}
	work := s.taskWorktree(t.ID, ws)
	result, err := s.taskRunner(ws).PreviewMerge(ctx, work.Directory, work.Branch, ws.Base, ws.Target, req.Revision)
	if err != nil {
		writeErr(w, 409, err.Error())
		return
	}
	latest, err := s.store.GetTask(ctx, u.ID, id)
	if err != nil || !current(latest) {
		writeErr(w, 409, "交付已变化，请刷新后重新预演")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	offer := mergeOffer{Preview: result}
	if latest.Latest.Kind == "approved" {
		eligible, err := s.store.EligibleMerge(ctx, u.ID, s.cfg.RelayHost, latest, false)
		if err != nil {
			s.internalError(w, err)
			return
		}
		switch {
		case !eligible:
			offer.Blocked = "已受理合并或缺少这次交付的网关自测记录，请核对后在电脑上处理。"
		case result.Moved:
			offer.Blocked = "目标已偏离任务起点。请基于最新目标重新交付并评审。"
		case result.Dirty || result.TaskDirty || len(result.Conflicts) > 0:
			offer.Blocked = "请先处理工作区改动或冲突，再重新预演。"
		default:
			offer.Expires = time.Now().Add(5 * time.Minute).Unix()
			offer.Proof = s.mergeProof(u.ID, latest, offer.Expires)
		}
	}
	writeJSON(w, 200, offer)
}
