package store

import (
	"context"
	"database/sql"
	"errors"
)

type SubmittedChange struct {
	Revision string
	Base     string
	Repo     string
}

func (s *Store) SubmittedChange(ctx context.Context, owner, taskID, submissionID int64) (SubmittedChange, error) {
	var change SubmittedChange
	err := s.db.QueryRowContext(ctx, `SELECT e.revision, COALESCE(w.base, ''), COALESCE(w.repo, r.repo, '')
		FROM task_events e JOIN tasks t ON t.id = e.task_id
		LEFT JOIN task_workspaces w ON w.task_id = t.id
		LEFT JOIN task_reviews r ON r.submission_id = e.id
		WHERE t.user_id = ? AND t.id = ? AND e.id = ? AND e.kind = 'submit'`,
		owner, taskID, submissionID).Scan(&change.Revision, &change.Base, &change.Repo)
	if errors.Is(err, sql.ErrNoRows) {
		return SubmittedChange{}, ErrNotFound
	}
	return change, err
}
