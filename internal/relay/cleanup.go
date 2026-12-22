package relay

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// CheckIdle never terminates a session. An idle shell, including a detached
// one, may still own the task directory. Also check other local processes.
func (r Local) CheckIdle(ctx context.Context, name, identity, dir string) error {
	unavailable := errors.New("无法核实任务会话，请在服务器上检查 tmux")
	if _, err := exec.LookPath("tmux"); err != nil || runtime.GOOS != "linux" || !filepath.IsAbs(r.TmuxSocket) {
		return unavailable
	}
	out, err := exec.CommandContext(ctx, "tmux", "-N", "-S", r.TmuxSocket, "list-sessions", "-F", "#{pid}:#{start_time}:#{session_id}:#{session_created}|#{session_name}").Output()
	if err != nil {
		// The last session closing may leave a stale Unix socket.
		d := net.Dialer{Timeout: time.Second}
		conn, e := d.DialContext(ctx, "unix", r.TmuxSocket)
		if e == nil {
			conn.Close()
			return unavailable
		}
		if !errors.Is(e, os.ErrNotExist) && !errors.Is(e, syscall.ECONNREFUSED) {
			return unavailable
		}
	} else {
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			id, n, ok := strings.Cut(line, "|")
			if !ok {
				return unavailable
			}
			if n == name || id == identity {
				return errors.New("主做终端仍在运行。请先保存工作，退出 Codex，再在该终端输入 exit 结束会话。仅关闭网页不会退出。")
			}
		}
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return unavailable
	}
	for _, entry := range entries {
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		cwd, e := os.Readlink(filepath.Join("/proc", entry.Name(), "cwd"))
		if e == nil && (cwd == dir || strings.HasPrefix(cwd, dir+"/")) {
			return errors.New("仍有进程在使用任务目录，请退出相关程序或切换目录后再检查")
		}
	}
	return ctx.Err()
}
