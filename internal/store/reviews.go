package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

type ReviewCommand struct {
	Command  string `json:"command"`
	ExitCode int    `json:"exit_code"`
}

type TaskReview struct {
	Verdict     string          `json:"verdict,omitempty"`
	Reason      string          `json:"reason,omitempty"`
	ReturnEvent int64           `json:"return_event,omitempty"`
	State       string          `json:"state"`
	StartedAt   int64           `json:"started_at,omitempty"`
	FinishedAt  int64           `json:"finished_at,omitempty"`
	Result      string          `json:"result,omitempty"`
	Commands    []ReviewCommand `json:"commands,omitempty"`
	Error       string          `json:"error,omitempty"`
}

func decodeReview(state, result, commands, message string) (TaskReview, error) {
	review := TaskReview{State: state, Result: result, Error: message}
	err := json.Unmarshal([]byte(commands), &review.Commands)
	return review, err
}

type ReviewJob struct {
	Repo                                   string
	Requirement, PriorFeedback             string
	ReviewAgent, ReviewModel, ReviewEffort string
	TaskID                                 int64
	SubmissionID                           int64
	Revision                               string
	Title                                  string
	Note                                   string
	Base                                   string
}

// ResetInterruptedReviews preserves which submissions were interrupted. It does
// not automatically spend another model call on an already started review.
func (s *Store) ResetInterruptedReviews(ctx context.Context, owner int64, repos ...string) error {
	paths, _ := json.Marshal(repos)
	_, err := s.db.ExecContext(ctx, `UPDATE task_reviews SET state = 'failed', error = '上次评审中断，仍可手动评审。', finished_at = ?
		WHERE (state = 'running' OR (state = 'queued' AND repo NOT IN (SELECT value FROM json_each(?)))) AND submission_id IN (
			SELECT e.id FROM task_events e JOIN tasks t ON t.id = e.task_id WHERE t.user_id = ?)`, time.Now().Unix(), string(paths), owner)
	return err
}

func (s *Store) ClaimReview(ctx context.Context, owner int64, repos ...string) (ReviewJob, error) {
	paths, _ := json.Marshal(repos)
	var job ReviewJob
	err := s.db.QueryRowContext(ctx, `UPDATE task_reviews SET state = 'running', started_at = ? WHERE submission_id = (
		SELECT r.submission_id FROM task_reviews r JOIN task_events e ON e.id = r.submission_id
		JOIN tasks t ON t.id = e.task_id WHERE t.user_id = ? AND r.repo IN (SELECT value FROM json_each(?)) AND r.state = 'queued'
		ORDER BY r.submission_id LIMIT 1
	) RETURNING repo, submission_id, (SELECT task_id FROM task_events WHERE id = submission_id),
		(SELECT revision FROM task_events WHERE id = submission_id),
		(SELECT t.title FROM tasks t JOIN task_events e ON e.task_id = t.id WHERE e.id = submission_id),
		(SELECT note FROM task_events WHERE id = submission_id),
		COALESCE((SELECT w.base FROM task_workspaces w JOIN task_events e ON e.task_id = w.task_id
			WHERE e.id = submission_id), ''),
		COALESCE((SELECT l.review_agent FROM task_launches l JOIN task_events e ON e.task_id=l.task_id WHERE e.id=submission_id),''),
		COALESCE((SELECT l.review_model FROM task_launches l JOIN task_events e ON e.task_id=l.task_id WHERE e.id=submission_id),''),
		COALESCE((SELECT l.review_effort FROM task_launches l JOIN task_events e ON e.task_id=l.task_id WHERE e.id=submission_id),''),
        COALESCE((SELECT d.note FROM task_dispatches d JOIN task_events e ON e.task_id=d.task_id WHERE e.id=submission_id AND d.state='sent'),''),
        COALESCE((SELECT p.note FROM task_events p JOIN task_events e ON p.task_id=e.task_id WHERE e.id=submission_id AND p.id<e.id AND p.kind='changes_requested' ORDER BY p.id DESC LIMIT 1),'')`, time.Now().Unix(), owner, string(paths)).Scan(&job.Repo, &job.SubmissionID, &job.TaskID, &job.Revision, &job.Title, &job.Note, &job.Base, &job.ReviewAgent, &job.ReviewModel, &job.ReviewEffort, &job.Requirement, &job.PriorFeedback)
	if errors.Is(err, sql.ErrNoRows) {
		return ReviewJob{}, ErrNotFound
	}
	return job, err
}

func (s *Store) FinishReview(ctx context.Context, submissionID int64, review TaskReview) error {
	return s.CompleteReview(ctx, 0, 0, "", ReviewJob{SubmissionID: submissionID}, review)
}

// CompleteReview saves the report, consumes one round and enqueues feedback in
// one transaction. A late report can never act on a newer submission.
func (s *Store) CompleteReview(ctx context.Context, owner, host int64, repo string, job ReviewJob, r TaskReview) error {
	commands, err := json.Marshal(r.Commands)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE task_reviews SET state=?,result=?,commands=?,error=?,finished_at=?,verdict=?,reason=?
 WHERE submission_id=? AND state='running'`, r.State, r.Result, string(commands), r.Error, time.Now().Unix(), r.Verdict, r.Reason, job.SubmissionID)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 || host == 0 || r.State != "completed" || r.Verdict != "changes" || r.Reason == "" || len(r.Commands) == 0 {
		return tx.Commit()
	}
	task, err := scanTask(tx.QueryRowContext(ctx, taskSelect+` AND t.id=? AND t.host_id=?`, owner, job.TaskID, host))
	if errors.Is(err, ErrNotFound) {
		return tx.Commit()
	}
	if err != nil {
		return err
	}
	if !task.Chat || task.Workspace == nil || task.Workspace.Repo != repo || task.Latest == nil || task.Latest.ID != job.SubmissionID || task.Latest.Revision != job.Revision ||
		task.Latest.Kind != "submit" || task.ReworkStopped || task.ReworkUsed >= task.ReworkLimit || task.ReworkLimit > 2 || (task.ReviewAgent != "" && task.ReviewAgent != "codex") {
		return tx.Commit()
	}
	var eligible bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM task_handoffs h JOIN task_reviews r ON r.submission_id=h.submission_id
 WHERE h.task_id=? AND h.submission_id=? AND h.state='passed' AND h.repo=? AND r.repo=h.repo AND h.revision=?)
 AND NOT EXISTS(SELECT 1 FROM task_deliveries d JOIN task_events e ON e.id=d.event_id WHERE e.task_id=? AND d.state IN ('unknown','pending','sending'))`,
		job.TaskID, job.SubmissionID, repo, job.Revision, job.TaskID).Scan(&eligible)
	if err != nil {
		return err
	}
	if !eligible {
		return tx.Commit()
	}
	items, err := openReviewItems(ctx, tx, task.ID)
	if err != nil {
		return err
	}
	if len(items) != 0 {
		return tx.Commit()
	}
	event, err := appendTaskEvent(ctx, tx, owner, task.ID, job.SubmissionID, TaskEvent{Kind: "changes_requested", Note: r.Reason}, "", task.ChatThread)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE task_reviews SET return_event=? WHERE submission_id=?`, event.ID, job.SubmissionID); err != nil {
		return err
	}
	return tx.Commit()
}

// StopRework prevents future rounds. An already queued turn retains its receipt.
func (s *Store) StopRework(ctx context.Context, owner, id int64) error {
	r, err := s.db.ExecContext(ctx, `UPDATE task_launches SET rework_stopped=1 WHERE user_id=? AND task_id=? AND rework_limit>0`, owner, id)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}
