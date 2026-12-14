package review

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSubmissionDiffUsesPinnedGitObjects(t *testing.T) {
	root := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", root, "-c", "user.name=QA", "-c", "user.email=qa@example.invalid", "-c", "core.hooksPath=/dev/null"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, path), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run("init", "-q")
	write("code.txt", "before\n")
	write("old name.txt", "unchanged rename\n")
	write("picture.bin", "before\x00")
	run("add", ".")
	run("commit", "-qm", "base")
	base := run("rev-parse", "HEAD")
	write("code.txt", "<script>display as text</script>\n")
	write("picture.bin", "after\x00")
	run("mv", "old name.txt", "新名字.txt")
	run("add", ".")
	run("commit", "-qm", "submission")
	submission := run("rev-parse", "HEAD")
	write("code.txt", "UNSAVED\n")
	r := Runner{Repo: root}
	ctx := context.Background()
	diff, err := r.Changes(ctx, base, submission, nil)
	if err != nil || len(diff.Files) != 3 || diff.Revision != submission || diff.Base != base || diff.Patch != "" {
		t.Fatalf("unexpected diff: %+v %v", diff, err)
	}
	for index, file := range diff.Files {
		preview, err := r.Changes(ctx, base, submission, &index)
		if err != nil {
			t.Fatal(err)
		}
		switch file.Path {
		case "code.txt":
			if file.Added != 1 || file.Deleted != 1 || !strings.Contains(preview.Patch, "+<script>") ||
				!strings.Contains(preview.Patch, "-before") || strings.Contains(preview.Patch, "UNSAVED") ||
				strings.Contains(preview.Patch, "picture.bin") {
				t.Fatalf("wrong pinned patch: %+v", preview)
			}
		case "picture.bin":
			if !file.Binary || preview.Patch != "" {
				t.Fatalf("binary patch: %+v", preview)
			}
		case "新名字.txt":
			if file.OldPath != "old name.txt" || !strings.Contains(preview.Patch, "rename from old name.txt") {
				t.Fatalf("rename: %+v", preview)
			}
		default:
			t.Fatalf("unexpected file: %+v", file)
		}
	}
	legacy, err := r.Changes(ctx, "", submission, nil)
	if err != nil || legacy.Base != base {
		t.Fatalf("legacy base: %+v %v", legacy, err)
	}
	first, err := r.Changes(ctx, "", base, nil)
	if err != nil || first.Base != "" || len(first.Files) != 3 {
		t.Fatalf("initial commit: %+v %v", first, err)
	}
	badIndex := 99
	if _, err := r.Changes(ctx, base, submission, &badIndex); err != ErrDiffFile {
		t.Fatalf("bad index: %v", err)
	}

	write("big.txt", strings.Repeat("synthetic code line to measure the bounded response\n", 10000))
	run("add", "big.txt")
	run("commit", "-qm", "large patch")
	large := run("rev-parse", "HEAD")
	i := 0
	capped, err := r.Changes(ctx, submission, large, &i)
	if err != nil || !capped.Truncated || len(capped.Patch) > maxDiffOutput || !strings.HasSuffix(capped.Patch, "\n") {
		t.Fatalf("bounded patch: truncated=%v length=%d err=%v", capped.Truncated, len(capped.Patch), err)
	}
}
