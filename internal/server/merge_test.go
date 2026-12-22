package server

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/LiQingYu579/agentgate/internal/relay"
	"github.com/LiQingYu579/agentgate/internal/review"
	"github.com/LiQingYu579/agentgate/internal/store"
)

type archiveRelay struct {
	*relay.Local
	busy bool
}

func (a *archiveRelay) CheckIdle(context.Context, string, string, string) error {
	if a.busy {
		return errors.New("busy")
	}
	return nil
}

func TestConfirmedMerge(t *testing.T) {
	for _, mode := range []string{"checked-out", "other-branch", "unverified", "interrupted"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			root, repo, _, run := fixtureRepo(t)
			run(repo, "init", "-q", "-b", "main")
			run(repo, "config", "core.autocrlf", "false")
			write := func(dir, name, text string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name), []byte(text+"\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			write(repo, "marker", "base")
			write(repo, ".gitignore", "local.txt")
			run(repo, "add", ".")
			run(repo, "commit", "-qm", "base")
			base := run(repo, "rev-parse", "HEAD")
			if mode == "other-branch" {
				run(repo, "switch", "-qc", "other")
			}
			e := newEnv(t)
			s := e.srv
			s.cfg.Reviewer = &review.Runner{Repo: repo}
			s.cfg.HandoffPlan, _ = review.ParseCheckPlan(`[["git","diff","--check","HEAD^","HEAD"]]`)
			s.cfg.ReviewOwner, s.cfg.RelayOwner, s.cfg.RelayHost = 1, 1, 1
			s.cfg.HandoffSocket = filepath.Join(root, "handoff.sock")
			s.cfg.Relay = &relay.Local{TmuxSocket: filepath.Join(root, "none")}
			post := func(path string, body any, code int) map[string]any {
				t.Helper()
				got, data := e.do(t, "POST", "/api/"+path, body, true)
				if got != code {
					t.Fatalf("%s expected %d got %d %v", path, code, got, data)
				}
				return data
			}
			post("setup", map[string]string{"token": s.NewSetupToken(), "username": "owner", "password": "test-demo-password"}, 200)
			post("hosts", map[string]string{"name": "qa", "address": "localhost", "username": "ubuntu", "auth_type": "password", "password": "fixture"}, 201)
			ws := &store.TaskWorkspace{Repo: repo, Target: "main", Base: base}
			id, err := s.store.CreateTaskWithLaunch(ctx, 1, 1, "demo", store.TaskSession{Name: "lead", Identity: "1"}, store.TaskSession{}, ws, &store.Launch{Key: "demo", ReviewAgent: "manual"})
			if err != nil {
				t.Fatal(err)
			}
			w, err := s.prepareTaskWorktree(ctx, store.Task{ID: id, Workspace: ws})
			if err != nil {
				t.Fatal(err)
			}
			write(w.Directory, "marker", "lead")
			write(w.Directory, "local.txt", "tracked")
			run(w.Directory, "add", "-f", "local.txt")
			run(w.Directory, "commit", "-qam", "lead")
			rev := run(w.Directory, "rev-parse", "HEAD")
			if mode == "unverified" {
				if _, err = e.store.AppendTaskEvent(ctx, 1, id, 0, store.TaskEvent{Kind: "submit", Revision: rev, Note: "demo"}, "", ""); err != nil {
					t.Fatal(err)
				}
			} else {
				if _, err = e.store.QueueHandoff(ctx, 1, 1, id, 0, repo, rev); err != nil {
					t.Fatal(err)
				}
				job, err := e.store.ClaimHandoff(ctx, 1, 1, repo)
				if err != nil {
					t.Fatal(err)
				}
				cmds, issue := s.cfg.Reviewer.RunChecks(ctx, s.cfg.HandoffPlan, rev)
				if err = e.store.FinishHandoff(ctx, 1, 1, repo, job, cmds, issue); err != nil || issue != "" {
					t.Fatal(err, issue)
				}
			}
			req := map[string]any{"event": 1, "revision": rev}
			const path = "tasks/1/merge"
			if post(path+"-preview", req, 200)["proof"] != nil {
				t.Fatal("offered before approval")
			}
			post(path, req, 409)
			approved, err := e.store.AppendTaskEvent(ctx, 1, id, 1, store.TaskEvent{Kind: "approved"}, "", "")
			if err != nil {
				t.Fatal(err)
			}
			req["event"] = approved.ID
			offer := post(path+"-preview", req, 200)
			if mode == "unverified" {
				post("tasks/1/archive", map[string]any{"event": approved.ID, "revision": rev, "archive": true}, 409)
				if offer["proof"] != nil || offer["blocked"] == nil {
					t.Fatal(offer)
				}
				return
			}
			if offer["proof"] == nil {
				t.Fatal(offer)
			}
			for _, key := range []string{"proof", "expires", "target", "head"} {
				req[key] = offer[key]
			}
			post(path, req, 409)
			req["confirm"] = true
			for k, v := range map[string]any{"event": 1, "proof": "invalid", "expires": 1, "target": "other", "head": rev, "revision": base} {
				old := req[k]
				req[k] = v
				post(path, req, 409)
				req[k] = old
			}
			if mode == "interrupted" {
				task, _ := e.store.GetTask(ctx, 1, id)
				ok, err := e.store.EligibleMerge(ctx, 1, 1, task, true)
				if err != nil || !ok {
					t.Fatal(err)
				}
				if err = e.store.RecoverMerges(ctx, 1, 1, []string{repo}); err != nil {
					t.Fatal(err)
				}
				m, err := e.store.MergeReceipt(ctx, 1, id)
				if err != nil || m == nil || m.State != "unknown" {
					t.Fatal(m, err)
				}
				post(path, req, 409)
				return
			}
			write(w.Directory, "marker", "unsaved")
			post(path, req, 409)
			run(w.Directory, "restore", "marker")
			if mode == "checked-out" {
				write(repo, "marker", "unsaved")
				post(path, req, 409)
				run(repo, "restore", "marker")
				write(repo, "local.txt", "precious")
				post(path, req, 409)
				if value, _ := os.ReadFile(filepath.Join(repo, "local.txt")); string(value) != "precious\n" {
					t.Fatal("overwrote ignored file")
				}
				if err = os.Remove(filepath.Join(repo, "local.txt")); err != nil {
					t.Fatal(err)
				}
			} else {
				run(repo, "commit", "--allow-empty", "-qm", "other")
				run(repo, "branch", "-f", "main", "HEAD")
				post(path, req, 409)
				run(repo, "branch", "-f", "main", base)
			}
			if run(repo, "rev-parse", "main") != base {
				t.Fatal("unexpected write")
			}
			post(path, req, 202)
			post(path, req, 409)
			if run(repo, "rev-parse", "main") != rev || run(repo, "status", "--porcelain") != "" {
				t.Fatal("unexpected checkout")
			}
			if mode == "other-branch" && run(repo, "branch", "--show-current") != "other" {
				t.Fatal("switched unrelated branch")
			}
			if mode == "other-branch" {
				s.cfg.HandoffPlan, _ = review.ParseCheckPlan(`[["git","rev-parse","--verify","absent-branch"]]`)
			}
			worker, stop := context.WithCancel(ctx)
			done := make(chan struct{})
			go func() { defer close(done); s.RunHandoffs(worker) }()
			defer func() { stop(); <-done }()
			expected := "passed"
			if mode == "other-branch" {
				expected = "failed"
			}
			for until := time.Now().Add(12 * time.Second); time.Now().Before(until); {
				m, err := e.store.MergeReceipt(ctx, 1, id)
				if err != nil || m == nil {
					t.Fatal(m, err)
				}
				if m.State == expected {
					if len(m.Commands) != 1 || (m.Commands[0].ExitCode == 0) != (expected == "passed") || run(repo, "rev-parse", "main") != rev {
						t.Fatal(m)
					}
					tasks, err := e.store.ListTasks(ctx, 1)
					if err != nil || len(tasks) != 1 || tasks[0].MergeState != expected {
						t.Fatal(tasks, err)
					}
					const archive = "tasks/1/archive"
					const cleanup = "tasks/1/cleanup"
					action := map[string]any{"event": approved.ID, "revision": rev, "version": 0, "archive": true}
					if expected == "failed" {
						post(archive, action, 409)
						return
					}
					post(cleanup, map[string]any{"event": approved.ID, "revision": rev}, 409)
					if err := e.store.SetArchived(ctx, 2, id, approved.ID, 0, true); !errors.Is(err, store.ErrTaskConflict) {
						t.Fatal("wrong owner", err)
					}
					post(archive, action, 200)
					post(archive, action, 409)
					tasks, err = e.store.ListTasks(ctx, 1)
					if err != nil || tasks[0].ArchivedAt == 0 || tasks[0].Generation != 1 {
						t.Fatal(tasks, err)
					}
					guard := &archiveRelay{Local: &relay.Local{}, busy: true}
					s.cfg.Relay = guard
					check := map[string]any{"event": approved.ID, "revision": rev, "version": 1}
					post(cleanup, check, 409)
					guard.busy = false
					probe := post(cleanup, check, 200)
					check["confirm"] = true
					post(cleanup, check, 409)
					check["proof"], check["expires"] = probe["proof"], probe["expires"]
					action["version"], action["archive"] = 1, false
					post(archive, action, 200)
					action["version"], action["archive"] = 2, true
					post(archive, action, 200)
					check["version"] = 3
					post(cleanup, check, 409)
					check["confirm"] = false
					probe = post(cleanup, check, 200)
					check["proof"], check["expires"], check["confirm"] = probe["proof"], probe["expires"], true
					guard.busy = true
					post(cleanup, check, 409)
					guard.busy = false
					for _, name := range []string{"marker", "notes", "ignored.tmp"} {
						if name == "ignored.tmp" {
							run(repo, "config", "core.excludesfile", filepath.Join(root, "ignore"))
							write(root, "ignore", "ignored.tmp")
						}
						write(w.Directory, name, "keep")
						post(cleanup, check, 409)
						if got, err := os.ReadFile(filepath.Join(w.Directory, name)); err != nil || string(got) != "keep\n" {
							t.Fatal("lost file", err)
						}
						if name == "marker" {
							run(w.Directory, "restore", "marker")
						} else if err := os.Remove(filepath.Join(w.Directory, name)); err != nil {
							t.Fatal(err)
						}
					}
					run(repo, "worktree", "lock", w.Directory)
					post(cleanup, check, 409)
					run(repo, "worktree", "unlock", w.Directory)
					post(cleanup, check, 200)
					post(cleanup, check, 409)
					if _, err := os.Lstat(w.Directory); !os.IsNotExist(err) || run(repo, "rev-parse", w.Branch) != rev || run(repo, "rev-parse", "main") != rev {
						t.Fatal("directory or refs", err)
					}
					action["version"], action["archive"] = 3, false
					post(archive, action, 200)
					final, err := e.store.GetTask(ctx, 1, id)
					history, herr := e.store.TaskHistory(ctx, 1, id)
					if err != nil || herr != nil || len(history) != 2 || final.CleanedAt == 0 || final.ArchivedAt != 0 || final.Cleaning {
						t.Fatal(final, err, herr)
					}
					return
				}
				time.Sleep(100 * time.Millisecond)
			}
			t.Fatal("missing retest result")
		})
	}
}
