package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/cookiejar"
	"strconv"
	"strings"
	"testing"

	"github.com/LiQingYu579/agentgate/internal/auth"
	"github.com/LiQingYu579/agentgate/internal/relay"
	"github.com/LiQingYu579/agentgate/internal/review"
	"github.com/LiQingYu579/agentgate/internal/store"
)

func TestTaskHandoffsAreOwnerAndRevisionBound(t *testing.T) {
	e := newEnv(t)
	e.srv.cfg.Reviewer = &review.Runner{Repo: "/configured/review"}
	e.srv.cfg.ReviewOwner = 1
	tok := e.srv.NewSetupToken()
	status, _ := e.do(t, "POST", "/api/setup", map[string]string{
		"token": tok, "username": "owner", "password": "owner-demo-password",
	}, true)
	if status != http.StatusOK {
		t.Fatalf("setup: %d", status)
	}
	code, _ := e.do(t, "POST", "/api/hosts", map[string]any{
		"name": "test", "address": "localhost", "username": "ubuntu", "auth_type": "password", "password": "test",
	}, true)
	if code != http.StatusCreated {
		t.Fatalf("host: %d", code)
	}
	_, err := e.store.CreateTask(context.Background(), 1, 1, "one task",
		store.TaskSession{Name: "lead", Identity: "1:2:$0:3"},
		store.TaskSession{Name: "review", Identity: "1:2:$1:3"})
	if err != nil {
		t.Fatal(err)
	}
	const url = "/api/tasks/1/lead-status"
	if status, _ := e.do(t, "GET", url, nil, false); status != 403 {
		t.Fatalf("relay disabled: %d", status)
	}
	e.srv.cfg.Relay = &relay.Local{TmuxSocket: t.TempDir() + "/missing"}
	e.srv.cfg.RelayOwner, e.srv.cfg.RelayHost = 1, 1
	if status, body := e.do(t, "GET", url, nil, false); status != 200 || body["state"] != "unavailable" || body["command"] != nil {
		t.Fatalf("missing session: %d %v", status, body)
	}
	if status, _ := e.do(t, "GET", "/api/tasks/999/lead-status", nil, false); status != 404 {
		t.Fatalf("missing task: %d", status)
	}
	e.srv.cfg.Relay = nil
	listed := func(reviewState, kind string) {
		t.Helper()
		response, err := e.c.Get(e.ts.URL + "/api/tasks")
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		var tasks []store.WorkbenchTask
		if err := json.NewDecoder(response.Body).Decode(&tasks); err != nil || response.StatusCode != http.StatusOK ||
			len(tasks) != 1 || tasks[0].ReviewState != reviewState || tasks[0].Latest == nil || tasks[0].Latest.Kind != kind {
			t.Fatalf("workbench state: %d %+v %v", response.StatusCode, tasks, err)
		}
	}
	first := strings.Repeat("a", 40)
	second := strings.Repeat("b", 40)
	post := func(after int64, kind, revision string, expected int) int64 {
		t.Helper()
		status, body := e.do(t, "POST", "/api/tasks/1/events", map[string]any{
			"after": after, "kind": kind, "revision": revision, "note": "review note", "automatic": kind == "submit",
		}, true)
		if status != expected {
			t.Fatalf("%s after %d: got %d, want %d (%v)", kind, after, status, expected, body)
		}
		if status != http.StatusCreated {
			return 0
		}
		return int64(body["id"].(float64))
	}
	post(0, "approved", "", http.StatusConflict)
	post(0, "submit", "abc", http.StatusBadRequest)
	a := post(0, "submit", first, http.StatusCreated)
	missingDiff, _ := e.do(t, "GET", "/api/tasks/1/submissions/"+strconv.FormatInt(a+100, 10)+"/diff", nil, false)
	if missingDiff != http.StatusNotFound {
		t.Fatalf("unknown submission diff: %d", missingDiff)
	}
	listed("queued", "submit")
	ctx := context.Background()
	if _, err := e.store.ClaimReview(ctx, 2, "/configured/review"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("review queue crossed accounts: %v", err)
	}
	job, err := e.store.ClaimReview(ctx, 1, "/configured/review")
	if err != nil || job.SubmissionID != a || job.Revision != first {
		t.Fatalf("first committed submission was not enqueued: %v %v", job, err)
	}
	listed("running", "submit")
	if _, err := e.store.ClaimReview(ctx, 1, "/configured/review"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("running review was picked up a second time: %v", err)
	}
	b := post(a, "changes_requested", second, http.StatusCreated)
	post(b, "submit", first, http.StatusConflict)
	c := post(b, "submit", second, http.StatusCreated)
	if err := e.store.FinishReview(ctx, a, store.TaskReview{State: "completed", Result: "first revision result", Commands: []store.ReviewCommand{{Command: "node --test", ExitCode: 1}}}); err != nil {
		t.Fatal(err)
	}
	job, err = e.store.ClaimReview(ctx, 1, "/configured/review")
	if err != nil || job.SubmissionID != c || job.Revision != second {
		t.Fatalf("second committed submission was not enqueued: %v %v", job, err)
	}
	if err := e.store.ResetInterruptedReviews(ctx, 1, "/configured/review"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.ClaimReview(ctx, 1, "/configured/review"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("interrupted review was rerun unexpectedly: %v", err)
	}
	listed("failed", "submit")
	post(a, "approved", "", http.StatusConflict)
	post(c, "approved", "", http.StatusCreated)
	listed("", "approved")
	post(c, "approved", "", http.StatusConflict)

	_, body := e.do(t, "GET", "/api/tasks/1", nil, false)
	history := body["history"].([]any)
	if len(history) != 4 || history[0].(map[string]any)["revision"] != second || history[2].(map[string]any)["revision"] != first {
		t.Fatalf("review history lost or changed revision: %v", history)
	}
	oldReview := history[3].(map[string]any)["review"].(map[string]any)
	newReview := history[1].(map[string]any)["review"].(map[string]any)
	if oldReview["result"] != "first revision result" || newReview["state"] != "failed" || newReview["result"] != nil {
		t.Fatalf("late result crossed revisions: old=%v new=%v", oldReview, newReview)
	}
	code, _ = e.do(t, "DELETE", "/api/hosts/1", nil, true)
	if code != http.StatusOK {
		t.Fatalf("host deletion: %d", code)
	}
	code, body = e.do(t, "GET", "/api/tasks/1", nil, false)
	if code != http.StatusOK || body["host_id"] != nil || len(body["history"].([]any)) != 4 {
		t.Fatalf("host deletion should retain task and history: %d %v", code, body)
	}

	password, err := auth.HashPassword("fresh-reviewer-password")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.CreateUser(context.Background(), "other", password); err != nil {
		t.Fatal(err)
	}
	e.c.Jar, _ = cookiejar.New(nil)
	code, _ = e.do(t, "POST", "/api/login", map[string]string{"username": "other", "password": "fresh-reviewer-password"}, true)
	if code != http.StatusOK {
		t.Fatalf("other login: %d", code)
	}
	code, _ = e.do(t, "GET", "/api/tasks/1", nil, false)
	if code != http.StatusNotFound {
		t.Fatalf("other owner read: %d", code)
	}
	code, _ = e.do(t, "GET", "/api/tasks/1/submissions/"+strconv.FormatInt(a, 10)+"/diff", nil, false)
	if code != http.StatusNotFound {
		t.Fatalf("other owner diff: %d", code)
	}
	post(c, "approved", "", http.StatusNotFound)
	resp, err := e.c.Get(e.ts.URL + "/api/tasks")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var tasks []store.Task
	if err := json.NewDecoder(resp.Body).Decode(&tasks); err != nil || len(tasks) != 0 || resp.StatusCode != http.StatusOK {
		t.Fatalf("other owner list: %d %v %v", resp.StatusCode, tasks, err)
	}
}
