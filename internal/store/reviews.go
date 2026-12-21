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
	State      string          `json:"state"`
	StartedAt  int64           `json:"started_at,omitempty"`
	FinishedAt int64           `json:"finished_at,omitempty"`
	Result     string          `json:"result,omitempty"`
	Commands   []ReviewCommand `json:"commands,omitempty"`
	Error      string          `json:"error,omitempty"`
}

func decodeReview(state, result, commands, message string) (TaskReview, error) {
	review := TaskReview{State: state, Result: result, Error: message}
	err := json.Unmarshal([]byte(commands), &review.Commands)
	return review, err
}

type ReviewJob struct {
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
func (s *Store) ResetInterruptedReviews(ctx context.Context, owner int64, repo string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE task_reviews SET state = 'failed', error = '上次评审中断，仍可手动评审。', finished_at = ?
		WHERE (state = 'running' OR (state = 'queued' AND repo <> ?)) AND submission_id IN (
			SELECT e.id FROM task_events e JOIN tasks t ON t.id = e.task_id WHERE t.user_id = ?)`, time.Now().Unix(), repo, owner)
	return err
}

func (s *Store) ClaimReview(ctx context.Context, owner int64, repo string) (ReviewJob, error) {
	var job ReviewJob
	err := s.db.QueryRowContext(ctx, `UPDATE task_reviews SET state = 'running', started_at = ? WHERE submission_id = (
		SELECT r.submission_id FROM task_reviews r JOIN task_events e ON e.id = r.submission_id
		JOIN tasks t ON t.id = e.task_id WHERE t.user_id = ? AND r.repo = ? AND r.state = 'queued'
		ORDER BY r.submission_id LIMIT 1
	) RETURNING submission_id, (SELECT task_id FROM task_events WHERE id = submission_id),
		(SELECT revision FROM task_events WHERE id = submission_id),
		(SELECT t.title FROM tasks t JOIN task_events e ON e.task_id = t.id WHERE e.id = submission_id),
		(SELECT note FROM task_events WHERE id = submission_id),
		COALESCE((SELECT w.base FROM task_workspaces w JOIN task_events e ON e.task_id = w.task_id
			WHERE e.id = submission_id), ''),
		COALESCE((SELECT l.review_agent FROM task_launches l JOIN task_events e ON e.task_id=l.task_id WHERE e.id=submission_id),''),
		COALESCE((SELECT l.review_model FROM task_launches l JOIN task_events e ON e.task_id=l.task_id WHERE e.id=submission_id),''),
		COALESCE((SELECT l.review_effort FROM task_launches l JOIN task_events e ON e.task_id=l.task_id WHERE e.id=submission_id),'')`, time.Now().Unix(), owner, repo).Scan(&job.SubmissionID, &job.TaskID, &job.Revision, &job.Title, &job.Note, &job.Base, &job.ReviewAgent, &job.ReviewModel, &job.ReviewEffort)
	if errors.Is(err, sql.ErrNoRows) {
		return ReviewJob{}, ErrNotFound
	}
	return job, err
}

func (s *Store) FinishReview(ctx context.Context, submissionID int64, review TaskReview) error {
	commands, err := json.Marshal(review.Commands)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE task_reviews SET state = ?, result = ?, commands = ?, error = ?, finished_at = ?
		WHERE submission_id = ? AND state = 'running'`, review.State, review.Result, string(commands), review.Error, time.Now().Unix(), submissionID)
	return err
}
