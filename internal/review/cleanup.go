package review

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
)

// CheckCleanup only accepts the registered linked worktree of a merged task.
// Git's own worktree remove can discard ignored files, so inspect those too.
func (r *Runner) CheckCleanup(ctx context.Context, dir, branch, base, target, revision string) error {
	invalid := errors.New("任务目录、分支或已审提交已变化，请在电脑上核对")
	if info, err := os.Lstat(filepath.Dir(dir)); err != nil || !info.IsDir() {
		return invalid
	}
	if info, err := os.Lstat(filepath.Join(dir, ".git")); err != nil || !info.Mode().IsRegular() {
		return invalid
	}
	dirs, err := r.targetDirs(ctx, branch)
	if err != nil || len(dirs) != 1 || filepath.FromSlash(dirs[0]) != dir || dir == r.Repo {
		return invalid
	}
	if head, err := r.WorktreeHead(ctx, dir, branch, base); err != nil || head != revision {
		return invalid
	}
	head, err := r.Target(ctx, target)
	if err != nil {
		return err
	}
	if _, err = git(ctx, r.Repo, "merge-base", "--is-ancestor", revision, head); err != nil {
		return errors.New("目标分支已不包含这次交付，请保留任务目录")
	}
	if err = mergeReady(ctx, dir); err != nil {
		return err
	}
	if changed, e := dirty(ctx, dir); e != nil || changed {
		return errors.New("有未提交或未跟踪的文件，请先另存并核对任务目录")
	}
	// Do not trust a clean status if the index hides local modifications.
	files, e := git(ctx, dir, "ls-files", "-v", "-z")
	if e != nil {
		return invalid
	}
	for _, entry := range bytes.Split(files, []byte{0}) {
		if len(entry) > 0 && entry[0] != 'H' {
			return errors.New("索引含跳过检查的文件，请在电脑上核对")
		}
	}
	others, e := git(ctx, dir, "ls-files", "--others", "-z")
	if e != nil || len(others) != 0 {
		return errors.New("有额外文件（包括 Git 忽略的文件），请先移出再清理")
	}
	return nil
}

func (r *Runner) RemoveWorktree(ctx context.Context, dir string) error {
	_, err := git(ctx, r.Repo, "worktree", "remove", "--", dir)
	return err
}
