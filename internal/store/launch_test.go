package store

import (
	"context"
	"errors"
	"testing"
)

func TestTaskLaunchReservationAndHistoryScope(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	u, err := s.CreateUser(ctx, "owner", "hash")
	if err != nil {
		t.Fatal(err)
	}
	host, err := s.CreateHost(ctx, &Host{UserID: u, Name: "vm", Address: "localhost", Port: 22, Username: "ubuntu", AuthType: "password"}, func(int64) ([]byte, error) { return []byte("sealed"), nil })
	if err != nil {
		t.Fatal(err)
	}
	l := Launch{ReworkLimit: 2, Key: "request", Model: "test", Effort: "low", ReviewAgent: "codex", ReviewModel: "second", ReviewEffort: "high"}
	lead := TaskSession{Name: "lead"}
	create := func() (int64, error) {
		return s.CreateTaskWithLaunch(ctx, u, host, "launch", lead, TaskSession{}, &TaskWorkspace{Repo: "/project", Base: "base"}, &l)
	}
	id, err := create()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = create(); err == nil {
		t.Fatal("duplicate launch")
	}
	if tasks, err := s.ListTasks(ctx, u); err != nil || len(tasks) != 1 {
		t.Fatal(tasks, err)
	}
	if _, _, err = s.FindLaunch(ctx, u+1, l.Key); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if p, err := s.PendingLaunch(ctx, u, id); err != nil || p == nil || *p != l {
		t.Fatal(p, err)
	}
	if p, err := s.PendingLaunch(ctx, u+1, id); err != nil || p != nil {
		t.Fatal(p, err)
	}
	lead.Identity = "1:2:$0:3"
	if err = s.BindLaunch(ctx, u, id, lead); err != nil {
		t.Fatal(err)
	}
	if err = s.BindLaunch(ctx, u, id, lead); !errors.Is(err, ErrTaskConflict) {
		t.Fatal(err)
	}
	task, saved, err := s.FindLaunch(ctx, u, l.Key)
	if p, err := s.PendingLaunch(ctx, u, id); err != nil || p != nil {
		t.Fatal(p, err)
	}
	if err != nil || task.Lead != lead || saved != l || task.ReviewModel != l.ReviewModel || task.LeadModel != l.Model {
		t.Fatal(task, saved, err)
	}
	_, err = s.QueueDispatch(ctx, u, host, id, "conversation", "/project", "hello")
	if err != nil {
		t.Fatal(err)
	}
	check := func(user, h int64, repo string, n int) {
		t.Helper()
		items, err := s.LeadHistory(ctx, user, h, repo)
		if err != nil || len(items) != n {
			t.Fatal(items, err)
		}
	}
	check(u, host, "/project", 0)
	if _, err = s.db.Exec("UPDATE task_dispatches SET state='sent' WHERE task_id=?", id); err != nil {
		t.Fatal(err)
	}
	check(u, host, "/project", 1)
	check(u+1, host, "/project", 0)
	check(u, host+1, "/project", 0)
	check(u, host, "/elsewhere", 0)
	task, err = s.GetTask(ctx, u, id)
	if err != nil || !task.Chat || task.ChatThread != "conversation" {
		t.Fatal(task, err)
	}
	for _, c := range []struct {
		user               int64
		thread, after, key string
		want               bool
	}{
		{u + 1, "conversation", "a", "1", false}, {u, "other", "a", "1", false},
		{u, "conversation", "a", "1", true}, {u, "conversation", "a", "2", false},
		{u, "conversation", "b", "1", false}, {u, "conversation", "b", "2", true},
	} {
		if ok, err := s.ClaimChat(ctx, c.user, id, c.thread, c.after, c.key); err != nil || ok != c.want {
			t.Fatal(c, err)
		}
	}
	if err := s.ReleaseRejectedChat(ctx, id, "2"); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.ClaimChat(ctx, u, id, "conversation", "b", "3"); err != nil || !ok {
		t.Fatal(err)
	}
}
