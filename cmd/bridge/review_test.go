package main

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAutomaticReview(t *testing.T) {
	dir := t.TempDir()
	const revision = "00000000-0000-4000-8000-000000000001"
	if err := os.Mkdir(filepath.Join(dir, "sessions"), 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "sessions", "fake.jsonl")
	db, err := sql.Open("sqlite", filepath.Join(dir, "state_5.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("CREATE TABLE threads(id,rollout_path,cwd,name,title,preview,updated_at,archived,source)"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO threads VALUES(?,?,?,'test','','',0,0,'cli')", revision, file, dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(`{"type":"event_msg","payload":{"type":"agent_message","message":"initial"}}
{"type":"event_msg","payload":{"type":"task_complete","turn_id":"`+revision+`"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	s := source{Root: dir}
	b := bridge{sources: map[string]source{"main": s}}
	ctx := context.Background()
	entries, err := s.list(ctx)
	if err != nil || len(entries) != 1 {
		t.Fatal(err)
	}
	e := entries[0]
	first, err := e.page(s, 0)
	if err != nil {
		t.Fatal(err)
	}
	q := prompt{Source: "main", Reviewer: "desktop", Reworks: 1}
	count := 0
	generate := func(_ context.Context, thread entry, p prompt, _ func(string)) params {
		count++
		if thread.ID != e.ID || p.Revision != revision || !strings.Contains(p.Text, "fix it") {
			t.Fatal("incorrect handoff")
		}
		return params{"messages": []params{{"text": "fixed"}}, "revision": "2", "id": e.ID}
	}
	judge := func(_ context.Context, _ source, _ prompt, _ string, text string) verdict {
		if text == "fixed" {
			return verdict{"pass", "ok"}
		}
		return verdict{"revise", "fix it"}
	}
	task := &task{}
	_, status := b.loop(ctx, task, e, q, first, generate, func(string) {}, judge)
	if count != 1 || status != "acceptance" || task.Revision != "2" {
		t.Fatal(count, status)
	}
	q.Reworks = 0
	_, status = b.loop(ctx, task, e, q, first, generate, func(string) {}, judge)
	if count != 1 || status != "limit" {
		t.Fatal(status)
	}
	if parseVerdict("pass").Decision != "" {
		t.Fatal("invalid output")
	}
}
