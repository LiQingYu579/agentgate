package server

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/LiQingYu579/agentgate/internal/relay"
	"github.com/LiQingYu579/agentgate/internal/review"
	"github.com/LiQingYu579/agentgate/internal/store"
)

func fixtureRepo(t *testing.T) (string, string, func(string, ...string) (string, error), func(string, ...string) string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(root, "repo")
	if err := os.Mkdir(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	git := func(dir string, args ...string) (string, error) {
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=QA", "-c", "user.email=qa@example.invalid", "-c", "core.hooksPath=/dev/null"}, args...)...)
		output, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(output)), err
	}
	run := func(dir string, args ...string) string {
		t.Helper()
		output, err := git(dir, args...)
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, output)
		}
		return output
	}
	return root, repo, git, run
}

func TestConcurrentTaskWorktreesKeepRevisionsSeparate(t *testing.T) {
	ctx := context.Background()
	root, repo, git, run := fixtureRepo(t)
	run(repo, "init", "-q")
	if err := os.WriteFile(filepath.Join(repo, "same.txt"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run(repo, "add", "same.txt")
	run(repo, "commit", "-qm", "base")
	runner := &review.Runner{Repo: repo}
	base, err := runner.BaseRevision(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{cfg: Config{Reviewer: runner, HandoffSocket: filepath.Join(root, "handoff.sock")}}
	source := &store.TaskWorkspace{Repo: repo, Base: base}
	a := store.Task{ID: 1, Workspace: source}
	b := store.Task{ID: 2, Workspace: source}
	for _, task := range []store.Task{a, b} {
		workspace, err := s.prepareTaskWorktree(ctx, task)
		if err != nil || !workspace.Ready {
			t.Fatalf("prepare workspace %d: %+v %v", task.ID, workspace, err)
		}
		if err := s.verifyTaskRevision(ctx, task, base); err == nil {
			t.Fatal("allowed starting commit as a new delivery")
		}
	}
	result := make(chan error, 2)
	var group sync.WaitGroup
	for i, task := range []store.Task{a, b} {
		group.Add(1)
		go func(i int, task store.Task) {
			defer group.Done()
			dir := s.taskWorktree(task.ID, task.Workspace).Directory
			marker := []string{"alpha", "beta"}[i]
			err := os.WriteFile(filepath.Join(dir, "same.txt"), []byte(marker+"\n"), 0o600)
			if err == nil {
				_, err = git(dir, "commit", "-qam", marker)
			}
			result <- err
		}(i, task)
	}
	group.Wait()
	for i := 0; i < 2; i++ {
		if err := <-result; err != nil {
			t.Fatal(err)
		}
	}
	dirA := s.taskWorktree(a.ID, a.Workspace).Directory
	dirB := s.taskWorktree(b.ID, b.Workspace).Directory
	shaA, shaB := run(dirA, "rev-parse", "HEAD"), run(dirB, "rev-parse", "HEAD")
	for i, task := range []store.Task{a, b} {
		shas := []string{shaA, shaB}
		if err := s.verifyTaskRevision(ctx, task, shas[i]); err != nil {
			t.Fatal(err)
		}
		if err := s.verifyTaskRevision(ctx, task, shas[1-i]); err == nil {
			t.Fatal("accepted another task's commit from shared Git objects")
		}
		if _, err := s.prepareTaskWorktree(ctx, task); err != nil {
			t.Fatal("retry did not reuse workspace:", err)
		}
	}
	if run(repo, "show", "HEAD:same.txt") != "base" ||
		run(dirA, "show", "HEAD:same.txt") != "alpha" || run(dirB, "show", "HEAD:same.txt") != "beta" ||
		run(dirA, "rev-parse", "HEAD^") != base || run(dirB, "rev-parse", "HEAD^") != base {
		t.Fatal("base checkout or task patches changed unexpectedly")
	}
	plan, err := review.ParseCheckPlan(`[["git","diff","--check","HEAD^","HEAD"]]`)
	if err != nil {
		t.Fatal(err)
	}
	for _, sha := range []string{shaA, shaB} {
		commands, failure := runner.RunChecks(ctx, plan, sha)
		if failure != "" || len(commands) != 1 || commands[0].ExitCode != 0 {
			t.Fatalf("pinned check for %s: %v %s", sha, commands, failure)
		}
	}
	run(dirA, "checkout", "--detach", shaB)
	if err := s.verifyTaskRevision(ctx, a, shaB); err == nil {
		t.Fatal("accepted a detached branch from another task")
	}
}

func TestProjectPreviewIsPinnedAndReadOnly(t *testing.T) {
	ctx := context.Background()
	root, repo, _, run := fixtureRepo(t)
	run(repo, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "冲突 文件.txt"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run(repo, "add", "冲突 文件.txt")
	run(repo, "commit", "-qm", "base")

	primary := filepath.Join(root, "primary")
	run(repo, "clone", "-q", repo, primary)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	main := &review.Runner{Repo: primary, Codex: exe}
	plan, _ := review.ParseCheckPlan(`[["git","status"]]`)
	raw, _ := json.Marshal([]map[string]any{{"repo": repo, "name": "练习", "checks": [][]string{{"git", "diff", "--check", "HEAD^", "HEAD"}}}})
	extras, err := ParseProjects(string(raw), main, plan)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = ParseProjects(string(raw), extras[0].Runner, plan); err == nil {
		t.Fatal("accepted duplicate repo")
	}
	e := newEnv(t)
	s := e.srv
	s.cfg.Reviewer = main
	s.cfg.Projects = extras
	s.cfg.ReviewOwner, s.cfg.RelayOwner, s.cfg.RelayHost = 1, 1, 1
	s.cfg.HandoffPlan = plan
	s.cfg.HandoffSocket = filepath.Join(root, "handoff.sock")
	s.cfg.Relay = &relay.Local{TmuxSocket: filepath.Join(root, "missing")}
	if code, _ := e.do(t, "POST", "/api/setup", map[string]string{"token": s.NewSetupToken(), "username": "owner", "password": "owner-demo-password"}, true); code != 200 {
		t.Fatal(code)
	}
	if code, _ := e.do(t, "POST", "/api/hosts", map[string]string{"name": "test", "address": "localhost", "username": "ubuntu", "auth_type": "password", "password": "test"}, true); code != 201 {
		t.Fatal(code)
	}
	r := extras[0].Runner
	base := run(repo, "rev-parse", "HEAD")
	ws := &store.TaskWorkspace{Repo: r.Repo, Base: base, Target: "main"}
	if s.selectedRunner(s.selection(ws)) != r || s.selectedRunner(LaunchSelection{ProjectID: repo, Target: "main", Base: base}) != nil {
		t.Fatal("project selection failed")
	}
	id, err := e.store.CreateTaskWithWorkspace(ctx, 1, 1, "practice", store.TaskSession{Name: "lead", Identity: "1"}, store.TaskSession{}, ws)
	if err != nil || id != 1 {
		t.Fatal(id, err)
	}
	work, err := s.prepareTaskWorktree(ctx, store.Task{ID: id, Workspace: ws})
	if err != nil {
		t.Fatal(err)
	}
	write := func(dir, text string) {
		if err := os.WriteFile(filepath.Join(dir, "冲突 文件.txt"), []byte(text+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(work.Directory, "lead")
	run(work.Directory, "commit", "-qam", "lead")
	revision := run(work.Directory, "rev-parse", "HEAD")
	for _, target := range []string{"HEAD", "main~1", "--help", work.Branch, "missing"} {
		if _, err := r.Target(ctx, target); err == nil {
			t.Fatal("accepted target", target)
		}
	}
	ev, err := e.store.AppendTaskEvent(ctx, 1, id, 0, store.TaskEvent{Kind: "submit", Revision: revision, Note: "test"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	preview := func(code int) map[string]any {
		got, body := e.do(t, "POST", "/api/tasks/1/merge-preview", map[string]any{"event": ev.ID, "revision": revision}, true)
		if got != code {
			t.Fatalf("expected %d got %d %v", code, got, body)
		}
		return body
	}
	first := preview(200)
	if first["moved"] != false || first["dirty"] != false || first["task_dirty"] != false || len(first["conflicts"].([]any)) != 0 {
		t.Fatal(first)
	}
	run(repo, "branch", "alternate")
	run(repo, "switch", "-q", "alternate")
	write(repo, "another branch")
	run(repo, "commit", "-qam", "other")
	if selected, err := r.Target(ctx, "main"); err != nil || selected != base {
		t.Fatal("wrong base for unselected HEAD", selected, err)
	}
	if checks, reason := r.RunChecks(ctx, extras[0].Plan, revision); reason != "" || len(checks) != 1 || checks[0].Command != "git diff --check HEAD^ HEAD" {
		t.Fatal("wrong project checks", checks, reason)
	}
	run(repo, "switch", "-q", "main")
	write(repo, "target")
	run(repo, "commit", "-qam", "diverge")
	if _, err := s.selection(ws).startCommit(ctx, r); err == nil {
		t.Fatal("stale branch accepted")
	}
	write(repo, "unsaved")
	run(repo, "add", "-u")
	write(work.Directory, "unsaved task")
	snapshot := func() string {
		return run(repo, "show-ref") + run(repo, "diff", "--cached") + run(work.Directory, "diff") + run(repo, "count-objects", "-v") + run(repo, "worktree", "list")
	}
	before := snapshot()
	result := preview(200)
	if result["moved"] != true || result["dirty"] != true || result["task_dirty"] != true || result["conflicts"].([]any)[0] != "冲突 文件.txt" {
		t.Fatal(result)
	}
	if before != snapshot() {
		t.Fatal("preview modified refs, objects, index or worktree")
	}
	approved, err := e.store.AppendTaskEvent(ctx, 1, id, ev.ID, store.TaskEvent{Kind: "approved"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	preview(409)
	ev = approved
	preview(200)
	s.cfg.Projects = nil
	preview(409)
	s.cfg.Projects = extras
	run(work.Directory, "commit", "-qam", "new head")
	preview(409)
}
