package main

import (
	"bufio"
	"context"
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
	scan := bufio.NewScanner(io.LimitReader(f, 256<<10))
	scan.Buffer(nil, 256<<10)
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
func (e entry) askClaude(ctx context.Context, text string) error {
	cmd := exec.CommandContext(ctx, claudeBinary(), "-p", "--bare", "--tools", "", "--strict-mcp-config", "--permission-mode", "dontAsk", "--resume", e.session)
	cmd.Dir = e.Cwd
	cmd.Stdin = strings.NewReader(text)
	return cmd.Run()
}
