package review

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// Refuse unfinished operations even when status is clean (for instance a
// paused rebase). Never stash, reset, or switch a user's checkout.
func mergeReady(ctx context.Context, dir string) error {
	out, err := git(ctx, dir, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return errors.New("无法核对 Git 工作目录")
	}
	for _, name := range []string{"MERGE_HEAD", "AUTO_MERGE", "CHERRY_PICK_HEAD", "REVERT_HEAD", "BISECT_START", "rebase-merge", "rebase-apply", "sequencer", "index.lock"} {
		if _, err := os.Lstat(filepath.Join(strings.TrimSuffix(string(out), "\n"), name)); !errors.Is(err, os.ErrNotExist) {
			return errors.New("工作目录有未结束的 Git 操作，请处理后重新预演")
		}
	}
	return nil
}

// The bool distinguishes a safe rejection from an uncertain write. Callers
// must never retry an uncertain write automatically.
func (r *Runner) FastForward(ctx context.Context, dir, branch, base, target, revision string) (bool, error) {
	p, err := r.PreviewMerge(ctx, dir, branch, base, target, revision)
	if err != nil {
		return false, err
	}
	if p.Moved || p.Dirty || p.TaskDirty || len(p.Conflicts) != 0 {
		return false, errors.New("分支已移动、存在冲突或目录有改动，请重新预演")
	}
	if err = mergeReady(ctx, dir); err != nil {
		return false, err
	}
	dirs, err := r.targetDirs(ctx, target)
	if err != nil {
		return false, err
	}
	if len(dirs) > 1 || len(dirs) == 1 && filepath.FromSlash(dirs[0]) != r.Repo {
		return false, errors.New("目标分支在其他工作目录使用中，请先在电脑上核对")
	}
	ref := "refs/heads/" + target
	var cmd *exec.Cmd
	if len(dirs) == 0 {
		// Check both refs in one Git transaction. Do not touch the checkout of
		// an unrelated branch, or follow a substituted symbolic reference.
		cmd = gitCommand(ctx, r.Repo, "update-ref", "--no-deref", "-m", "AgentGate approved fast-forward", "--stdin")
		cmd.Stdin = strings.NewReader("verify refs/heads/" + branch + " " + revision + "\nupdate " + ref + " " + revision + " " + base + "\n")
	} else {
		if err = mergeReady(ctx, r.Repo); err != nil {
			return false, err
		}
		// Only use Git's native fast-forward in the primary checkout. In
		// particular, never update its ref behind its index and working files.
		// Ignored files are absent from status. Reject a collision before
		// invoking any write, so the user can move the file and retry.
		added, e := git(ctx, r.Repo, "diff", "--name-only", "-z", "--no-renames", "--diff-filter=A", base, revision, "--")
		if e != nil {
			return false, errors.New("无法检查新增文件")
		}
		for _, path := range strings.Split(string(added), "\x00") {
			if path == "" {
				continue
			}
			if !filepath.IsLocal(path) {
				return false, errors.New("新增文件路径无效")
			}
			if _, e := os.Lstat(filepath.Join(r.Repo, path)); !errors.Is(e, os.ErrNotExist) {
				return false, errors.New("新增路径已存在或无法访问，请检查目标目录中的同名文件（包括被 Git 忽略的文件）。")
			}
		}
		if _, err = git(ctx, r.Repo, "read-tree", "--dry-run", "-m", "-u", base, revision); err != nil {
			return false, errors.New("目标目录有文件可能被覆盖，请先检查本地文件")
		}
		if _, e := git(ctx, r.Repo, "config", "--get", "branch."+target+".mergeOptions"); e == nil {
			return false, errors.New("目标分支有自定义合并选项，请在电脑上处理")
		}
		current, e := git(ctx, r.Repo, "symbolic-ref", "HEAD")
		if e != nil || strings.TrimSuffix(string(current), "\n") != ref {
			return false, errors.New("当前分支已变化，请重新预演")
		}
		cmd = gitCommand(ctx, r.Repo, "-c", "merge.autoStash=false", "merge", "--ff-only", "--no-autostash", "--no-overwrite-ignore", "--no-edit", "--", revision)
	}
	if head, e := r.WorktreeHead(ctx, dir, branch, base); e != nil || head != revision || !r.CleanWorktree(ctx, dir) {
		return false, errors.New("任务分支或目录已变化，请重新预演")
	}
	if current, e := r.targetDirs(ctx, target); e != nil || !slices.Equal(current, dirs) {
		return false, errors.New("目标分支使用情况已变化，请重新预演")
	}
	if len(dirs) == 1 {
		if changed, e := dirty(ctx, r.Repo); e != nil || changed {
			return false, errors.New("目标目录已变化，请重新预演")
		}
	}
	if head, e := r.Target(ctx, target); e != nil || head != base {
		return false, errors.New("目标已变化，请重新预演")
	}
	if err = cmd.Run(); err != nil {
		return true, errors.New("Git 未确认快进成功，请在电脑核对分支和工作目录。系统不会自动重试。")
	}
	if head, e := r.Target(ctx, target); e != nil || head != revision {
		return true, errors.New("无法确认合并后的目标提交，请在电脑核对分支。")
	}
	return true, nil
}
