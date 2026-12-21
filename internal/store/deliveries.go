package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type TaskDelivery struct {
	ReceiptKey string `json:"receipt_key,omitempty"`
	CheckedAt  int64  `json:"checked_at,omitempty"`
	State      string `json:"state"`
	Detail     string `json:"detail,omitempty"`
	Turn       string `json:"turn,omitempty"`
}

type DeliveryJob struct {
	ReceiptKey                          string
	ID, TaskID                          int64
	Automatic                           bool
	Dispatch                            bool
	Lead                                TaskSession
	Title, Thread, Repo, Revision, Note string
	Workspace                           *TaskWorkspace
}

func (s *Store) NextDelivery(ctx context.Context, owner, host int64) (DeliveryJob, error) {
	var job DeliveryJob
	var repo, base sql.NullString
	err := s.db.QueryRowContext(ctx, `
		WITH pending(id, task_id, dispatch, thread, repo, revision, note, checked_at, created_at, receipt_key) AS (
			SELECT e.id, e.task_id, 0, d.thread, '', e.revision, e.note, d.checked_at, e.created_at, d.receipt_key
			FROM task_deliveries d JOIN task_events e ON e.id = d.event_id
			WHERE d.state = 'pending' AND NOT EXISTS (
				SELECT 1 FROM task_events newer WHERE newer.task_id = e.task_id AND newer.id > e.id)
			UNION ALL
			SELECT d.id, d.task_id, 1, d.thread, d.repo, '', d.note, d.checked_at, d.created_at, ''
			FROM task_dispatches d WHERE d.state = 'pending' AND NOT EXISTS (
				SELECT 1 FROM task_events e WHERE e.task_id = d.task_id)
		)
		SELECT d.id, t.id, d.dispatch, t.lead_name, t.lead_identity, t.title, d.thread, d.repo, d.revision, d.note, w.repo, w.base, d.receipt_key, (d.dispatch=0 AND EXISTS(SELECT 1 FROM task_reviews r WHERE r.return_event=d.id))
		FROM pending d JOIN tasks t ON d.task_id = t.id
		LEFT JOIN task_workspaces w ON w.task_id = t.id
		WHERE t.user_id = ? AND t.host_id = ? AND d.checked_at < ?
		ORDER BY d.checked_at, d.created_at, d.dispatch, d.id LIMIT 1`, owner, host, time.Now().Add(-3*time.Second).Unix()).
		Scan(&job.ID, &job.TaskID, &job.Dispatch, &job.Lead.Name, &job.Lead.Identity, &job.Title,
			&job.Thread, &job.Repo, &job.Revision, &job.Note, &repo, &base, &job.ReceiptKey, &job.Automatic)
	if repo.Valid {
		job.Workspace = &TaskWorkspace{Repo: repo.String, Base: base.String}
	}
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return job, err
}

func (s *Store) SetDelivery(ctx context.Context, job DeliveryJob, from, state, detail, turn string) (bool, error) {
	query := `UPDATE task_deliveries SET state = ?, detail = ?, turn = ?, checked_at = ?
		WHERE event_id = ? AND state = ? AND receipt_key = ?`
	args := []any{state, detail, turn, time.Now().Unix(), job.ID, from}
	if job.Dispatch {
		query = `UPDATE task_dispatches SET state = ?, detail = ?, turn = ?, checked_at = ?
			WHERE id = ? AND state = ?`
	} else {
		args = append(args, job.ReceiptKey)
	}
	row, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return false, err
	}
	count, err := row.RowsAffected()
	return count == 1, err
}

// FeedbackThread keeps a task bound to the conversation that received its work,
// even if someone has resumed another conversation in the same tmux pane.
func (s *Store) FeedbackThread(ctx context.Context, owner, task int64) (string, error) {
	var thread string
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(
		(SELECT d.thread FROM task_deliveries d JOIN task_events e ON e.id=d.event_id
		 WHERE e.task_id=t.id ORDER BY e.id DESC LIMIT 1),
		(SELECT thread FROM task_dispatches WHERE task_id=t.id AND state IN ('sent','unknown')
		 ORDER BY id DESC LIMIT 1), '')
		FROM tasks t WHERE t.id=? AND t.user_id=?`, task, owner).Scan(&thread)
	return thread, err
}

// A retry consumes the failed attempt's key. A lost reply to a retry request
// cannot restart a later attempt, even if that attempt has already failed too.
func (s *Store) RetryFeedback(ctx context.Context, owner, host, task, event int64, key string) error {
	result, err := s.db.ExecContext(ctx, `UPDATE task_deliveries SET state='pending',
		receipt_key=lower(hex(randomblob(16))), checked_at=0, detail=''
		WHERE event_id=? AND state='failed' AND receipt_key=? AND turn=''
		AND event_id=(SELECT MAX(e.id) FROM task_events e JOIN tasks t ON t.id=e.task_id
			WHERE t.id=? AND t.user_id=? AND t.host_id=?)
		AND NOT EXISTS (SELECT 1 FROM task_handoffs WHERE task_id=? AND after_event=?
			AND state IN ('queued','running','passed'))`, event, key, task, owner, host, task, event)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err == nil && count != 1 {
		return ErrTaskConflict
	}
	return err
}

func (s *Store) RecoverDeliveries(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `UPDATE task_deliveries SET state = 'unknown',
		detail = '网关在等待回执时停止，请检查原对话' WHERE state = 'sending'`)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE task_dispatches SET state = 'unknown',
		detail = '网关在等待回执时停止，请检查原对话' WHERE state = 'sending'`)
	return err
}

func endPendingFeedback(ctx context.Context, tx *sql.Tx, event int64) error {
	var state string
	err := tx.QueryRowContext(ctx, "SELECT state FROM task_deliveries WHERE event_id = ?", event).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	switch state {
	case "sending":
		return ErrTaskConflict
	case "pending":
		_, err = tx.ExecContext(ctx, "UPDATE task_deliveries SET state = 'superseded', detail = '' WHERE event_id = ?", event)
	}
	return err
}
