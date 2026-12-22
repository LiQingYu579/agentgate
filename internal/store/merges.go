package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Approval is terminal. A unique receipt prevents two clients (or a retry
// after a lost HTTP response) from applying the same approval twice.
const mergeSchema = `
CREATE TABLE IF NOT EXISTS task_merges (
 task_id INTEGER PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
 approval INTEGER NOT NULL UNIQUE REFERENCES task_events(id),
 state TEXT NOT NULL CHECK(state IN ('merging','unknown','queued','checking','passed','failed')),
 commands TEXT NOT NULL DEFAULT '[]',
 error TEXT NOT NULL DEFAULT '',
 started_at INTEGER NOT NULL,
 finished_at INTEGER NOT NULL DEFAULT 0
);
`

type MergeReceipt struct {
	State      string          `json:"state"`
	Commands   []ReviewCommand `json:"commands,omitempty"`
	Error      string          `json:"error,omitempty"`
	StartedAt  int64           `json:"started_at"`
	FinishedAt int64           `json:"finished_at,omitempty"`
}

// Only the gateway's actual successful check of the immediately preceding
// submission qualifies. Manually entering a SHA and approval is insufficient.
const eligibleMerge = ` FROM tasks t JOIN task_workspaces w ON w.task_id=t.id
 JOIN task_events a ON a.id=(SELECT max(id) FROM task_events WHERE task_id=t.id)
 JOIN task_events e ON e.id=(SELECT max(id) FROM task_events WHERE task_id=t.id AND id<a.id)
 JOIN task_handoffs h ON h.submission_id=e.id
 WHERE t.id=? AND t.user_id=? AND t.host_id=? AND a.id=? AND a.kind='approved'
 AND a.revision=? AND e.kind='submit' AND e.revision=a.revision
 AND w.repo=? AND w.target=? AND w.base=? AND w.target<>''
 AND h.state='passed' AND h.repo=w.repo AND h.task_id=t.id AND h.revision=a.revision
 AND NOT EXISTS (SELECT 1 FROM task_merges WHERE task_id=t.id)`

func (s *Store) EligibleMerge(ctx context.Context, owner, host int64, task Task, reserve bool) (bool, error) {
	ws := task.Workspace
	if ws == nil || task.Latest == nil {
		return false, nil
	}
	args := []any{task.ID, owner, host, task.Latest.ID, task.Latest.Revision, ws.Repo, ws.Target, ws.Base}
	if !reserve {
		var ok bool
		err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1"+eligibleMerge+")", args...).Scan(&ok)
		return ok, err
	}
	result, err := s.db.ExecContext(ctx, `INSERT INTO task_merges(task_id,approval,state,started_at)
 SELECT t.id,a.id,'merging',unixepoch()`+eligibleMerge+" LIMIT 1", args...)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

func (s *Store) MergeReceipt(ctx context.Context, owner, id int64) (*MergeReceipt, error) {
	var m MergeReceipt
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT m.state,m.commands,m.error,m.started_at,m.finished_at FROM task_merges m
 JOIN tasks t ON t.id=m.task_id WHERE t.user_id=? AND t.id=?`, owner, id).Scan(&m.State, &raw, &m.Error, &m.StartedAt, &m.FinishedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal([]byte(raw), &m.Commands); err != nil {
		return nil, err
	}
	return &m, nil
}

func (s *Store) RecordMerge(ctx context.Context, approval int64, attempted bool, issue string) error {
	// A rejection before invoking Git can safely be previewed again. Once the
	// write began, retain the receipt even if Git's outcome cannot be determined.
	if !attempted {
		_, err := s.db.ExecContext(ctx, "DELETE FROM task_merges WHERE approval=? AND state='merging'", approval)
		return err
	}
	state := "queued"
	if issue != "" {
		state = "unknown"
	}
	_, err := s.db.ExecContext(ctx, "UPDATE task_merges SET state=?,error=? WHERE approval=? AND state='merging'", state, issue, approval)
	return err
}

func (s *Store) RecoverMerges(ctx context.Context, owner, host int64, repos []string) error {
	paths, _ := json.Marshal(repos)
	_, err := s.db.ExecContext(ctx, `UPDATE task_merges SET
 state=CASE WHEN state='merging' THEN 'unknown' ELSE 'failed' END,
 error=CASE WHEN state='merging' THEN '合并时服务中断，请在仓库核对目标提交，系统不会重复合并。'
 ELSE '合并后复测中断或配置已变化，请手动核对。' END,finished_at=unixepoch()
 WHERE state IN ('merging','checking') OR (state='queued' AND NOT EXISTS
 (SELECT 1 FROM task_workspaces w JOIN tasks t ON w.task_id=t.id WHERE w.task_id=task_merges.task_id
 AND t.user_id=? AND t.host_id=? AND w.repo IN (SELECT value FROM json_each(?))))`, owner, host, string(paths))
	return err
}

func (s *Store) ClaimMergeCheck(ctx context.Context, owner, host int64, repos []string) (HandoffJob, error) {
	var j HandoffJob
	paths, _ := json.Marshal(repos)
	err := s.db.QueryRowContext(ctx, `UPDATE task_merges SET state='checking' WHERE task_id=(
 SELECT m.task_id FROM task_merges m JOIN tasks t ON t.id=m.task_id JOIN task_workspaces w ON w.task_id=t.id
 WHERE m.state='queued' AND t.user_id=? AND t.host_id=? AND w.repo IN (SELECT value FROM json_each(?))
 ORDER BY m.started_at,m.task_id LIMIT 1)
 RETURNING approval,task_id,(SELECT repo FROM task_workspaces WHERE task_id=task_merges.task_id),
 (SELECT revision FROM task_events WHERE id=task_merges.approval)`, owner, host, string(paths)).Scan(&j.ID, &j.TaskID, &j.Repo, &j.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return j, err
}

func (s *Store) FinishMergeCheck(ctx context.Context, approval int64, commands []ReviewCommand, issue string) error {
	state := "passed"
	if issue == "" {
		if len(commands) == 0 {
			issue = "复测没有可保存的命令结果。"
		}
		for _, cmd := range commands {
			if cmd.ExitCode != 0 {
				issue = "复测命令失败，请核对退出码。"
				break
			}
		}
	}
	if issue != "" {
		state = "failed"
	}
	raw, err := json.Marshal(commands)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE task_merges SET state=?,commands=?,error=?,finished_at=?
 WHERE approval=? AND state='checking'`, state, string(raw), issue, time.Now().Unix(), approval)
	return err
}
