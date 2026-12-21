package store

import (
	"context"
	"errors"
	"testing"
)

func TestReviewerPersistsAcrossHandoffs(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	owner, err := s.CreateUser(ctx, "owner", "hash")
	if err != nil {
		t.Fatal(err)
	}
	host, err := s.CreateHost(ctx, &Host{UserID: owner, Name: "vm", Address: "localhost", Port: 22, Username: "ubuntu", AuthType: "password"}, func(int64) ([]byte, error) { return []byte("sealed"), nil })
	if err != nil {
		t.Fatal(err)
	}
	const repo = "/repo"
	for _, mode := range []string{"manual", "codex", "claude", ""} {
		l := Launch{Key: "test" + mode, Model: "first", Effort: "low", ReviewAgent: mode}
		if mode == "codex" {
			l.ReviewModel = "other"
			l.ReviewEffort = "high"
		}
		id, err := s.CreateTaskWithLaunch(ctx, owner, host, "demo", TaskSession{Name: "lead", Identity: "1"}, TaskSession{}, &TaskWorkspace{Repo: repo, Base: "base"}, &l)
		if err != nil {
			t.Fatal(err)
		}
		var after int64
		for _, rev := range []string{"one", "two"} {
			if mode == "manual" {
				_, err = s.AppendTaskEvent(ctx, owner, id, after, TaskEvent{Kind: "submit", Revision: rev, Note: "wrong mode"}, repo, "")
				if !errors.Is(err, ErrTaskConflict) {
					t.Fatal("manual task accepted auto-review", err)
				}
			}
			if _, err = s.QueueHandoff(ctx, owner, host, id, after, repo, rev); err != nil {
				t.Fatal(err)
			}
			h, err := s.ClaimHandoff(ctx, owner, host, repo)
			if err != nil {
				t.Fatal(err)
			}
			if err = s.FinishHandoff(ctx, owner, host, repo, h, []ReviewCommand{{Command: "test"}}, ""); err != nil {
				t.Fatal(err)
			}
			job, err := s.ClaimReview(ctx, owner, repo)
			if mode == "manual" {
				if !errors.Is(err, ErrNotFound) {
					t.Fatal("unexpected review", job, err)
				}
			} else {
				if err != nil || job.Revision != rev || job.ReviewAgent != mode || job.ReviewModel != l.ReviewModel || job.ReviewEffort != l.ReviewEffort {
					t.Fatal(job, err)
				}
				if err = s.FinishReview(ctx, job.SubmissionID, TaskReview{State: "completed", Result: "checked"}); err != nil {
					t.Fatal(err)
				}
			}
			task, err := s.GetTask(ctx, owner, id)
			if err != nil || task.Latest == nil || task.Latest.Revision != rev {
				t.Fatal(task, err)
			}
			event, err := s.AppendTaskEvent(ctx, owner, id, task.Latest.ID, TaskEvent{Kind: "changes_requested", Note: "retry"}, "", "")
			if err != nil {
				t.Fatal(err)
			}
			after = event.ID
		}
	}
}
