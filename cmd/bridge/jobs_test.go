package main

import (
	"context"

	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDetachedTask(t *testing.T) {
	b := &bridge{}
	id := "00000000-0000-4000-8000-000000000000"
	started := make(chan struct{})
	stopped := make(chan struct{})
	run := func(ctx context.Context, e entry, q prompt, emit func(string)) params {
		emit("first")
		close(started)
		<-ctx.Done()
		close(stopped)
		return nil
	}
	b.start(httptest.NewRecorder(), run, entry{}, prompt{Job: id, Text: "question"})
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("start")
	}
	read := func(body string) string {
		w := httptest.NewRecorder()
		b.syncState(w, httptest.NewRequest("POST", "/bridge/sync", strings.NewReader(body)))
		return w.Body.String()
	}
	if !strings.Contains(read("{}"), "first") {
		t.Fatal("missing partial reply")
	}
	read(`{"stop":"` + id + `"}`)
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("stop")
	}
}
func TestPairRestart(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
	b := &bridge{ticket: "test", deadline: time.Now().Add(time.Minute)}
	if err := b.loadState(); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "https://example.org/bridge/connect", nil)
	r.Header.Set("Authorization", "Bearer test")
	b.auth(w, r)
	cookie := w.Result().Cookies()[0]
	b.syncState(httptest.NewRecorder(), httptest.NewRequest("POST", "/bridge/sync", strings.NewReader(`{"key":"a","change":{"pinned":true}}`)))
	after := &bridge{}
	if err := after.loadState(); err != nil {
		t.Fatal(err)
	}
	r = httptest.NewRequest("POST", "https://example.org/bridge/sync", nil)
	r.AddCookie(cookie)
	if !after.auth(httptest.NewRecorder(), r) || !after.state.Prefs["a"].Pinned {
		t.Fatal("restart")
	}
	after.auth(httptest.NewRecorder(), httptest.NewRequest("POST", "http://127.0.0.1:41818/bridge/revoke", nil))
	if after.auth(httptest.NewRecorder(), r) {
		t.Fatal("revoked")
	}
}
func TestRemoteListener(t *testing.T) {
	b := bridge{publicHost: "phone.example.org"}
	h := b.handler("127.0.0.1:41819")
	for path, status := range map[string]int{"sources": 401, "pair": 401, "revoke": 401} {
		r := httptest.NewRequest("POST", "http://phone.example.org/bridge/"+path, nil)
		r.Header.Set("Origin", "https://phone.example.org")
		r.Header.Set("X-Agentgate", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatal(path, w.Code)
		}
	}
}
func TestWriteApproval(t *testing.T) {
	root := t.TempDir()
	b := bridge{writable: root}
	started := make(chan bool, 1)
	run := func(ctx context.Context, e entry, q prompt, emit func(string)) params { started <- true; return nil }
	id := "00000000-0000-4000-8000-000000000000"
	b.start(httptest.NewRecorder(), run, entry{thread: thread{Cwd: root}}, prompt{Job: id, Write: true})
	select {
	case <-started:
		t.Fatal("ran before approval")
	case <-time.After(50 * time.Millisecond):
	}
	b.syncState(httptest.NewRecorder(), httptest.NewRequest("POST", "/bridge/sync", strings.NewReader(`{"approve":"`+id+`"}`)))
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("approved task did not start")
	}
}
