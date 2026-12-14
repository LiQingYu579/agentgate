package store

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestReviewItemsRequireCurrentResponsesAndHumanConfirmation(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	owner, err := s.CreateUser(ctx, "owner", "hash")
	if err != nil {
		t.Fatal(err)
	}
	host, err := s.CreateHost(ctx, &Host{UserID: owner, Name: "host", Address: "localhost", Port: 22,
		Username: "test", AuthType: "password"}, func(int64) ([]byte, error) { return []byte("secret"), nil })
	if err != nil {
		t.Fatal(err)
	}
	task, err := s.CreateTask(ctx, owner, host, "review task", TaskSession{}, TaskSession{})
	if err != nil {
		t.Fatal(err)
	}
	revision := strings.Repeat("a", 40)
	second := strings.Repeat("b", 40)
	first, err := s.AppendTaskEvent(ctx, owner, task, 0, TaskEvent{Kind: "submit", Revision: revision}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	feedback, err := s.AppendTaskEvent(ctx, owner, task, first.ID, TaskEvent{Kind: "changes_requested", Comments: []ReviewComment{
		{Path: "code.txt", Line: 1, Revision: revision, Side: "submission", Body: "Problem A"},
		{Path: "other.txt", Line: 5, Revision: revision, Side: "submission", Body: "Problem B"},
	}}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	items, err := s.ReviewItems(ctx, owner, task, 0)
	if err != nil || len(items) != 2 {
		t.Fatalf("review items: %v %v", items, err)
	}
	r1 := ReviewResponse{ItemID: items[0].ID, Status: "addressed", Note: "code.txt:1"}
	r2 := ReviewResponse{ItemID: items[1].ID, Status: "disagrees", Note: "other.txt:5 remains intentional"}
	if _, err := s.QueueHandoff(ctx, owner, host, task, feedback.ID, "/repo", second, r1); !errors.Is(err, ErrReviewResponses) {
		t.Fatalf("missing response accepted: %v", err)
	}
	foreign := r2
	foreign.ItemID += 999
	if _, err := s.QueueHandoff(ctx, owner, host, task, feedback.ID, "/repo", second, r1, foreign); !errors.Is(err, ErrReviewResponses) {
		t.Fatalf("foreign response accepted: %v", err)
	}
	jobID, err := s.QueueHandoff(ctx, owner, host, task, feedback.ID, "/repo", second, r2, r1)
	if err != nil {
		t.Fatal(err)
	}
	if id, err := s.QueueHandoff(ctx, owner, host, task, feedback.ID, "/repo", second, r1, r2); err != nil || id != jobID {
		t.Fatalf("replay: %d %v", id, err)
	}
	job, err := s.ClaimHandoff(ctx, owner, host, "/repo")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FinishHandoff(ctx, owner, host, "/repo", job, []ReviewCommand{{Command: "test", ExitCode: 0}}, ""); err != nil {
		t.Fatal(err)
	}
	review, err := s.ClaimReview(ctx, owner, "/repo")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FinishReview(ctx, review.SubmissionID, TaskReview{State: "completed"}); err != nil {
		t.Fatal(err)
	}
	items, err = s.ReviewItems(ctx, owner, task, review.SubmissionID)
	if err != nil || len(items) != 2 || items[0].ReplyStatus != "addressed" || items[1].ReplyNote != r2.Note {
		t.Fatalf("responses not pinned: %v %v", items, err)
	}
	if _, err := s.AppendTaskEvent(ctx, owner, task, review.SubmissionID, TaskEvent{Kind: "approved"}, "", ""); !errors.Is(err, ErrReviewItemsOpen) {
		t.Fatalf("unresolved approval allowed: %v", err)
	}
	if err := s.DecideReviewItem(ctx, owner, task, first.ID, r1.ItemID, true); !errors.Is(err, ErrTaskConflict) {
		t.Fatalf("stale decision allowed: %v", err)
	}
	for _, item := range items {
		if err := s.DecideReviewItem(ctx, owner, task, review.SubmissionID, item.ID, true); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.AppendTaskEvent(ctx, owner, task, review.SubmissionID, TaskEvent{Kind: "approved"}, "", ""); err != nil {
		t.Fatal(err)
	}
}
