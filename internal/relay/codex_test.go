package relay

import (
	"fmt"
	"strings"
	"testing"
)

func TestDaemonMustBeTheForegroundCodexPeer(t *testing.T) {
	socket := "/tmp/codex-daemon-1000/" + strings.Repeat("a", 64)
	rows := fmt.Sprintf(`u_str ESTAB 0 0 * 400 * 401 users:(("codex",pid=123,fd=8))
u_str ESTAB 0 0 %s 401 * 400 users:(("codex",pid=456,fd=9))
u_str ESTAB 0 0 %s 999 * 998 users:(("codex",pid=567,fd=3))`, socket, socket)
	if got := connectedDaemon(rows, 123, 1000); got != socket {
		t.Fatalf("want connected daemon, got %q", got)
	}
	if got := connectedDaemon(rows, 12, 1000); got != "" {
		t.Fatal("must not use another foreground process's daemon")
	}
	if got := connectedDaemon(rows, 123, 1001); got != "" {
		t.Fatal("must not use a daemon in a different account's directory")
	}
	if got := connectedDaemon(strings.Replace(rows, "* 400 users:", "* 402 users:", 1), 123, 1000); got != "" {
		t.Fatal("must require matching peer endpoints")
	}
}

func TestResumeRequiresExplicitThread(t *testing.T) {
	id := "01234567-89ab-cdef-0123-456789abcdef"
	if got := resumedThread([]string{"codex", "resume", id, "--remote", "unix://"}); got != id {
		t.Fatalf("want explicit resume thread, got %q", got)
	}
	for _, args := range [][]string{
		{"codex", "resume", "--last", id}, {"codex", id}, {"codex", "resume", "task-name"},
	} {
		if got := resumedThread(args); got != "" {
			t.Fatalf("inferred %q from %v", got, args)
		}
	}
}
