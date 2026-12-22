package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

type TaskHandoff struct {
	ID           int64           `json:"id"`
	After        int64           `json:"after_event"`
	Revision     string          `json:"revision"`
	State        string          `json:"state"`
	Commands     []ReviewCommand `json:"commands,omitempty"`
	Error        string          `json:"error,omitempty"`
	SubmissionID *int64          `json:"submission_id,omitempty"`
	QueuedAt     int64           `json:"queued_at,omitempty"`
	StartedAt    int64           `json:"started_at,omitempty"`
	FinishedAt   int64           `json:"finished_at,omitempty"`
}

type HandoffJob struct {
	Repo              string
	ID, TaskID, After int64
	Revision          string
}

func (s *Store) QueueHandoff(ctx context.Context, owner, host, id, after int64, repo, revision string, responses ...ReviewResponse) (int64, error) {
	sort.Slice(responses, func(i, j int) bool { return responses[i].ItemID < responses[j].ItemID })
	var encoded []byte
	if len(responses) > 0 {
		var err error
		encoded, err = json.Marshal(responses)
		if err != nil {
			return 0, err
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	task, err := scanTask(tx.QueryRowContext(ctx, taskSelect+` AND t.id = ?`, owner, id))
	if err != nil {
		return 0, err
	}
	if task.HostID == nil || *task.HostID != host {
		return 0, ErrTaskConflict
	}
	var jobID int64
	var saved string
	err = tx.QueryRowContext(ctx, `SELECT h.id, COALESCE(p.responses, '')
		FROM task_handoffs h LEFT JOIN task_handoff_responses p ON p.handoff_id = h.id
		WHERE h.task_id = ? AND h.after_event = ? AND h.revision = ? AND h.repo = ?
		  AND h.state IN ('queued', 'running', 'passed')`, id, after, revision, repo).Scan(&jobID, &saved)
	if err == nil {
		if saved != string(encoded) {
			return 0, ErrTaskConflict
		}
		return jobID, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	if !handoffRound(task, after) {
		return 0, ErrTaskConflict
	}
	if err := verifyReviewResponses(ctx, tx, id, responses); err != nil {
		return 0, err
	}
	var conflict bool
	err = tx.QueryRowContext(ctx, `SELECT
		EXISTS (SELECT 1 FROM task_events WHERE task_id = ? AND kind = 'submit' AND revision = ?)
		OR EXISTS (SELECT 1 FROM task_handoffs WHERE task_id = ? AND state IN ('queued', 'running'))`,
		id, revision, id).Scan(&conflict)
	if err != nil {
		return 0, err
	}
	if conflict {
		return 0, ErrTaskConflict
	}
	if after == 0 {
		if err := endPendingDispatch(ctx, tx, id); err != nil {
			return 0, err
		}
	} else if err := endPendingFeedback(ctx, tx, after); err != nil {
		return 0, err
	}
	err = tx.QueryRowContext(ctx, `INSERT INTO task_handoffs(task_id, after_event, repo, revision, state, queued_at)
		VALUES (?, ?, ?, ?, 'queued', ?) RETURNING id`, id, after, repo, revision, time.Now().Unix()).Scan(&jobID)
	if err != nil {
		return 0, err
	}
	if len(encoded) > 0 {
		if _, err := tx.ExecContext(ctx, "INSERT INTO task_handoff_responses(handoff_id,responses) VALUES (?,?)",
			jobID, string(encoded)); err != nil {
			return 0, err
		}
	}
	return jobID, tx.Commit()
}

func handoffRound(task Task, after int64) bool {
	if task.Latest == nil {
		return after == 0
	}
	return task.Latest.ID == after && task.Latest.Kind == "changes_requested"
}

func (s *Store) TaskHandoffs(ctx context.Context, owner, id int64) ([]TaskHandoff, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT h.id, h.after_event, h.revision, h.state, h.commands, h.error, h.submission_id,
		h.queued_at, h.started_at, h.finished_at
		FROM task_handoffs h JOIN tasks t ON t.id = h.task_id
		WHERE h.task_id = ? AND t.user_id = ? ORDER BY h.id DESC`, id, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var handoffs []TaskHandoff
	for rows.Next() {
		var h TaskHandoff
		var commands string
		if err := rows.Scan(&h.ID, &h.After, &h.Revision, &h.State, &commands, &h.Error, &h.SubmissionID,
			&h.QueuedAt, &h.StartedAt, &h.FinishedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(commands), &h.Commands); err != nil {
			return nil, err
		}
		handoffs = append(handoffs, h)
	}
	return handoffs, rows.Err()
}

func (s *Store) ResetInterruptedHandoffs(ctx context.Context, owner, host int64, repos ...string) error {
	paths, _ := json.Marshal(repos)
	_, err := s.db.ExecContext(ctx, `UPDATE task_handoffs SET state = 'failed', error = '自测被中断或配置变化，可重新交付。', finished_at = ?
		WHERE (state = 'running' OR (state = 'queued' AND repo NOT IN (SELECT value FROM json_each(?))))
		AND task_id IN (SELECT id FROM tasks WHERE user_id = ? AND host_id = ?)`, time.Now().Unix(), string(paths), owner, host)
	return err
}

func (s *Store) ClaimHandoff(ctx context.Context, owner, host int64, repos ...string) (HandoffJob, error) {
	paths, _ := json.Marshal(repos)
	var job HandoffJob
	err := s.db.QueryRowContext(ctx, `UPDATE task_handoffs SET state = 'running', started_at = ? WHERE id = (
		SELECT h.id FROM task_handoffs h JOIN tasks t ON t.id = h.task_id
		WHERE t.user_id = ? AND t.host_id = ? AND h.repo IN (SELECT value FROM json_each(?)) AND h.state = 'queued' ORDER BY h.id LIMIT 1
	) RETURNING repo, id, task_id, after_event, revision`, time.Now().Unix(), owner, host, string(paths)).
		Scan(&job.Repo, &job.ID, &job.TaskID, &job.After, &job.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return job, err
}

// FinishHandoff records the self-check and queues independent review in the
// same transaction. A manual submission or a changed round wins over a late result.
func (s *Store) FinishHandoff(ctx context.Context, owner, host int64, repo string, job HandoffJob, commands []ReviewCommand, failure string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var running bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM task_handoffs
		WHERE id = ? AND task_id = ? AND repo = ? AND revision = ? AND after_event = ? AND state = 'running')`,
		job.ID, job.TaskID, repo, job.Revision, job.After).Scan(&running)
	if err != nil || !running {
		return err
	}
	state := "failed"
	var submissionID *int64
	if failure == "" {
		if len(commands) == 0 {
			failure = "自测没有可保存的命令结果。"
		}
		for _, cmd := range commands {
			if cmd.ExitCode != 0 {
				failure = "自测命令失败，可在主做终端复跑该检查。"
				break
			}
		}
	}
	if failure == "" {
		task, err := scanTask(tx.QueryRowContext(ctx, taskSelect+` AND t.id = ?`, owner, job.TaskID))
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if err != nil || task.HostID == nil || *task.HostID != host || !handoffRound(task, job.After) {
			state = "superseded"
		} else {
			var stored string
			err := tx.QueryRowContext(ctx, "SELECT responses FROM task_handoff_responses WHERE handoff_id = ?", job.ID).Scan(&stored)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			var responses []ReviewResponse
			if stored != "" {
				if err := json.Unmarshal([]byte(stored), &responses); err != nil {
					return err
				}
			}
			var note strings.Builder
			note.WriteString("主做自动交付。AgentGate 对该提交实际运行的自测命令与退出码：\n")
			for _, cmd := range commands {
				fmt.Fprintf(&note, "%d · %s\n", cmd.ExitCode, cmd.Command)
			}
			reviewRepo := repo
			if task.ReviewAgent == "manual" {
				reviewRepo = ""
			}
			event, err := appendTaskEvent(ctx, tx, owner, job.TaskID, job.After,
				TaskEvent{Kind: "submit", Revision: job.Revision, Note: strings.TrimSpace(note.String()), Responses: responses}, reviewRepo, "")
			switch {
			case errors.Is(err, ErrTaskConflict):
				state, failure = "failed", "交接状态正在变化，请核对任务页后重新交付。"
			case err != nil:
				return err
			default:
				state, submissionID = "passed", &event.ID
			}
		}
	}
	encoded, err := json.Marshal(commands)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE task_handoffs SET state = ?, commands = ?, error = ?, submission_id = ?, finished_at = ? WHERE id = ?`,
		state, string(encoded), failure, submissionID, time.Now().Unix(), job.ID)
	if err != nil {
		return err
	}
	return tx.Commit()
}
