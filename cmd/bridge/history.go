package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	_ "modernc.org/sqlite"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

type source struct{ Label, Root, Pattern string }

func sources(dir string) map[string]source {
	return map[string]source{
		"desktop": {"Codex", filepath.Join(dir, ".codex"), ""},
		"cursor":  {"Cursor · Codex", filepath.Join(dir, ".codex-cursor-official"), ""},
		"claude":  {"Claude Code", filepath.Join(dir, ".claude/projects"), "*/*.jsonl"},
		"native":  {"Cursor", filepath.Join(dir, ".cursor/projects"), "*/agent-transcripts/*/*.jsonl"},
		"pi":      {"Pi", filepath.Join(dir, ".pi/agent/sessions"), "*/*.jsonl"},
		"copilot": {"Copilot CLI", filepath.Join(dir, ".copilot/session-state"), "*/events.jsonl"},
	}
}

type entry struct {
	thread
	path, session string
}

func (s source) list(ctx context.Context) ([]entry, error) {
	var entries []entry
	if s.Pattern != "" {
		paths, err := filepath.Glob(filepath.Join(s.Root, s.Pattern))
		if err != nil {
			return nil, err
		}
		for _, p := range paths {
			st, err := os.Stat(p)
			if err != nil || !st.Mode().IsRegular() {
				continue
			}
			id := fmt.Sprintf("%x", sha256.Sum256([]byte(p)))
			t := thread{ID: id, Cwd: filepath.Dir(p), UpdatedAt: st.ModTime().Unix()}
			if filepath.Base(p) == "events.jsonl" {
				t.Cwd = "Copilot CLI"
			}
			t.Name = s.Label + " · " + filepath.Base(filepath.Dir(p))
			e := entry{thread: t, path: p}
			if s.Label == "Claude Code" {
				e.claudeMetadata(s.Root)
			}
			entries = append(entries, e)
		}
		return entries, nil
	}
	path := filepath.Join(s.Root, "state_5.sqlite")
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: "/" + strings.TrimLeft(filepath.ToSlash(path), "/"), RawQuery: "mode=ro"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `SELECT id,rollout_path,cwd,substr(coalesce(nullif(name,''),nullif(title,''),preview,''),1,160),updated_at
 FROM threads WHERE archived=0 AND source IN ('cli','vscode','exec') ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var e entry
		if err := rows.Scan(&e.ID, &e.path, &e.Cwd, &e.Name, &e.UpdatedAt); err != nil {
			return nil, err
		}
		if uuid.MatchString(e.ID) {
			entries = append(entries, e)
		}
	}
	return entries, rows.Err()
}

type record struct {
	Type, Role string
	Content    json.RawMessage
}

func (r *record) message() (string, bool) {
	role := r.Role
	if role == "" {
		role = r.Type
	}
	user := role == "user" || role == "UserMessage"
	if !user && role != "assistant" && role != "AgentMessage" {
		return "", false
	}
	var text string
	if json.Unmarshal(r.Content, &text) == nil {
		return text, user
	}
	var blocks []struct{ Type, Text string }
	if json.Unmarshal(r.Content, &blocks) != nil {
		return "", false
	}
	var parts []string
	for _, b := range blocks {
		if strings.EqualFold(b.Type, "text") {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n"), user
}

func parseLine(line []byte, codex bool) (string, bool, string) {
	var event struct {
		Type, Role             string
		Message, Payload, Data json.RawMessage
	}
	if codex && !bytes.Contains(line[:min(len(line), 180)], []byte(`"event_msg"`)) {
		return "", false, ""
	}
	if json.Unmarshal(line, &event) != nil {
		return "", false, ""
	}
	if codex {
		var p struct {
			Type, Message string
			TurnID        string `json:"turn_id"`
			Item          *record
		}
		if event.Type != "event_msg" || json.Unmarshal(event.Payload, &p) != nil {
			return "", false, ""
		}
		switch p.Type {
		case "task_complete":
			return "", false, p.TurnID
		case "task_started", "turn_aborted", "thread_rolled_back":
			return "", false, "busy"
		case "user_message", "agent_message":
			return p.Message, p.Type == "user_message", ""
		case "item_completed":
			if p.Item != nil {
				text, user := p.Item.message()
				return text, user, ""
			}
		}
		return "", false, ""
	}
	var m record
	switch event.Type {
	case "user.message", "assistant.message":
		if json.Unmarshal(event.Data, &m) != nil {
			return "", false, ""
		}
		m.Role = strings.TrimSuffix(event.Type, ".message")
	default:
		if json.Unmarshal(event.Message, &m) != nil {
			return "", false, ""
		}
		if m.Role == "" {
			m.Role = event.Role
		}
	}
	text, user := m.message()
	return text, user, ""
}

// Offsets refer to line boundaries. Skip oversized tool records instead of
// allocating the entire transcript, even when a single record spans many MB.
func (e entry) openLog(s source) (*os.File, error) {
	root := s.Root
	if s.Pattern == "" {
		root = filepath.Join(root, "sessions")
	}
	path, err := filepath.Rel(root, strings.TrimPrefix(e.path, `\\?\`))
	if err != nil || !filepath.IsLocal(path) {
		return nil, errors.New("invalid path")
	}
	return os.OpenInRoot(root, path)
}

func (e entry) images(s source, offset int64) []string {
	f, err := e.openLog(s)
	if err != nil || offset < 0 {
		if f != nil {
			f.Close()
		}
		return nil
	}
	defer f.Close()
	if _, err = f.Seek(offset, 0); err != nil {
		return nil
	}
	scan := bufio.NewScanner(f)
	scan.Buffer(nil, 9<<20)
	if !scan.Scan() {
		return nil
	}
	var item struct {
		Payload struct{ Item record }
		Message record
	}
	if json.Unmarshal(scan.Bytes(), &item) != nil {
		return nil
	}
	r := item.Message
	if s.Pattern == "" {
		r = item.Payload.Item
	}
	if _, user := r.message(); !user {
		return nil
	}
	var blocks []struct {
		Type, URL, ImageURL string
		Source              struct {
			Mime string `json:"media_type"`
			Data string
		}
	}
	if json.Unmarshal(r.Content, &blocks) != nil {
		return nil
	}
	var images []string
	for _, block := range blocks {
		if !strings.EqualFold(block.Type, "image") {
			continue
		}
		url := block.URL
		if url == "" {
			url = block.ImageURL
		}
		if url == "" {
			url = "data:" + block.Source.Mime + ";base64," + block.Source.Data
		}
		if validImage(url) {
			images = append(images, url)
		}
	}
	return images
}
func (e entry) page(s source, before int64) (params, error) {
	f, err := e.openLog(s)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || before < 0 || before > st.Size() {
		return nil, errors.New("invalid range")
	}
	end := before
	if end == 0 {
		end = st.Size()
	}
	messages := []params{}
	revision := ""
	const block = 1 << 20
	buf := make([]byte, block)
	limit := max(0, end-16*block)
	var suffix []byte
	skip := false
pages:
	for end > limit && len(messages) < 40 {
		start := max(0, end-block)
		chunk := buf[:end-start]
		if _, err = f.ReadAt(chunk, start); err != nil {
			return nil, err
		}
		for len(chunk) > 0 {
			i := bytes.LastIndexByte(chunk, '\n')
			if i < 0 && start != 0 {
				if start == limit && !skip {
					// Retry the whole partial record on the next page.
					end = start + int64(len(chunk)+len(suffix))
					break pages
				}
				if len(chunk)+len(suffix) > 8*block {
					skip = true
					suffix = nil
				}
				if !skip {
					suffix = append(bytes.Clone(chunk), suffix...)
				}
				end = start
				break
			}
			line := chunk[i+1:]
			if !skip {
				if len(suffix) > 0 {
					line = append(bytes.Clone(line), suffix...)
				}
				text, user, state := parseLine(line, s.Pattern == "")
				if revision == "" {
					revision = state
				}
				hasImage := user && (bytes.Contains(line, []byte("data:image/")) || bytes.Contains(line, []byte(`"media_type":"image/`)))
				if text != "" || hasImage {
					m := params{"text": text, "user": user}
					if hasImage {
						m["offset"] = start + int64(i+1)
					}
					messages = append(messages, m)
				}
			}
			suffix = nil
			skip = false
			end = start + int64(max(0, i))
			chunk = chunk[:max(0, i)]
			if len(messages) >= 40 {
				break
			}
		}
	}
	for i, j := 0, len(messages)-1; i < j; i, j = i+1, j-1 {
		messages[i], messages[j] = messages[j], messages[i]
	}
	v := e.summary()
	v["messages"] = messages
	v["before"] = end
	if before == 0 && e.session != "" && len(messages) > 0 && messages[len(messages)-1]["user"] == false && claudeBinary() != "" {
		v["revision"] = e.revision(st)
	}
	if before == 0 && uuid.MatchString(revision) {
		v["revision"] = revision
	}
	return v, nil
}
