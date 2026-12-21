package review

import (
	"strings"
	"testing"

	"github.com/LiQingYu579/agentgate/internal/store"
)

func TestVerdictRequiresRevisionAndTrace(t *testing.T) {
	job := store.ReviewJob{Revision: strings.Repeat("a", 40), Base: strings.Repeat("b", 40)}
	diff := diffCommand(job)
	good := []store.ReviewCommand{{Command: "/bin/bash -lc '" + diff + "'"}}
	report := "checked\nAG_REVIEW_V1 " + job.Revision + " "
	pass := report + "pass ok"
	for _, tt := range []struct {
		raw   string
		trace []store.ReviewCommand
		want  string
	}{
		{pass, good, "pass"}, {report + "changes fix line 1", good, "changes"},
		{report + "unverified 无法确认", good, "unverified"},
		{pass, nil, "unverified"}, {pass, []store.ReviewCommand{{Command: "echo " + diff}}, "unverified"},
		{pass, append(good, store.ReviewCommand{Command: "test", ExitCode: 1}), "unverified"},
		{report + "changes fix", []store.ReviewCommand{{Command: diff, ExitCode: 1}}, "unverified"},
		{pass + "\n" + pass, good, "unverified"}, {strings.ReplaceAll(pass, job.Revision, job.Base), good, "unverified"},
		{"通过，测试成功", good, "unverified"}, {report + "changes " + strings.Repeat("过", 1201), good, "unverified"},
	} {
		r := classify(job, tt.raw, tt.trace)
		if r.Verdict != tt.want || r.Reason == "" || r.State != "completed" {
			t.Fatalf("got %+v want %s", r, tt.want)
		}
	}
}
