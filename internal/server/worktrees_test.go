package server

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/LiQingYu579/agentgate/internal/review"
	"github.com/LiQingYu579/agentgate/internal/store"
)

func TestConcurrentTaskWorktreesKeepRevisionsSeparate(t *testing.T) {
	ctx := context.Background()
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
