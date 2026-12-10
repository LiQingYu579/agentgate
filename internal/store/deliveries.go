package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type TaskDelivery struct {
	CheckedAt int64  `json:"checked_at,omitempty"`
	State     string `json:"state"`
	Detail    string `json:"detail,omitempty"`
	Turn      string `json:"turn,omitempty"`
}

type DeliveryJob struct {
	ID, TaskID                          int64
	Dispatch                            bool
	Lead                                TaskSession
	Title, Thread, Repo, Revision, Note string
	Workspace                           *TaskWorkspace
}

func (s *Store) NextDelivery(ctx context.Context, owner, host int64) (DeliveryJob, error) {
	var job DeliveryJob
	var repo, base sql.NullString
	err := s.db.QueryRowContext(ctx, `
		WITH pending(id, task_id, dispatch, thread, repo, revision, note, checked_at, created_at) AS (
			SELECT e.id, e.task_id, 0, d.thread, '', e.revision, e.note, d.checked_at, e.created_at
			FROM task_deliveries d JOIN task_events e ON e.id = d.event_id
			WHERE d.state = 'pending' AND NOT EXISTS (
				SELECT 1 FROM task_events newer WHERE newer.task_id = e.task_id AND newer.id > e.id)
			UNION ALL
			SELECT d.id, d.task_id, 1, d.thread, d.repo, '', d.note, d.checked_at, d.created_at
			FROM task_dispatches d WHERE d.state = 'pending' AND NOT EXISTS (
				SELECT 1 FROM task_events e WHERE e.task_id = d.task_id)
		)
		SELECT d.id, t.id, d.dispatch, t.lead_name, t.lead_identity, t.title, d.thread, d.repo, d.revision, d.note, w.repo, w.base
		FROM pending d JOIN tasks t ON d.task_id = t.id
		LEFT JOIN task_workspaces w ON w.task_id = t.id
		WHERE t.user_id = ? AND t.host_id = ? AND d.checked_at < ?
		ORDER BY d.checked_at, d.created_at, d.dispatch, d.id LIMIT 1`, owner, host, time.Now().Add(-3*time.Second).Unix()).
		Scan(&job.ID, &job.TaskID, &job.Dispatch, &job.Lead.Name, &job.Lead.Identity, &job.Title,
			&job.Thread, &job.Repo, &job.Revision, &job.Note, &repo, &base)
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
		WHERE event_id = ? AND state = ?`
	if job.Dispatch {
		query = `UPDATE task_dispatches SET state = ?, detail = ?, turn = ?, checked_at = ?
			WHERE id = ? AND state = ?`
	}
	row, err := s.db.ExecContext(ctx, query, state, detail, turn, time.Now().Unix(), job.ID, from)
	if err != nil {
		return false, err
	}
	count, err := row.RowsAffected()
	return count == 1, err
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
