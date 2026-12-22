package review

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Branch struct {
	Name string `json:"name"`
	Head string `json:"head"`
}

func (r *Runner) Branches(ctx context.Context) ([]Branch, error) {
	// Only local branch refs returned by Git can be selected. Never evaluate a user revspec.
	data, err := git(ctx, r.Repo, "for-each-ref", "--format=%(refname:strip=2)%00%(objectname)%00%(HEAD)%00%(symref)", "refs/heads/")
	if err != nil {
		return nil, errors.New("无法读取本地分支")
	}
	branches := []Branch{}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Split(line, "\x00")
		if len(fields) != 4 || fields[3] != "" || !validRevision.MatchString(fields[1]) {
			continue
		}
		name := fields[0]
		if name == "" || !utf8.ValidString(name) || strings.HasPrefix(strings.ToLower(name), "agentgate/") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
			continue
		}
		b := Branch{Name: name, Head: fields[1]}
		if fields[2] == "*" {
			branches = append([]Branch{b}, branches...)
		} else {
			branches = append(branches, b)
		}
	}
	return branches, nil
}

func (r *Runner) Target(ctx context.Context, name string) (string, error) {
	branches, err := r.Branches(ctx)
	if err != nil {
		return "", err
	}
	for _, b := range branches {
		if b.Name == name {
			return b.Head, nil
		}
	}
	return "", errors.New("目标分支不可用，请重新核对项目和本地分支")
}

type Preview struct {
	Target    string   `json:"target"`
	Head      string   `json:"head"`
	Base      string   `json:"base"`
	Revision  string   `json:"revision"`
	Moved     bool     `json:"moved"`
	Dirty     bool     `json:"dirty"`
	TaskDirty bool     `json:"task_dirty"`
	Conflicts []string `json:"conflicts"`
}

func dirty(ctx context.Context, dir string) (bool, error) {
	data, err := git(ctx, dir, "--no-optional-locks", "-c", "core.fsmonitor=false", "status", "--porcelain", "--untracked-files=normal", "--ignore-submodules=none")
	if err != nil {
		return false, errors.New("无法核对工作区状态")
	}
	return len(data) > 0, nil
}

func (r *Runner) targetDirs(ctx context.Context, name string) ([]string, error) {
	var dirs []string
	data, err := git(ctx, r.Repo, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, errors.New("无法核对目标工作目录")
	}
	for _, record := range strings.Split(string(data), "\x00\x00") {
		fields := strings.Split(record, "\x00")
		for _, f := range fields {
			if f == "branch refs/heads/"+name && strings.HasPrefix(fields[0], "worktree ") {
				dirs = append(dirs, strings.TrimPrefix(fields[0], "worktree "))
			}
		}
	}
	return dirs, nil
}

func (r *Runner) targetDirty(ctx context.Context, name string) (bool, error) {
	dirs, err := r.targetDirs(ctx, name)
	if err != nil {
		return false, err
	}
	for _, d := range dirs {
		changed, e := dirty(ctx, d)
		if changed || e != nil {
			return changed, e
		}
	}
	return false, nil
}

func (r *Runner) PreviewMerge(ctx context.Context, dir, branch, base, target, revision string) (Preview, error) {
	var p Preview
	head, err := r.Target(ctx, target)
	if err != nil {
		return p, err
	}
	verify := func() error {
		current, err := r.WorktreeHead(ctx, dir, branch, base)
		if err != nil {
			return err
		}
		if current != revision || current == base {
			return errors.New("任务分支与已交付的提交不符，请重新交付后再预演")
		}
		return nil
	}
	if err = verify(); err != nil {
		return p, err
	}
	p = Preview{Target: target, Head: head, Base: base, Revision: revision, Moved: head != base, Conflicts: []string{}}
	// merge-tree writes objects. Put those in a disposable bare clone with read-only access
	// to the source objects through alternates. Never check out or update the real target.
	tmp, err := os.MkdirTemp("", "agentgate-preview-")
	if err != nil {
		return p, errors.New("无法准备预演目录")
	}
	defer os.RemoveAll(tmp)
	scratch := filepath.Join(tmp, "preview.git")
	if _, err = git(ctx, r.Repo, "clone", "--bare", "--shared", "--template=", "--quiet", "--", r.Repo, scratch); err != nil {
		return p, errors.New("无法建立预演副本")
	}
	out, err := git(ctx, scratch, "merge-tree", "--write-tree", "--no-messages", "--name-only", "-z", head, revision)
	var exit *exec.ExitError
	conflicting := errors.As(err, &exit) && exit.ExitCode() == 1
	records := bytes.Split(out, []byte{0})
	if err != nil && !conflicting || len(records) < 2 || !validRevision.Match(records[0]) {
		return p, errors.New("预演未完成，请核对共同历史及 Git 版本（建议 2.43 以上）")
	}
	if conflicting {
		for _, path := range records[1:] {
			if len(path) == 0 {
				break
			}
			name := string(path)
			if !utf8.Valid(path) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
				name = strconv.Quote(name)
			}
			p.Conflicts = append(p.Conflicts, name)
		}
		if len(p.Conflicts) == 0 {
			return p, errors.New("检测到合并冲突，但无法解析文件列表")
		}
	}
	if p.Dirty, err = r.targetDirty(ctx, target); err != nil {
		return p, err
	}
	if p.TaskDirty, err = dirty(ctx, dir); err != nil {
		return p, err
	}
	if err = verify(); err != nil {
		return p, err
	}
	if end, e := r.Target(ctx, target); e != nil || end != head {
		return p, errors.New("预演期间目标分支已变化，请重新预演")
	}
	return p, nil
}
