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
	Previous string
}

func (s *Store) SubmittedChange(ctx context.Context, owner, taskID, submissionID int64) (SubmittedChange, error) {
	var change SubmittedChange
	err := s.db.QueryRowContext(ctx, `SELECT e.revision, COALESCE(w.base, ''), COALESCE(w.repo, r.repo, ''),
		COALESCE((SELECT prev.revision FROM task_events prev
			WHERE prev.task_id=e.task_id AND prev.kind='submit' AND prev.id<e.id ORDER BY prev.id DESC LIMIT 1), '')
		FROM task_events e JOIN tasks t ON t.id = e.task_id
		LEFT JOIN task_workspaces w ON w.task_id = t.id
		LEFT JOIN task_reviews r ON r.submission_id = e.id
		WHERE t.user_id = ? AND t.id = ? AND e.id = ? AND e.kind = 'submit'`,
		owner, taskID, submissionID).Scan(&change.Revision, &change.Base, &change.Repo, &change.Previous)
	if errors.Is(err, sql.ErrNoRows) {
		return SubmittedChange{}, ErrNotFound
	}
	return change, err
}
