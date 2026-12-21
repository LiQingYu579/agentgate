package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

func TestReworkGates(t *testing.T) {
	for _, mode := range []string{"twice", "once", "disabled", "stop", "stale", "unknown", "manual-submit", "unverified", "pass", "failed", "no-evidence", "open-item"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			s := openTest(t)
			must := func(e error) {
				t.Helper()
				if e != nil {
					t.Fatal(e)
				}
			}
			u, err := s.CreateUser(ctx, "owner", "hash")
			must(err)
			host, err := s.CreateHost(ctx, &Host{UserID: u, Name: "vm", Address: "localhost", Port: 22, Username: "ubuntu", AuthType: "password"}, func(int64) ([]byte, error) { return []byte("sealed"), nil })
			must(err)
			const repo = "/project"
			limit := 2
			if mode == "disabled" {
				limit = 0
			}
			if mode == "once" {
				limit = 1
			}
			l := Launch{Key: "test", ReviewAgent: "codex", ReworkLimit: limit}
			id, err := s.CreateTaskWithLaunch(ctx, u, host, "demo", TaskSession{Name: "lead", Identity: "1"}, TaskSession{}, &TaskWorkspace{Repo: repo, Base: "base"}, &l)
			must(err)
			_, err = s.QueueDispatch(ctx, u, host, id, "thread", repo, "original")
			must(err)
			_, err = s.db.Exec("UPDATE task_dispatches SET state='sent' WHERE task_id=?", id)
			must(err)
			var after int64
			for round := 0; round <= limit; round++ {
				rev := fmt.Sprint(round)
				if mode == "manual-submit" {
					_, err = s.AppendTaskEvent(ctx, u, id, 0, TaskEvent{Kind: "submit", Revision: rev, Note: "manual"}, repo, "")
					must(err)
				} else {
					var responses []ReviewResponse
					if round > 0 && mode == "open-item" {
						responses = []ReviewResponse{{ItemID: 1, Status: "addressed", Note: "done"}}
					}
					_, err = s.QueueHandoff(ctx, u, host, id, after, repo, rev, responses...)
					must(err)
					h, err := s.ClaimHandoff(ctx, u, host, repo)
					must(err)
					must(s.FinishHandoff(ctx, u, host, repo, h, []ReviewCommand{{Command: "test"}}, ""))
				}
				j, err := s.ClaimReview(ctx, u, repo)
				must(err)
				if j.Requirement != "original" || (round > 0 && j.PriorFeedback != "fix") {
					t.Fatal(j)
				}
				r := TaskReview{State: "completed", Verdict: "changes", Reason: "fix", Commands: []ReviewCommand{{Command: "diff"}}}
				switch mode {
				case "stop":
					if !errors.Is(s.StopRework(ctx, u+1, id), ErrNotFound) {
						t.Fatal("wrong owner")
					}
					must(s.StopRework(ctx, u, id))
				case "stale":
					_, err = s.AppendTaskEvent(ctx, u, id, j.SubmissionID, TaskEvent{Kind: "approved"}, "", "")
					must(err)
				case "pass", "unverified":
					r.Verdict = mode
				case "failed":
					r.State = "failed"
				case "no-evidence":
					r.Commands = nil
				case "open-item":
					if round == 0 {
						e, err := s.AppendTaskEvent(ctx, u, id, j.SubmissionID, TaskEvent{Kind: "changes_requested", Note: "fix", Comments: []ReviewComment{{Body: "fix", Revision: rev, Path: "test", Line: 1, Side: "submission"}}}, "", "")
						must(err)
						after = e.ID
						must(s.FinishReview(ctx, j.SubmissionID, r))
						continue
					}
				}
				for range 2 {
					must(s.CompleteReview(ctx, u, host, repo, j, r))
				}
				task, err := s.GetTask(ctx, u, id)
				must(err)
				if mode == "stale" {
					if task.Latest.Kind != "approved" {
						t.Fatal(task)
					}
					break
				}
				if round == limit || (mode != "once" && mode != "twice" && !(mode == "unknown" && round == 0)) {
					if task.Latest.Kind != "submit" {
						t.Fatal("unexpected automatic rework", task)
					}
					break
				}
				hist, err := s.TaskHistory(ctx, u, id)
				must(err)
				if task.ReworkUsed != round+1 || task.Latest.Kind != "changes_requested" || hist[1].Review.ReturnEvent != hist[0].ID || hist[1].Review.Verdict != "changes" {
					t.Fatal(task, hist)
				}
				after = task.Latest.ID
				d, err := s.NextDelivery(ctx, u, host)
				must(err)
				if d.Thread != "thread" || !d.Automatic || d.Revision != rev || d.Note != "fix" {
					t.Fatal(d)
				}
				state := "sent"
				if mode == "unknown" {
					state = "unknown"
				}
				ok, err := s.SetDelivery(ctx, d, "pending", state, "", "")
				must(err)
				if !ok {
					t.Fatal("receipt")
				}
			}
		})
	}
}
