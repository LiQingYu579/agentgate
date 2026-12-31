package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func claudeBinary() string {
	if path, err := exec.LookPath("claude.exe"); err == nil {
		return path
	}
	path := filepath.Join(os.Getenv("APPDATA"), "npm", "node_modules", "@anthropic-ai", "claude-code", "bin", "claude.exe")
	if filepath.IsAbs(path) {
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}
	return ""
}
func (e *entry) claudeMetadata(root string) {
	rel, err := filepath.Rel(root, e.path)
	if err != nil {
		return
	}
	f, err := os.OpenInRoot(root, rel)
	if err != nil {
		return
	}
	defer f.Close()
	scan := bufio.NewScanner(io.LimitReader(f, 6<<20))
	scan.Buffer(nil, 6<<20)
	for scan.Scan() {
		var r struct {
			Cwd, SessionID, Type string
			Message              record
		}
		if json.Unmarshal(scan.Bytes(), &r) != nil || r.Type != "user" || !uuid.MatchString(r.SessionID) || filepath.Base(e.path) != r.SessionID+".jsonl" || !filepath.IsAbs(r.Cwd) {
			continue
		}
		e.Cwd = r.Cwd
		e.session = r.SessionID
		if text, _ := r.Message.message(); text != "" {
			chars := []rune(text)
			e.Name = string(chars[:min(100, len(chars))])
			return
		}
	}
}
func (e entry) revision(st os.FileInfo) string {
	return fmt.Sprintf("%d:%d", st.Size(), st.ModTime().UnixNano())
}
func (e *entry) askClaude(ctx context.Context, q prompt, emit func(string)) error {
	args := []string{"-p", "--bare", "--tools", "", "--strict-mcp-config", "--permission-mode", "dontAsk", "--verbose", "--input-format", "stream-json", "--output-format", "stream-json", "--include-partial-messages"}
	if e.session == "" {
		b := make([]byte, 16)
		if _, err := rand.Read(b); err != nil {
			return err
		}
		b[6] = b[6]&15 | 64
		b[8] = b[8]&63 | 128
		e.session = fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
		args = append(args, "--session-id", e.session)
	} else {
		args = append(args, "--resume", e.session)
	}
	if q.Model != "" {
		args = append(args, "--model", q.Model)
	}
	content := []params{{"type": "text", "text": q.Text}}
	if q.Image != "" {
		header, data, _ := strings.Cut(q.Image, ",")
		content = append(content, params{"type": "image", "source": params{"type": "base64", "media_type": strings.TrimSuffix(strings.TrimPrefix(header, "data:"), ";base64"), "data": data}})
	}
	var buf bytes.Buffer
	json.NewEncoder(&buf).Encode(params{"type": "user", "message": params{"role": "user", "content": content}})
	if q.Effort != "" {
		args = append(args, "--effort", q.Effort)
	}
	cmd := exec.CommandContext(ctx, claudeBinary(), args...)
	if err := q.main.apply(cmd); err != nil {
		return err
	}
	cmd.Dir = strings.TrimPrefix(e.Cwd, `\\?\`)
	cmd.Stdin = &buf
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	if err = decodeClaude(out, emit); err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		return err
	}
	return cmd.Wait()
}
func decodeClaude(out io.Reader, emit func(string)) error {
	var err error
	decoder := json.NewDecoder(out)
	for {
		var msg struct {
			Type  string
			Event json.RawMessage
		}
		if err = decoder.Decode(&msg); err != nil {
			break
		}
		var event struct{ Delta struct{ Text string } }
		if msg.Type == "stream_event" && json.Unmarshal(msg.Event, &event) == nil && event.Delta.Text != "" {
			emit(event.Delta.Text)
		}
	}
	if err == io.EOF {
		return nil
	}
	return err
}
