package main

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

type task struct {
	Folder                                                    string
	approve                                                   chan struct{}
	ID, Source, Thread, Project, Text, Answer, Result, Status string
	Started                                                   int64
	cancel                                                    context.CancelFunc
}

func (b *bridge) start(w http.ResponseWriter, generate func(context.Context, entry, prompt, func(string)) params, e entry, q prompt) {
	if !uuid.MatchString(q.Job) {
		http.Error(w, "任务编号无效", 400)
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.tasks == nil {
		b.tasks = map[string]*task{}
	}
	if b.tasks[q.Job] != nil {
		json.NewEncoder(w).Encode(params{"id": q.Job})
		return
	}
	key := q.Source + ":" + q.ID
	if q.ProjectSource == "" {
		if _, busy := b.active.LoadOrStore(key, true); busy {
			http.Error(w, "正在回复", 409)
			return
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	t := &task{ID: q.Job, Source: q.Source, Project: e.summary()["project"].(string), Text: q.Text, Started: time.Now().Unix(), Status: "running", cancel: cancel}
	if q.ProjectSource == "" {
		t.Thread = q.ID
	}
	if q.Write {
		t.Status = "approval"
		t.Folder = b.writable
		t.approve = make(chan struct{})
		go b.push("有修改请求待审批")
	}
	b.tasks[q.Job] = t
	go func() {
		defer cancel()
		if t.Thread != "" {
			defer b.active.Delete(key)
		}
		var result params
		allowed := !q.Write
		if q.Write {
			select {
			case <-ctx.Done():
			case <-t.approve:
				allowed = b.canWrite(e.Cwd)
			}
		}
		if allowed && ctx.Err() == nil {
			result = generate(ctx, e, q, func(delta string) {
				b.mu.Lock()
				t.Answer += delta
				b.mu.Unlock()
			})
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		switch {
		case result != nil:
			t.Result = result["id"].(string)
			t.Status = "done"
		case ctx.Err() == context.Canceled:
			t.Status = "stopped"
		case ctx.Err() == context.DeadlineExceeded:
			t.Status = "timeout"
		default:
			t.Status = "failed"
		}
		if t.Status == "done" {
			go b.push("任务已完成")
		} else if t.Status != "stopped" {
			go b.push("任务未完成，请查看")
		}
		t.Answer = ""
		t.Text = ""
		time.AfterFunc(time.Hour, func() { b.mu.Lock(); delete(b.tasks, t.ID); b.mu.Unlock() })
	}()
	json.NewEncoder(w).Encode(params{"id": q.Job})
}

func (b *bridge) syncState(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Stop, Key, Approve string
		Change             preference
		Import             map[string]preference
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&q) != nil {
		http.Error(w, "请求无效", 400)
		return
	}
	b.mu.Lock()
	if t := b.tasks[q.Approve]; t != nil && t.Status == "approval" && q.Stop == "" {
		t.Status = "running"
		close(t.approve)
	}
	if q.Stop != "" {
		if t := b.tasks[q.Stop]; t != nil && (t.Status == "running" || t.Status == "approval") {
			t.cancel()
		}
	}
	if q.Key != "" || len(q.Import) > 0 {
		next := b.state
		next.Prefs = map[string]preference{}
		for k, p := range q.Import {
			next.Prefs[k] = p
		}
		for k, p := range b.state.Prefs {
			next.Prefs[k] = p
		}
		if q.Key != "" {
			next.Prefs[q.Key] = q.Change
		}
		if b.save(next) != nil {
			b.mu.Unlock()
			http.Error(w, "保存失败", 500)
			return
		}
	}
	tasks := []task{}
	for _, t := range b.tasks {
		tasks = append(tasks, *t)
	}
	prefs := b.state.Prefs
	b.mu.Unlock()
	json.NewEncoder(w).Encode(params{"writable": b.writable, "tasks": tasks, "prefs": prefs})
}
