package store

import "context"

// Archive changes only the workbench grouping. The generation survives undo
// so a stale cleanup confirmation cannot be used after archiving again.
const archiveSchema = `
CREATE TABLE IF NOT EXISTS task_archives (
 task_id INTEGER PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
 generation INTEGER NOT NULL,
 archived_at INTEGER NOT NULL,
 cleaned_at INTEGER NOT NULL DEFAULT 0,
 cleaning INTEGER NOT NULL DEFAULT 0
);
`

type Archive struct {
	Generation int64 `json:"archive_version,omitempty"`
	ArchivedAt int64 `json:"archived_at,omitempty"`
	CleanedAt  int64 `json:"cleaned_at,omitempty"`
	Cleaning   bool  `json:"cleaning,omitempty"`
}

func (s *Store) SetArchived(ctx context.Context, owner, id, approval, generation int64, archive bool) error {
	result, err := s.db.ExecContext(ctx, `INSERT INTO task_archives(task_id,generation,archived_at)
 SELECT t.id,1,CASE WHEN ? THEN unixepoch() ELSE 0 END
 FROM tasks t JOIN task_merges m ON m.task_id=t.id
 WHERE t.id=? AND t.user_id=? AND m.state='passed' AND m.approval=?
 AND (SELECT max(id) FROM task_events WHERE task_id=t.id)=m.approval
 AND ((?=0 AND ?) OR EXISTS(SELECT 1 FROM task_archives WHERE task_id=t.id AND generation=?))
 ON CONFLICT(task_id) DO UPDATE SET generation=generation+1,archived_at=excluded.archived_at
 WHERE generation=? AND cleaning=0 AND (archived_at=0)=?`, archive, id, owner, approval, generation, archive, generation, generation, archive)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return ErrTaskConflict
	}
	return nil
}

// A crash during removal must leave a visible, non-retryable receipt. Never
// infer permission to remove a newly created directory from an old request.
func (s *Store) SetCleaning(ctx context.Context, owner, id, generation int64, start, removed bool) error {
	result, err := s.db.ExecContext(ctx, `UPDATE task_archives SET cleaning=?,cleaned_at=CASE WHEN ? THEN unixepoch() ELSE 0 END
 WHERE task_id=? AND generation=? AND archived_at>0 AND cleaned_at=0 AND cleaning<>?
 AND EXISTS(SELECT 1 FROM tasks t JOIN task_merges m ON m.task_id=t.id
 WHERE t.id=task_archives.task_id AND t.user_id=? AND m.state='passed')`, start, removed, id, generation, start, owner)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return ErrTaskConflict
	}
	return nil
}
