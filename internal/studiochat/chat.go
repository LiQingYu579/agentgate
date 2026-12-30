package studiochat

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"os/exec"
	"strings"
	"time"
)

func Answer(w http.ResponseWriter, r *http.Request, dir, model string, read func(context.Context, string) (string, error)) {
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
		if read == nil {
			http.Error(w, "不支持文件附件", 400)
			return
		}
		content, err := read(ctx, req.File)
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
	args := []string{"exec", "--json", "--ephemeral", "--sandbox", "read-only"}
	if model != "" {
		args = append(args, "--model", model)
	}
	cmd := exec.CommandContext(ctx, "codex", append(args, "-")...)
	cmd.Dir = dir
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
