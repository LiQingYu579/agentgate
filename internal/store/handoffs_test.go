package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenPreservesLegacyReviewResults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = old.Exec(schema + taskSchema + `
		ALTER TABLE task_workspaces DROP COLUMN target;
        ALTER TABLE task_launches DROP COLUMN rework_limit;
        ALTER TABLE task_launches DROP COLUMN rework_stopped;
        ALTER TABLE task_reviews DROP COLUMN return_event;
        ALTER TABLE task_reviews DROP COLUMN reason;
        ALTER TABLE task_reviews DROP COLUMN verdict;
        ALTER TABLE task_launches DROP COLUMN review_agent;
        ALTER TABLE task_launches DROP COLUMN review_model;
        ALTER TABLE task_launches DROP COLUMN review_effort;
        INSERT INTO users VALUES (1, 'owner', 'hash', 1);
		INSERT INTO tasks(id, user_id, title, lead_name, lead_identity, reviewer_name, reviewer_identity)
			VALUES (1, 1, 'legacy', 'main', '1', 'review', '2');
		INSERT INTO task_launches(task_id,user_id,request_key,model,effort,source_task) VALUES (1,1,'old','first','low',0);
        INSERT INTO task_events VALUES (1, 1, 'submit', 'legacy revision', '', 10);
		INSERT INTO task_reviews(submission_id, repo, state, result) VALUES (1, '/repo', 'completed', 'legacy report');
		INSERT INTO task_events VALUES (2, 1, 'changes_requested', 'legacy revision', 'comment', 11);
		INSERT INTO task_deliveries(event_id, thread, state, turn) VALUES (2, 'original', 'sent', 'old-turn');
		INSERT INTO task_handoffs(task_id, after_event, repo, revision, state, submission_id)
			VALUES (1, 0, '/repo', 'legacy revision', 'passed', 1);`)
	old.Close()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		task, launch, err := s.FindLaunch(context.Background(), 1, "old")
		if err != nil || task.LeadModel != "first" || launch.ReviewAgent != "" || launch.ReviewModel != "" || launch.ReviewEffort != "" || task.ReworkStopped || task.ReworkLimit != 0 || task.ReworkUsed != 0 {
			t.Fatal(task, launch, err)
		}
		events, historyErr := s.TaskHistory(context.Background(), 1, 1)
		jobs, handoffErr := s.TaskHandoffs(context.Background(), 1, 1)
		s.Close()
		if historyErr != nil || len(events) != 2 || events[0].Delivery == nil || events[0].Delivery.ReceiptKey != "" ||
			events[0].Delivery.Turn != "old-turn" || events[0].Delivery.State != "sent" || events[1].Review == nil ||
			events[1].Review.Verdict != "" || events[1].Review.ReturnEvent != 0 || events[1].Review.Result != "legacy report" || events[1].Review.StartedAt != 0 || events[1].Review.FinishedAt != 0 {
			t.Fatalf("legacy report changed: %+v %v", events, historyErr)
		}
		if handoffErr != nil || len(jobs) != 1 || jobs[0].State != "passed" || jobs[0].QueuedAt != 0 {
			t.Fatalf("legacy check changed: %+v %v", jobs, handoffErr)
		}
	}
}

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
	if checks[0].QueuedAt == 0 || checks[0].StartedAt < checks[0].QueuedAt || checks[0].FinishedAt < checks[0].StartedAt {
		t.Fatalf("handoff timing is missing or out of order: %+v", checks[0])
	}
	if err := s.FinishReview(ctx, review.SubmissionID, TaskReview{State: "completed", Result: "Passed"}); err != nil {
		t.Fatal(err)
	}
	events, err := s.TaskHistory(ctx, owner, task)
	if err != nil || len(events) != 1 || events[0].Review == nil {
		t.Fatalf("review result missing: %+v %v", events, err)
	}
	result := events[0].Review
	if result.StartedAt < events[0].CreatedAt || result.FinishedAt < result.StartedAt {
		t.Fatalf("review timing is missing or out of order: %+v", result)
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
