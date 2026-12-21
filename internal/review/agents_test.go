//go:build !windows

package review

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LiQingYu579/agentgate/internal/store"
)

func TestSelectedAdapters(t *testing.T) {
	repo := t.TempDir()
	run := func(args ...string) string {
		out, e := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=QA", "-c", "user.email=test@example.invalid", "-c", "core.hooksPath=/dev/null"}, args...)...).CombinedOutput()
		if e != nil {
			t.Fatalf("git: %v %s", e, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(p, s string) {
		if err := os.WriteFile(p, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run("init", "-q")
	run("commit", "--allow-empty", "-qm", "start")
	base := run("rev-parse", "HEAD")
	write(filepath.Join(repo, "file"), "pinned\n")
	run("add", "file")
	run("commit", "-qm", "end")
	job := store.ReviewJob{Base: base, Revision: run("rev-parse", "HEAD"), ReviewAgent: "codex", ReviewModel: "second", ReviewEffort: "high"}
	write(filepath.Join(repo, "file"), "UNSAVED\n")
	bin := filepath.Join(t.TempDir(), "cli")
	write(bin, `#!/bin/sh
set -eu
case "$1" in
-a)
 case "$*" in *'-m second -c model_reasoning_effort="high" -') ;; *) exit 1;; esac
 while [ "$1" != "-o" ]; do shift; done
 echo "custom codex" > "$2";;
-p)
 test "$2" = --bare && test "$3" = --tools && test -z "$4" || exit 1
 test "$ANTHROPIC_API_KEY" = fake
 test -z "${OPENAI_API_KEY-}"
 test ! -e file
 data=$(cat)
 echo "$data" | grep -q '^+pinned'
 if echo "$data" | grep -q UNSAVED; then exit 1; fi
 echo '{"type":"result","subtype":"success","is_error":false,"result":"diff OK"}';;
*) exit 1;;
esac
`)
	if err := os.Chmod(bin, 0700); err != nil {
		t.Fatal(err)
	}
	r := Runner{Repo: repo, Codex: bin}
	ctx := context.Background()
	if got := r.RunSelected(ctx, job); got.Result != "custom codex" {
		t.Fatal(got)
	}
	job.ReviewAgent = "claude"
	job.ReviewModel = ""
	job.ReviewEffort = ""
	key := filepath.Join(t.TempDir(), "key")
	t.Setenv("AG_REVIEW_CLAUDE", bin)
	t.Setenv("AG_REVIEW_CLAUDE_KEY_FILE", key)
	t.Setenv("OPENAI_API_KEY", "do-not-forward")
	if got := r.RunSelected(ctx, job); got.State != "failed" {
		t.Fatal(got)
	}
	write(key, "fake")
	if got := r.RunSelected(ctx, job); !strings.Contains(got.Result, "diff OK") || len(got.Commands) > 0 {
		t.Fatal(got)
	}
	write(bin, "#!/bin/sh\necho '{\"type\":\"result\",\"is_error\":true,\"subtype\":\"success\",\"result\":\"fake\"}'\n")
	if got := r.RunSelected(ctx, job); got.State != "failed" {
		t.Fatal(got)
	}
	write(bin, `#!/bin/sh
echo '{"type":"item.completed","item":{"type":"command_execution","command":"git status","exit_code":0}}'
echo 'private diagnostic' >&2
exit 17
`)
	job.ReviewAgent = "codex"
	if got := r.RunSelected(ctx, job); got.State != "failed" || got.Verdict != "" || len(got.Commands) != 1 || !strings.Contains(got.Error, "17") || strings.Contains(got.Error, "private") {
		t.Fatal(got)
	}
	job.ReviewAgent = "manual"
	if got := r.RunSelected(ctx, job); got.State != "failed" {
		t.Fatal(got)
	}
}
