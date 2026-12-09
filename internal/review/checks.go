package review

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/LiQingYu579/agentgate/internal/store"
)

type CheckPlan struct {
	commands [][]string
}

// ParseCheckPlan accepts administrator-configured argv arrays. Task requests
// supply a commit, never commands or a repository to execute.
func ParseCheckPlan(raw string) (*CheckPlan, error) {
	var plan CheckPlan
	invalid := errors.New("AG_HANDOFF_CHECKS 必须包含 1 至 8 条有效的命令参数数组")
	if json.Unmarshal([]byte(raw), &plan.commands) != nil || len(plan.commands) == 0 || len(plan.commands) > 8 {
		return nil, invalid
	}
	for _, args := range plan.commands {
		if len(args) == 0 || args[0] == "" || strings.ContainsAny(args[0], "/\\") || len(checkLabel(args)) > 250 {
			return nil, invalid
		}
		for _, arg := range args {
			if strings.ContainsAny(arg, "\r\n\x00") {
				return nil, invalid
			}
		}
	}
	return &plan, nil
}

func checkLabel(args []string) string {
	label := make([]string, len(args))
	for i, value := range args {
		label[i] = value
		if value == "" || strings.ContainsAny(value, " \t\"'") {
			label[i] = strconv.Quote(value)
		}
	}
	return strings.Join(label, " ")
}

func (r *Runner) RunChecks(ctx context.Context, plan *CheckPlan, revision string) ([]store.ReviewCommand, string) {
	if !validRevision.MatchString(revision) {
		return nil, "提交号格式不合法。"
	}
	root, err := os.MkdirTemp("", "agentgate-handoff-")
	if err != nil {
		return nil, "无法创建独立自测目录。"
	}
	defer os.RemoveAll(root)
	checkout := filepath.Join(root, "checkout")
	if failure := checkoutRevision(ctx, r.Repo, checkout, revision); failure != "" {
		return nil, failure
	}
	results := make([]store.ReviewCommand, 0, len(plan.commands))
	for _, args := range plan.commands {
		label := checkLabel(args)
		cmd := exec.CommandContext(ctx, args[0], args[1:]...)
		cmd.Dir = checkout
		cmd.Env = checkEnvironment()
		configureCancellation(cmd)
		cmd.WaitDelay = 3 * time.Second
		err := cmd.Run()
		if ctx.Err() != nil {
			return results, "自测超时或被中断。"
		}
		exitCode := 0
		if err != nil {
			var exited *exec.ExitError
			if !errors.As(err, &exited) || exited.ExitCode() < 0 {
				return results, "无法执行自测命令 " + label
			}
			exitCode = exited.ExitCode()
		}
		results = append(results, store.ReviewCommand{Command: label, ExitCode: exitCode})
		if exitCode != 0 {
			return results, "自测命令失败，可在主做终端复跑该检查。"
		}
	}
	return results, ""
}

func checkEnvironment() []string {
	var env []string
	for _, key := range []string{"HOME", "PATH", "LANG", "LC_ALL", "GOPATH", "GOMODCACHE", "GOCACHE",
		"GOPROXY", "SSL_CERT_FILE", "SSL_CERT_DIR"} {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	return env
}
