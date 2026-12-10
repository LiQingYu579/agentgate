package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type TaskDispatch struct {
	CreatedAt int64  `json:"created_at"`
	ID        int64  `json:"id"`
	Note      string `json:"note"`
	TaskDelivery
}

func (s *Store) TaskDispatches(ctx context.Context, owner, id int64) ([]TaskDispatch, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT d.id, d.note, d.state, d.detail, d.turn, d.checked_at, d.created_at
		FROM task_dispatches d JOIN tasks t ON t.id = d.task_id
		WHERE t.user_id = ? AND t.id = ? ORDER BY d.id DESC`, owner, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var dispatches []TaskDispatch
	for rows.Next() {
		var d TaskDispatch
		if err := rows.Scan(&d.ID, &d.Note, &d.State, &d.Detail, &d.Turn, &d.CheckedAt, &d.CreatedAt); err != nil {
			return nil, err
		}
		dispatches = append(dispatches, d)
	}
	return dispatches, rows.Err()
}

func (s *Store) QueueDispatch(ctx context.Context, owner, host, taskID int64, thread, repo, note string) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	task, err := scanTask(tx.QueryRowContext(ctx, taskSelect+` AND t.id = ?`, owner, taskID))
	if err != nil {
		return 0, err
	}
	if task.HostID == nil || *task.HostID != host {
		return 0, ErrTaskConflict
	}
	var id int64
	var activeThread, activeRepo, activeNote string
	err = tx.QueryRowContext(ctx, `SELECT id, thread, repo, note FROM task_dispatches
		WHERE task_id = ? AND state IN ('pending', 'sending', 'sent', 'unknown')`, taskID).
		Scan(&id, &activeThread, &activeRepo, &activeNote)
	if err == nil {
		if activeThread == thread && activeRepo == repo && activeNote == note {
			return id, nil
		}
		return 0, ErrTaskConflict
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	if task.Latest != nil {
		return 0, ErrTaskConflict
	}
	var checking bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM task_handoffs
		WHERE task_id = ? AND state IN ('queued', 'running'))`, taskID).Scan(&checking); err != nil {
		return 0, err
	}
	if checking {
		return 0, ErrTaskConflict
	}
	err = tx.QueryRowContext(ctx, `INSERT INTO task_dispatches (task_id, thread, repo, note, state, created_at)
		VALUES (?, ?, ?, ?, 'pending', ?) RETURNING id`, taskID, thread, repo, note, time.Now().Unix()).Scan(&id)
	if err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

func endPendingDispatch(ctx context.Context, tx *sql.Tx, task int64) error {
	var sending bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM task_dispatches
		WHERE task_id = ? AND state = 'sending')`, task).Scan(&sending); err != nil {
		return err
	}
	if sending {
		return ErrTaskConflict
	}
	_, err := tx.ExecContext(ctx, `UPDATE task_dispatches SET state = 'superseded', detail = ''
		WHERE task_id = ? AND state = 'pending'`, task)
	return err
}
