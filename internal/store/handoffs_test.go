package store

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestAutomaticHandoffQueuesOnlySuccessfulCurrentChecks(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	owner, err := s.CreateUser(ctx, "owner", "hash")
	if err != nil {
		t.Fatal(err)
	}
	host, err := s.CreateHost(ctx, &Host{UserID: owner, Name: "vm", Address: "localhost", Port: 22, Username: "ubuntu", AuthType: "password"},
		func(int64) ([]byte, error) { return []byte("sealed"), nil })
	if err != nil {
		t.Fatal(err)
	}
	task, err := s.CreateTask(ctx, owner, host, "delivery", TaskSession{Name: "lead"}, TaskSession{Name: "review"})
	if err != nil {
		t.Fatal(err)
	}
	const repo = "/checkout"
	first, second := strings.Repeat("a", 40), strings.Repeat("b", 40)
	queue := func(after int64, revision string) int64 {
		t.Helper()
		id, err := s.QueueHandoff(ctx, owner, host, task, after, repo, revision)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	claim := func(id int64) HandoffJob {
		t.Helper()
		job, err := s.ClaimHandoff(ctx, owner, host, repo)
		if err != nil || job.ID != id {
			t.Fatalf("claim: %+v %v", job, err)
		}
		return job
	}
	finish := func(job HandoffJob, exit int, failure string) {
		t.Helper()
		err := s.FinishHandoff(ctx, owner, host, repo, job, []ReviewCommand{{Command: "project-test", ExitCode: exit}}, failure)
		if err != nil {
			t.Fatal(err)
		}
	}
	noReview := func() {
		t.Helper()
		if _, err := s.ClaimReview(ctx, owner, repo); !errors.Is(err, ErrNotFound) {
			t.Fatalf("unexpected review: %v", err)
		}
	}
	id := queue(0, first)
	if queue(0, first) != id {
		t.Fatal("same in-flight request created another check")
	}
	finish(claim(id), 1, "failing test")
	noReview()
	newID := queue(0, second)
	finish(claim(newID), 0, "")
	if queue(0, second) != newID {
		t.Fatal("retry after successful submission created another check")
	}
	review, err := s.ClaimReview(ctx, owner, repo)
	if err != nil || review.Revision != second || !strings.Contains(review.Note, "0 · project-test") {
		t.Fatalf("review should receive the pinned passing commit and test receipt: %+v %v", review, err)
	}
	noReview()
	checks, err := s.TaskHandoffs(ctx, owner, task)
	if err != nil || len(checks) != 2 || checks[0].State != "passed" || checks[0].SubmissionID == nil ||
		*checks[0].SubmissionID != review.SubmissionID || checks[1].Commands[0].ExitCode != 1 {
		t.Fatalf("handoff evidence missing: %+v %v", checks, err)
	}
	changes, err := s.AppendTaskEvent(ctx, owner, task, review.SubmissionID, TaskEvent{Kind: "changes_requested"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	late := claim(queue(changes.ID, first))
	manual, err := s.AppendTaskEvent(ctx, owner, task, changes.ID, TaskEvent{Kind: "submit", Revision: strings.Repeat("c", 40)}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	finish(late, 0, "")
	noReview()
	current, err := s.GetTask(ctx, owner, task)
	if err != nil || current.Latest == nil || current.Latest.ID != manual.ID {
		t.Fatalf("late automatic result replaced manual submission: %+v %v", current, err)
	}
	checks, err = s.TaskHandoffs(ctx, owner, task)
	if err != nil || len(checks) != 3 || checks[0].State != "superseded" || checks[0].SubmissionID != nil {
		t.Fatalf("late handoff was not retained as superseded: %+v %v", checks, err)
	}
}
