package relay

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLaunchWaitsForVerifiedSession(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	dir := t.TempDir()
	local := Local{TmuxSocket: filepath.Join(dir, "sock")}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	// A stand-in that records only that the daemon was asked to start.
	binary := filepath.Join(dir, "fake")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\ntouch started\n"), 0700); err != nil {
		t.Fatal(err)
	}
	name := "ag-" + strings.Repeat("c", 32)
	id, err := local.Launch(ctx, name, dir, binary, "abc", "medium", "")
	if err != nil {
		t.Fatal(err)
	}
	defer exec.Command("tmux", "-S", local.TmuxSocket, "kill-server").Run()
	if local.Activate(ctx, name, id+"0") == nil {
		t.Fatal("accepted stale identity")
	}
	if _, err = os.Stat(filepath.Join(dir, "started")); !os.IsNotExist(err) {
		t.Fatal("unverified launch")
	}
	if err := local.Activate(ctx, name, id); err != nil {
		t.Fatal(err)
	}
	for ctx.Err() == nil {
		if _, err = os.Stat(filepath.Join(dir, "started")); err == nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("verified session did not start")
}
