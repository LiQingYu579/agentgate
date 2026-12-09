package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"

	"github.com/LiQingYu579/agentgate/internal/auth"
	"github.com/LiQingYu579/agentgate/internal/store"
)

func TestTaskHandoffsAreOwnerAndRevisionBound(t *testing.T) {
	e := newEnv(t)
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
	first := strings.Repeat("a", 40)
	second := strings.Repeat("b", 40)
	post := func(after int64, kind, revision string, expected int) int64 {
		t.Helper()
		status, body := e.do(t, "POST", "/api/tasks/1/events", map[string]any{
			"after": after, "kind": kind, "revision": revision, "note": "review note",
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
	b := post(a, "changes_requested", second, http.StatusCreated)
	post(b, "submit", first, http.StatusConflict)
	c := post(b, "submit", second, http.StatusCreated)
	post(a, "approved", "", http.StatusConflict)
	post(c, "approved", "", http.StatusCreated)
	post(c, "approved", "", http.StatusConflict)

	_, body := e.do(t, "GET", "/api/tasks/1", nil, false)
	history := body["history"].([]any)
	if len(history) != 4 || history[0].(map[string]any)["revision"] != second || history[2].(map[string]any)["revision"] != first {
		t.Fatalf("review history lost or changed revision: %v", history)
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
