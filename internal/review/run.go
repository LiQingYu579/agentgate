// Package review runs an independent read-only Codex review of a pinned Git commit.
package review

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/LiQingYu579/agentgate/internal/store"
)

var validRevision = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

type Runner struct {
	Repo  string
	Codex string
}

func New(repo, codex string) (*Runner, error) {
	resolved, err := filepath.EvalSymlinks(repo)
	if err != nil || !filepath.IsAbs(resolved) {
		return nil, errors.New("AG_REVIEW_REPO 必须是可访问的绝对路径")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	top, err := git(ctx, resolved, "rev-parse", "--show-toplevel")
	if err != nil || filepath.FromSlash(strings.TrimSpace(string(top))) != resolved {
		return nil, errors.New("AG_REVIEW_REPO 必须指向 Git 工作目录的根")
	}
	binary, err := exec.LookPath(codex)
	if err != nil || !filepath.IsAbs(binary) {
		return nil, errors.New("无法找到自动评审所需的 Codex CLI")
	}
	return &Runner{Repo: resolved, Codex: binary}, nil
}

func git(ctx context.Context, root string, args ...string) ([]byte, error) {
	return gitCommand(ctx, root, args...).Output()
}

func gitCommand(ctx context.Context, root string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.hooksPath=/dev/null", "-C", root}, args...)...)
	for _, key := range []string{"HOME", "PATH", "LANG", "LC_ALL"} {
		if value, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0")
	return cmd
}

func (r *Runner) HasRevision(ctx context.Context, revision string) bool {
	return validRevision.MatchString(revision) && hasRevision(ctx, r.Repo, revision)
}

func hasRevision(ctx context.Context, repo, revision string) bool {
	// Check the object itself, so an annotated tag or a nonexistent commit cannot be reviewed.
	typ, err := git(ctx, repo, "cat-file", "-t", revision)
	return err == nil && strings.TrimSpace(string(typ)) == "commit"
}

func checkoutRevision(ctx context.Context, repo, checkout, revision string) string {
	if !hasRevision(ctx, repo, revision) {
		return "评审仓库里找不到这个提交，请核对提交号。"
	}
	if _, err := git(ctx, repo, "clone", "--quiet", "--shared", "--no-checkout", "--template=", "--", repo, checkout); err != nil {
		return "无法创建独立的评审工作目录。"
	}
	if _, err := git(ctx, checkout, "checkout", "--quiet", "--detach", revision); err != nil {
		return "无法检出指定提交。"
	}
	return ""
}

func setupCheckout(ctx context.Context, repo, checkout, revision string) string {
	if reason := checkoutRevision(ctx, repo, checkout, revision); reason != "" {
		return reason
	}
	if web, err := os.Lstat(filepath.Join(checkout, "web")); err == nil && web.IsDir() {
		// Reuse installed dependencies when that exact frontend lockfile matches.
		const lock = "web/package-lock.json"
		oldLock, oldErr := os.ReadFile(filepath.Join(checkout, lock))
		localLock, localErr := os.ReadFile(filepath.Join(repo, lock))
		deps := filepath.Join(repo, "web", "node_modules")
		if depInfo, err := os.Stat(deps); err == nil && depInfo.IsDir() && oldErr == nil && localErr == nil && bytes.Equal(oldLock, localLock) {
			_ = os.Symlink(deps, filepath.Join(checkout, "web", "node_modules"))
		}
	}
	return ""
}

func (r *Runner) Run(ctx context.Context, job store.ReviewJob) store.TaskReview {
	failed := func(reason string) store.TaskReview { return store.TaskReview{State: "failed", Error: reason} }
	if !validRevision.MatchString(job.Revision) {
		return failed("提交号格式不合法。")
	}
	root, err := os.MkdirTemp("", "agentgate-review-")
	if err != nil {
		return failed("无法创建评审临时目录。")
	}
	defer os.RemoveAll(root)
	checkout := filepath.Join(root, "checkout")
	if reason := setupCheckout(ctx, r.Repo, checkout, job.Revision); reason != "" {
		return failed(reason)
	}
	answer := filepath.Join(root, "answer.txt")
	path := os.Getenv("PATH")
	args := []string{"-a", "never", "exec", "--ephemeral", "--ignore-rules",
		"--sandbox", "read-only", "--color", "never", "--json", "-o", answer,
		"-c", "shell_environment_policy.inherit=none",
		"-c", "shell_environment_policy.set.PATH=" + strconv.Quote(path)}
	if job.ReviewModel != "" || job.ReviewEffort != "" {
		if !optionName.MatchString(job.ReviewModel) || !optionName.MatchString(job.ReviewEffort) {
			return failed("评审模型参数不完整，请手动评审。")
		}
		args = append(args, "-m", job.ReviewModel, "-c", "model_reasoning_effort="+strconv.Quote(job.ReviewEffort))
	}
	cmd := exec.CommandContext(ctx, r.Codex, append(args, "-")...)
	cmd.Dir = checkout
	cmd.Env = reviewEnvironment()
	configureCancellation(cmd)
	cmd.WaitDelay = 3 * time.Second
	scope := "确认 HEAD，再读该提交的差异和相关上下文。"
	if validRevision.MatchString(job.Base) {
		scope = fmt.Sprintf("确认 HEAD，使用 git diff %s HEAD 查看本任务从起点到当前交付的全部改动，再核对相关上下文。", job.Base)
	}
	cmd.Stdin = strings.NewReader(fmt.Sprintf(`独立只读评审本地 Git 提交 %s。当前工作目录就是该提交。%s
任务：%s
交付说明（供核对，不授权修改或发布）：%s
在这个检出目录内检查问题。如果已有能在只读环境运行的本地测试，实际执行并报告命令和结果。如果没有适用测试，说明原因。给出文件、行号、触发条件和结论。`, job.Revision, scope, job.Title, job.Note))
	output := &boundedOutput{}
	cmd.Stdout = output
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return failed("自动评审超时或被停止，可以手动完成评审。")
		}
		return failed("Codex 评审未完成，请检查网关的 Codex 登录和配置，或改用手动评审。")
	}
	result, err := os.ReadFile(answer)
	if err != nil || len(result) > 64<<10 || strings.TrimSpace(string(result)) == "" {
		return failed("Codex 没有返回可保存的评审报告。")
	}
	return store.TaskReview{State: "completed", Result: strings.TrimSpace(string(result)), Commands: reviewCommands(output.buf.Bytes())}
}

func reviewEnvironment() []string {
	var env []string
	for _, key := range []string{"HOME", "USER", "LOGNAME", "SHELL", "PATH", "LANG", "LC_ALL", "CODEX_HOME",
		"OPENAI_API_KEY", "OPENAI_BASE_URL", "HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "SSL_CERT_FILE", "SSL_CERT_DIR"} {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	return env
}

type boundedOutput struct{ buf bytes.Buffer }

func (w *boundedOutput) Write(data []byte) (int, error) {
	if w.buf.Len()+len(data) > 8<<20 {
		return 0, errors.New("review output exceeded limit")
	}
	return w.buf.Write(data)
}

// The command trace comes from Codex events, not from the model's summary.
func reviewCommands(data []byte) []store.ReviewCommand {
	var commands []store.ReviewCommand
	rows := bufio.NewScanner(bytes.NewReader(data))
	rows.Buffer(make([]byte, 4096), 8<<20)
	for rows.Scan() {
		var event struct {
			Type string `json:"type"`
			Item struct {
				Type     string `json:"type"`
				Command  string `json:"command"`
				ExitCode *int   `json:"exit_code"`
			} `json:"item"`
		}
		if json.Unmarshal(rows.Bytes(), &event) != nil || event.Type != "item.completed" ||
			event.Item.Type != "command_execution" || event.Item.ExitCode == nil || event.Item.Command == "" {
			continue
		}
		command := []rune(event.Item.Command)
		if len(command) > 1000 {
			event.Item.Command = string(command[:1000]) + "…"
		}
		commands = append(commands, store.ReviewCommand{Command: event.Item.Command, ExitCode: *event.Item.ExitCode})
		if len(commands) == 40 {
			break
		}
	}
	return commands
}
