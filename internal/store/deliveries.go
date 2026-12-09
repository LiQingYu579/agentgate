package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type TaskDelivery struct {
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"`
	Turn   string `json:"turn,omitempty"`
}

type DeliveryJob struct {
	EventID, TaskID        int64
	Lead                   TaskSession
	Thread, Revision, Note string
}

func (s *Store) NextDelivery(ctx context.Context, owner, host int64) (DeliveryJob, error) {
	var job DeliveryJob
	err := s.db.QueryRowContext(ctx, `
		SELECT e.id, t.id, t.lead_name, t.lead_identity, d.thread, e.revision, e.note
		FROM task_deliveries d JOIN task_events e ON d.event_id = e.id
		JOIN tasks t ON e.task_id = t.id
		WHERE t.user_id = ? AND t.host_id = ? AND d.state = 'pending'
			AND d.checked_at < ?
			AND NOT EXISTS (SELECT 1 FROM task_events newer WHERE newer.task_id = t.id AND newer.id > e.id)
		ORDER BY d.checked_at, e.id LIMIT 1`, owner, host, time.Now().Add(-3*time.Second).Unix()).
		Scan(&job.EventID, &job.TaskID, &job.Lead.Name, &job.Lead.Identity, &job.Thread, &job.Revision, &job.Note)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return job, err
}

func (s *Store) SetDelivery(ctx context.Context, event int64, from, state, detail, turn string) (bool, error) {
	row, err := s.db.ExecContext(ctx, `
		UPDATE task_deliveries SET state = ?, detail = ?, turn = ?, checked_at = ?
		WHERE event_id = ? AND state = ?`, state, detail, turn, time.Now().Unix(), event, from)
	if err != nil {
		return false, err
	}
	count, err := row.RowsAffected()
	return count == 1, err
}

func (s *Store) RecoverDeliveries(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `UPDATE task_deliveries SET state = 'unknown',
		detail = '网关在等待回执时停止，请检查原对话' WHERE state = 'sending'`)
	return err
}
