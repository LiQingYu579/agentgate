package store

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestDispatchUsesDeliveryQueueAndDoesNotResendUnknownTurn(t *testing.T) {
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
	lead := TaskSession{Name: "lead", Identity: "1:2:$0:3"}
	task, err := s.CreateTask(ctx, owner, host, "test dispatch", lead, TaskSession{Name: "review"})
	if err != nil {
		t.Fatal(err)
	}
	queue := func() int64 {
		t.Helper()
		id, err := s.QueueDispatch(ctx, owner, host, task, "thread", "/checkout", "implement the task")
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	id := queue()
	if source, thread, err := s.LeadThread(ctx, owner, task); err != nil || source != task || thread != "thread" {
		t.Fatalf("missing own thread: %v %v %v", source, thread, err)
	}
	next, err := s.CreateTask(ctx, owner, host, "next", lead, TaskSession{Name: "review"})
	if err != nil {
		t.Fatal(err)
	}
	if _, thread, err := s.LeadThread(ctx, owner, next); err != nil || thread != "" {
		t.Fatal("pending dispatch leaked to another task", err)
	}
	if queue() != id {
		t.Fatal("duplicate request created another dispatch")
	}
	if _, err := s.NextDelivery(ctx, owner+1, host); !errors.Is(err, ErrNotFound) {
		t.Fatalf("dispatch crossed account: %v", err)
	}
	job, err := s.NextDelivery(ctx, owner, host)
	if err != nil || !job.Dispatch || job.ID != id || job.TaskID != task || job.Repo != "/checkout" {
		t.Fatalf("wrong dispatch: %+v %v", job, err)
	}
	if claimed, err := s.SetDelivery(ctx, job, "pending", "sending", "", ""); err != nil || !claimed {
		t.Fatalf("failed to claim dispatch: %v", err)
	}
	if err := s.RecoverDeliveries(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.NextDelivery(ctx, owner, host); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown receipt was retried: %v", err)
	}
	if queue() != id {
		t.Fatal("unknown receipt was assigned another dispatch")
	}
	if _, err := s.QueueDispatch(ctx, owner, host, task, "thread", "/checkout", "different note"); !errors.Is(err, ErrTaskConflict) {
		t.Fatalf("dispatch overwrote a possibly received task: %v", err)
	}
	history, err := s.TaskDispatches(ctx, owner, task)
	if err != nil || len(history) != 1 || history[0].State != "unknown" {
		t.Fatalf("missing unknown receipt: %+v %v", history, err)
	}
	if _, thread, err := s.LeadThread(ctx, owner, next); err != nil || thread != "" {
		t.Fatal("unknown receipt suggested", err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE task_dispatches SET state='sent' WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	if source, thread, err := s.LeadThread(ctx, owner, next); err != nil || source != task || thread != "thread" {
		t.Fatal("same terminal suggestion missing", err)
	}
	if _, thread, err := s.LeadThread(ctx, owner+1, next); err != nil || thread != "" {
		t.Fatal("cross-account suggestion", err)
	}
	lead.Identity = "1:2:$1:4"
	replacement, err := s.CreateTask(ctx, owner, host, "recreated", lead, TaskSession{Name: "review"})
	if err != nil {
		t.Fatal(err)
	}
	if _, thread, err := s.LeadThread(ctx, owner, replacement); err != nil || thread != "" {
		t.Fatal("recreated terminal suggestion", err)
	}
}

func TestManualSubmissionSupersedesPendingDispatchAndPreservesFeedback(t *testing.T) {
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
	task, err := s.CreateTask(ctx, owner, host, "test dispatch", TaskSession{Name: "lead"}, TaskSession{Name: "review"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.QueueDispatch(ctx, owner, host, task, "thread", "/checkout", "implement the task")
	if err != nil {
		t.Fatal(err)
	}
	pending, err := s.NextDelivery(ctx, owner, host)
	if err != nil {
		t.Fatal(err)
	}
	event, err := s.AppendTaskEvent(ctx, owner, task, 0, TaskEvent{Kind: "submit", Revision: strings.Repeat("a", 40)}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if claimed, err := s.SetDelivery(ctx, pending, "pending", "sending", "", ""); err != nil || claimed {
		t.Fatalf("stale assignment was sent after manual submission: %v", err)
	}
	feedback, err := s.AppendTaskEvent(ctx, owner, task, event.ID, TaskEvent{Kind: "changes_requested", Note: "revise"}, "", "thread")
	if err != nil {
		t.Fatal(err)
	}
	job, err := s.NextDelivery(ctx, owner, host)
	if err != nil || job.Dispatch || job.ID != feedback.ID || job.Revision != event.Revision {
		t.Fatalf("feedback delivery changed: %+v %v", job, err)
	}
	if thread, err := s.FeedbackThread(ctx, owner, task); err != nil || thread != "thread" {
		t.Fatalf("lost original thread: %q %v", thread, err)
	}
	fail := func(j DeliveryJob) {
		t.Helper()
		if updated, err := s.SetDelivery(ctx, j, "pending", "failed", "offline", ""); err != nil || !updated {
			t.Fatalf("fail attempt: %v", err)
		}
	}
	fail(job)
	retry := func(key string) error {
		return s.RetryFeedback(ctx, owner, host, task, feedback.ID, key)
	}
	if err := s.RetryFeedback(ctx, owner+1, host, task, feedback.ID, job.ReceiptKey); !errors.Is(err, ErrTaskConflict) {
		t.Fatalf("foreign retry: %v", err)
	}
	if err := retry(job.ReceiptKey); err != nil {
		t.Fatal(err)
	}
	next, err := s.NextDelivery(ctx, owner, host)
	if err != nil || next.ID != job.ID || next.ReceiptKey == job.ReceiptKey || next.Thread != job.Thread {
		t.Fatalf("wrong retry: %+v %v", next, err)
	}
	if ok, err := s.SetDelivery(ctx, job, "pending", "sending", "", ""); ok || err != nil {
		t.Fatalf("stale worker claimed the next attempt: %v", err)
	}
	fail(next)
	if err := retry(job.ReceiptKey); !errors.Is(err, ErrTaskConflict) {
		t.Fatalf("duplicate retry restarted a later failure: %v", err)
	}
	if err := retry(next.ReceiptKey); err != nil {
		t.Fatal(err)
	}
	current, err := s.NextDelivery(ctx, owner, host)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.SetDelivery(ctx, current, "pending", "sending", "", ""); !ok || err != nil {
		t.Fatal("failed to claim current feedback")
	}
	if err := s.RecoverDeliveries(ctx); err != nil {
		t.Fatal(err)
	}
	if err := retry(current.ReceiptKey); !errors.Is(err, ErrTaskConflict) {
		t.Fatalf("restarted an uncertain delivery: %v", err)
	}
	if ok, err := s.SetDelivery(ctx, current, "unknown", "sent", "", "turn-id"); !ok || err != nil {
		t.Fatalf("receipt recovery failed: %v", err)
	}
	if err := retry(current.ReceiptKey); !errors.Is(err, ErrTaskConflict) {
		t.Fatalf("resent acknowledged delivery: %v", err)
	}
}
