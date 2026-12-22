package relay

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCleanupRequiresIdleTerminalAndDirectory(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	dir := t.TempDir()
	socket := filepath.Join(t.TempDir(), "mux")
	local := Local{TmuxSocket: socket}
	if err := local.CheckIdle(ctx, "lead", "", dir); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, "tmux", "-S", socket, "-f", "/dev/null", "new-session", "-d", "-s", "lead", "-c", t.TempDir(), "/bin/sh")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("start temporary tmux: %v %s", err, out)
	}
	defer exec.Command("tmux", "-S", socket, "kill-server").Run()
	if err := local.CheckIdle(ctx, "lead", "", t.TempDir()); err == nil || !strings.Contains(err.Error(), "主做终端") {
		t.Fatalf("active session: %v", err)
	}
	// tmux can return before the pane's shell has changed its directory.
	// Use a separate child whose cwd is set before Start returns.
	child := exec.CommandContext(ctx, "sleep", "30")
	child.Dir = dir
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = child.Process.Kill()
		_ = child.Wait()
	}()
	if err := local.CheckIdle(ctx, "other", "", dir); err == nil || !strings.Contains(err.Error(), "进程") {
		t.Fatalf("active directory: %v", err)
	}
}
