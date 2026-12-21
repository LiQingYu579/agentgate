package review

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/LiQingYu579/agentgate/internal/store"
)

// Require an exact, successful diff invocation from the CLI trace. Mentioning
// a command in prose or embedding it in another shell command is not evidence.
func diffCommand(job store.ReviewJob) string {
	if validRevision.MatchString(job.Base) {
		return "git diff --no-ext-diff " + job.Base + " HEAD"
	}
	return "git show --no-ext-diff HEAD"
}

func ranDiff(command, want string) bool {
	if command == want {
		return true
	}
	for _, shell := range []string{"/bin/bash", "/usr/bin/bash", "bash", "/bin/sh", "/bin/zsh", "/usr/bin/zsh"} {
		for _, flag := range []string{" -lc ", " -c "} {
			if command == shell+flag+"'"+want+"'" || command == shell+flag+"\""+want+"\"" {
				return true
			}
		}
	}
	return false
}

func classify(job store.ReviewJob, report string, commands []store.ReviewCommand) store.TaskReview {
	r := store.TaskReview{State: "completed", Result: report, Commands: commands, Verdict: "unverified", Reason: "报告缺少可核对的结论或提交号，请手动复核。"}
	const marker = "AG_REVIEW_V1 "
	pos := strings.LastIndexByte(report, '\n')
	if pos <= 0 || strings.Count(report, marker) != 1 || !strings.HasPrefix(report[pos+1:], marker) {
		return r
	}
	fields := strings.SplitN(strings.TrimPrefix(report[pos+1:], marker), " ", 3)
	if len(fields) != 3 || fields[0] != job.Revision || !validRevision.MatchString(fields[0]) {
		return r
	}
	verdict, reason := fields[1], strings.TrimSpace(fields[2])
	if reason == "" || utf8.RuneCountInString(reason) > 1200 || strings.IndexFunc(reason, unicode.IsControl) >= 0 {
		return r
	}
	if verdict != "pass" && verdict != "changes" && verdict != "unverified" {
		return r
	}
	r.Result = strings.TrimSpace(report[:pos])
	if verdict == "unverified" {
		r.Reason = reason
		return r
	}
	checked := false
	for _, c := range commands {
		if c.ExitCode == 0 && ranDiff(c.Command, diffCommand(job)) {
			checked = true
		}
		if verdict == "pass" && c.ExitCode != 0 {
			r.Reason = "评审命令有非零退出码，请核对执行记录。"
			return r
		}
	}
	if !checked || len(commands) >= 40 {
		r.Reason = "缺少本次差异检查的成功记录，或命令记录达到上限。"
		return r
	}
	r.Verdict, r.Reason = verdict, reason
	return r
}
