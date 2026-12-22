package review

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

func (r *Runner) BaseRevision(ctx context.Context) (string, error) {
	return commitAt(ctx, r.Repo)
}

func commitAt(ctx context.Context, dir string) (string, error) {
	output, err := git(ctx, dir, "rev-parse", "--verify", "HEAD^{commit}")
	sha := strings.TrimSpace(string(output))
	if err != nil || !validRevision.MatchString(sha) {
		return "", errors.New("无法读取 Git 工作目录的当前提交")
	}
	return sha, nil
}

func (r *Runner) PrepareWorktree(ctx context.Context, dir, branch, base string) error {
	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return errors.New("无法建立任务工作目录的上级目录")
	}
	if info, err := os.Lstat(parent); err != nil || !info.IsDir() {
		return errors.New("任务工作目录的上级路径不可用")
	}
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		if !hasRevision(ctx, r.Repo, base) {
			return errors.New("任务的起点提交已不可用")
		}
		if _, err := git(ctx, r.Repo, "worktree", "add", "--quiet", "-b", branch, "--", dir, base); err != nil {
			// Another request might have created the same worktree. Verify it
			// below, and keep any pre-existing path or branch intact.
			if _, statErr := os.Lstat(dir); statErr != nil {
				return errors.New("无法建立任务工作目录，请核对同名分支和 Git 配置")
			}
		}
	}
	_, err := r.WorktreeHead(ctx, dir, branch, base)
	return err
}

// WorktreeHead binds a delivery to the task's actual directory, Git repository,
// checked-out branch, and starting commit. A sibling branch's SHA is insufficient.
func (r *Runner) WorktreeHead(ctx context.Context, dir, branch, base string) (string, error) {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return "", errors.New("任务工作目录尚未准备好")
	}
	top, err := git(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil || filepath.FromSlash(strings.TrimSpace(string(top))) != dir {
		return "", errors.New("任务工作目录与 Git 记录不一致")
	}
	common, err := git(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	repository, repoErr := git(ctx, r.Repo, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil || repoErr != nil || filepath.Clean(strings.TrimSpace(string(common))) != filepath.Clean(strings.TrimSpace(string(repository))) {
		return "", errors.New("任务工作目录属于另一个 Git 仓库")
	}
	current, err := git(ctx, dir, "symbolic-ref", "HEAD")
	if err != nil || strings.TrimSpace(string(current)) != "refs/heads/"+branch {
		return "", errors.New("请切回该任务自己的 Git 分支")
	}
	head, err := commitAt(ctx, dir)
	if err != nil {
		return "", err
	}
	if !validRevision.MatchString(base) {
		return "", errors.New("任务没有有效的 Git 起点")
	}
	if _, err := git(ctx, dir, "merge-base", "--is-ancestor", base, head); err != nil {
		return "", errors.New("当前提交没有继承此任务的 Git 起点")
	}
	return head, nil
}

// CheckTaskBranch also checks branches retained after worktree cleanup.
func (r *Runner) CheckTaskBranch(ctx context.Context, branch, base, revision string) error {
	ref := "refs/heads/" + branch
	if _, err := git(ctx, r.Repo, "show-ref", "--verify", "--quiet", ref); err != nil {
		return errors.New("任务分支尚未创建或未恢复")
	}
	for _, sha := range []string{base, revision} {
		if sha == "" {
			continue
		}
		if !validRevision.MatchString(sha) {
			return errors.New("任务提交号无效")
		}
		if _, err := git(ctx, r.Repo, "merge-base", "--is-ancestor", sha, ref); err != nil {
			return errors.New("任务分支缺少起点或最近交付提交")
		}
	}
	return nil
}

func (r *Runner) CleanWorktree(ctx context.Context, dir string) bool {
	out, err := git(ctx, dir, "status", "--porcelain", "--untracked-files=normal")
	return err == nil && len(out) == 0
}
