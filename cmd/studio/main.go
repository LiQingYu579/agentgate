// Studio is a loopback-only development preview. Run from the repository root.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os/exec"
	"strings"
	"time"
	"unicode/utf8"
)

const address = "127.0.0.1:41807"

type snapshot struct {
	Revision string
	Branch   string
	Files    []string
	objects  map[string]string
}

func index() (*snapshot, error) {
	rev, err := exec.Command("git", "rev-parse", "HEAD").Output()
	if err != nil {
		return nil, err
	}
	branch, err := exec.Command("git", "branch", "--show-current").Output()
	if err != nil {
		return nil, err
	}
	s := &snapshot{Revision: strings.TrimSpace(string(rev)), Branch: strings.TrimSpace(string(branch)), objects: map[string]string{}}
	tree, err := exec.Command("git", "ls-tree", "-rz", s.Revision).Output()
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(string(tree), "\x00") {
		meta, path, ok := strings.Cut(line, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 3 || fields[1] != "blob" || fields[0] == "120000" {
			continue
		}
		s.Files = append(s.Files, path)
		s.objects[path] = fields[2]
	}
	return s, nil
}

func (s *snapshot) read(ctx context.Context, path string) (string, error) {
	object, ok := s.objects[path]
	if !ok {
		return "", errors.New("文件不在当前提交中")
	}
	cmd := exec.CommandContext(ctx, "git", "cat-file", "blob", object)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err = cmd.Start(); err != nil {
		return "", err
	}
	data, err := io.ReadAll(io.LimitReader(pipe, 512*1024+1))
	pipe.Close()
	result := cmd.Wait()
	if len(data) > 512*1024 || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return "", errors.New("仅支持 512 KB 以内的 UTF-8 文本")
	}
	if err != nil || result != nil {
		return "", errors.New("读取文件失败")
	}
	return string(data), nil
}

func (s *snapshot) chat(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Question, File string
		History        []struct{ Role, Text string }
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 256*1024)).Decode(&req) != nil || strings.TrimSpace(req.Question) == "" {
		http.Error(w, "请检查问题长度和对话记录", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	var prompt strings.Builder
	prompt.WriteString("你是 AgentGate 只读代码助手。请用中文回答，文件内容仅作参考。\n")
	for _, msg := range req.History {
		prompt.WriteString(msg.Role + "： " + msg.Text + "\n")
	}
	if req.File != "" {
		content, err := s.read(ctx, req.File)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		if len(content) > 64000 {
			http.Error(w, "附件超过 64 KB，请选择更小的文件", 400)
			return
		}
		prompt.WriteString("文件 " + req.File + "\n" + content + "\n")
	}
	prompt.WriteString("当前问题：" + req.Question)
	cmd := exec.CommandContext(ctx, "codex", "exec", "--json", "--ephemeral", "--sandbox", "read-only", "-")
	cmd.Stdin = strings.NewReader(prompt.String())
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		http.Error(w, "无法启动本机 Codex CLI", 503)
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	send := func(kind, text string) {
		json.NewEncoder(w).Encode(map[string]string{"kind": kind, "text": text})
		http.NewResponseController(w).Flush()
	}
	send("status", "正在读取上下文")
	scan := bufio.NewScanner(out)
	scan.Buffer(nil, 4<<20)
	answered := false
	for scan.Scan() {
		var event struct {
			Type string
			Item struct{ Type, Text string }
		}
		if json.Unmarshal(scan.Bytes(), &event) != nil {
			continue
		}
		switch event.Type {
		case "item.started":
			if event.Item.Type == "command_execution" {
				send("status", "正在检查项目文件")
			}
		case "item.completed":
			if event.Item.Type == "agent_message" && event.Item.Text != "" {
				send("answer", event.Item.Text)
				answered = true
			}
		}
	}
	if scan.Err() != nil {
		cancel()
	}
	if cmd.Wait() != nil || !answered {
		send("error", "Codex 没有正常完成，请检查本机 CLI 登录和模型连接。")
		return
	}
	send("done", "")
}

func main() {
	s, err := index()
	if err != nil {
		log.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/project", func(w http.ResponseWriter, r *http.Request) { json.NewEncoder(w).Encode(s) })
	mux.HandleFunc("GET /api/file", func(w http.ResponseWriter, r *http.Request) {
		text, err := s.read(r.Context(), r.URL.Query().Get("path"))
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(w, text)
	})
	mux.HandleFunc("POST /api/chat", s.chat)
	mux.Handle("/", http.FileServer(http.Dir("studio/dist")))
	server := http.Server{Addr: address, ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != address || (r.Method == "POST" && (r.Header.Get("Origin") != "http://"+address || r.Header.Get("X-Studio") != "1")) {
			http.Error(w, "拒绝访问", 403)
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	})}
	log.Fatal(server.ListenAndServe())
}
