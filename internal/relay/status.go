package relay

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
)

type LeadStatus struct {
	State      string `json:"state"`
	Detail     string `json:"detail"`
	Thread     string `json:"thread,omitempty"`
	Command    string `json:"command,omitempty"`
	SourceTask int64  `json:"source_task,omitempty"`
}

var scriptPath = regexp.MustCompile(`^/[A-Za-z0-9_./-]+$`)

func resumeCommand(thread string) string {
	if !threadID.MatchString(thread) {
		return ""
	}
	// Only use the installed gateway's companion script, never the task checkout.
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		if filepath.Base(dir) == "bin" {
			dir = filepath.Dir(dir)
		}
		path := filepath.Join(dir, "scripts", "resume-lead.sh")
		if st, err := os.Lstat(path); err == nil && st.Mode().IsRegular() && scriptPath.MatchString(path) {
			return "bash " + path + " " + thread
		}
	}
	return "codex resume " + thread
}

// Inspect never starts a turn. A different task's thread is a suggestion only
// and is never used to identify a running Codex or change a delivery target.
func (r Local) Inspect(ctx context.Context, name, identity string, task, source int64, thread string) LeadStatus {
	pinned := ""
	if task == source && managedName.MatchString(name) {
		pinned = thread
	}
	target, err := r.ResolveBound(ctx, name, identity, pinned)
	if errors.Is(err, errShell) {
		status := LeadStatus{State: "shell", Detail: "请先在主做终端启动 Codex，再用完整对话 ID 接回。"}
		if cmd := resumeCommand(thread); cmd != "" && source > 0 {
			status.Command, status.SourceTask, status.Thread = cmd, source, thread
			status.Detail = "主做已回到命令行，请在终端接回原对话。"
			if source != task {
				status.Detail = "此任务尚未绑定对话。可选择沿用同一终端的历史对话。"
			}
		}
		return status
	}
	if errors.Is(err, errSelect) {
		return LeadStatus{State: "unbound", Detail: "当前 Codex 未指定对话 ID。等工作结束后退出，再用完整 ID 接回。"}
	}
	if err != nil {
		return LeadStatus{State: "unavailable", Detail: err.Error()}
	}
	if source == task && thread != target.Thread {
		return LeadStatus{State: "mismatch", Detail: "当前对话与本任务不符。请等工作结束后退出，再接回本任务对话。"}
	}
	c, state, detail := probe(ctx, target)
	if c != nil {
		c.conn.CloseNow()
	}
	return LeadStatus{State: state, Detail: detail, Thread: target.Thread}
}
