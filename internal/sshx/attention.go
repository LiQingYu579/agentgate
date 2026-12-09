package sshx

import (
	"bufio"
	"context"
	"io"
	"time"

	"github.com/LiQingYu579/agentgate/internal/attention"
	"golang.org/x/crypto/ssh"
)

// WatchAttention reads the program-status bytes produced by panes. A separate
// tmux control client keeps status tied to a pane and leaves the user's PTY alone.
func WatchAttention(ctx context.Context, client *ssh.Client, name string, publish func([]attention.Item)) {
	if !ValidSessionName(name) {
		return
	}
	command := pathPrefix + "exec tmux -C attach-session -f read-only,ignore-size -t " + QuoteShell("="+name)
	watchAttention(ctx, client, command, publish)
}

func WatchExistingAttention(ctx context.Context, client *ssh.Client, name, identity string, publish func([]attention.Item)) {
	watchAttention(ctx, client, ExistingSessionCommand(name, identity, true), publish)
}

func watchAttention(ctx context.Context, client *ssh.Client, command string, publish func([]attention.Item)) {
	defer publish(nil)
	// The interactive attach may still be creating the tmux session.
	for attempt := 0; attempt < 3 && ctx.Err() == nil; attempt++ {
		if watchTmux(ctx, client, command, publish) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(300 * time.Millisecond):
		}
	}
}

func watchTmux(ctx context.Context, client *ssh.Client, command string, publish func([]attention.Item)) bool {
	sess, err := client.NewSession()
	if err != nil {
		return false
	}
	defer sess.Close()
	stop := context.AfterFunc(ctx, func() { sess.Close() })
	defer stop()
	stdin, err := sess.StdinPipe()
	if err != nil {
		return false
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		return false
	}
	sess.Stderr = io.Discard
	if err := sess.Start(command); err != nil {
		return false
	}
	defer sess.Wait()
	watchCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			if _, err := io.WriteString(stdin, attention.InventoryCommand); err != nil {
				return
			}
			select {
			case <-watchCtx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	tracker := attention.NewTracker()
	reader := bufio.NewScanner(stdout)
	reader.Buffer(make([]byte, 8<<10), 256<<10)
	attached := false
	for reader.Scan() {
		if tracker.Feed(reader.Text(), time.Now()) {
			attached = true
			publish(tracker.Items())
		}
	}
	// End the control client even if a line exceeds the scanner limit.
	stdin.Close()
	sess.Close()
	return attached
}
