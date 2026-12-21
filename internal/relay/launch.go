package relay

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/LiQingYu579/agentgate/internal/sshx"
)

//go:embed launch.sh
var launchScript string
var managedName = regexp.MustCompile(`^ag-[0-9a-f]{32}$`)

func socketFor(name string) string {
	return fmt.Sprintf("/tmp/codex-daemon-%d/%x", os.Getuid(), sha256.Sum256([]byte("agentgate-task/"+name)))
}

// Launch passes separate argv entries to tmux. No title, prompt, or gateway
// credentials are interpolated into the shell program or the tmux environment.
func (r Local) Launch(ctx context.Context, name, dir, codex, model, effort, source string) (string, error) {
	if !managedName.MatchString(name) || !filepath.IsAbs(dir) || !filepath.IsAbs(codex) || (source != "" && !threadID.MatchString(source)) {
		return "", errors.New("无法核对主做启动参数")
	}
	cmd := exec.CommandContext(ctx, "tmux", "-S", r.TmuxSocket, "new-session", "-d", "-P", "-F", "#{pid}:#{start_time}:#{session_id}:#{session_created}",
		"-s", name, "-c", dir, "/bin/bash", "-c", launchScript, "agentgate", codex, socketFor(name), model, effort, source, os.Getenv("PATH"))
	cmd.Env = []string{}
	for _, key := range []string{"HOME", "USER", "LOGNAME", "SHELL", "LANG", "PATH", "CODEX_HOME", "TMUX_TMPDIR"} {
		if v, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+v)
		}
	}
	out, err := cmd.Output()
	id := strings.TrimSpace(string(out))
	if err != nil || !sshx.ValidSessionIdentity(id) {
		return "", errors.New("未能新建独立主做，请检查本机 tmux")
	}
	return id, nil
}

// Only release the waiting pane after the SSH host has confirmed its identity.
func (r Local) Activate(ctx context.Context, name, identity string) error {
	missing := errors.New("主做终端已变化，请重新启动")
	if !managedName.MatchString(name) || !sshx.ValidSessionIdentity(identity) {
		return missing
	}
	target := strings.Split(identity, ":")[2] + ":"
	match := "#{==:#{session_name}:#{pid}:#{start_time}:#{session_id}:#{session_created}," + name + ":" + identity + "}"
	out, err := exec.CommandContext(ctx, "tmux", "-S", r.TmuxSocket, "if-shell", "-F", "-t", target, match,
		"set-option -t '"+target+"' @agentgate_ready "+name+" ; display-message -p ready", "display-message -p changed").Output()
	if err != nil || strings.TrimSpace(string(out)) != "ready" {
		return missing
	}
	return nil
}

// An empty new thread has no persistent rollout to resume. Resolve it only
// through this launcher's private socket and the actual foreground process.
func managedTarget(ctx context.Context, name string, args []string, socket, pinned string) (Target, error) {
	wait := errors.New("正在等待独立主做，请打开终端检查登录或目录信任提示")
	if !managedName.MatchString(name) {
		return Target{}, errSelect
	}
	source := ""
	if len(args) > 2 && args[1] == "fork" && threadID.MatchString(args[2]) {
		source = args[2]
		args = args[2:]
	}
	expected := socketFor(name)
	if len(args) < 3 || args[1] != "--remote" || args[2] != "unix://"+expected {
		return Target{}, errSelect
	}
	actual, err := filepath.EvalSymlinks(expected)
	if err != nil || actual != socket || filepath.Dir(actual) != filepath.Dir(expected) || !daemonPath.MatchString(filepath.Base(actual)) {
		return Target{}, wait
	}
	if pinned != "" {
		if pinned == source {
			return Target{}, wait
		}
		return Target{Thread: pinned, socket: socket, pinned: true}, nil
	}
	c, err := dial(ctx, socket)
	if err != nil {
		return Target{}, wait
	}
	defer c.conn.CloseNow()
	thread := c.onlyThread()
	if !threadID.MatchString(thread) || thread == source {
		return Target{}, wait
	}
	return Target{Thread: thread, socket: socket}, nil
}

func (c *client) onlyThread() string {
	return c.loadedThread("")
}

func (c *client) matches(t Target) bool {
	if t.pinned {
		return threadID.MatchString(t.Thread) && c.loadedThread(t.Thread) == t.Thread
	}
	return t.Thread != "" && c.onlyThread() == t.Thread
}

func (c *client) loadedThread(pinned string) string {
	var loaded struct {
		Data       []string
		NextCursor *string
	}
	if err := c.call("thread/loaded/list", map[string]int{"limit": 8}, &loaded); err != nil || loaded.NextCursor != nil {
		return ""
	}
	// A private daemon may briefly load additional threads after dispatch.
	// Never choose one by position when a task has a confirmed binding.
	if pinned != "" {
		for _, id := range loaded.Data {
			if id == pinned {
				return id
			}
		}
		return ""
	}
	if len(loaded.Data) != 1 {
		return ""
	}
	return loaded.Data[0]
}
