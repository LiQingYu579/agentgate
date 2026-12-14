package store

import (
	"context"
	"database/sql"
	"errors"
)

const reviewItemsSchema = `
CREATE TABLE IF NOT EXISTS task_review_items (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	feedback_id INTEGER NOT NULL REFERENCES task_events(id) ON DELETE CASCADE,
	path TEXT NOT NULL,
	line INTEGER NOT NULL,
	revision TEXT NOT NULL,
	side TEXT NOT NULL CHECK(side IN ('base','submission')),
	body TEXT NOT NULL,
	resolved_by INTEGER REFERENCES task_events(id) ON DELETE SET NULL
);
CREATE INDEX IF NOT EXISTS task_review_items_feedback ON task_review_items(feedback_id);
CREATE TABLE IF NOT EXISTS task_review_responses (
	submission_id INTEGER NOT NULL REFERENCES task_events(id) ON DELETE CASCADE,
	item_id INTEGER NOT NULL REFERENCES task_review_items(id) ON DELETE CASCADE,
	status TEXT NOT NULL CHECK(status IN ('addressed','open','disagrees')),
	note TEXT NOT NULL,
	PRIMARY KEY(submission_id, item_id)
);
CREATE TABLE IF NOT EXISTS task_handoff_responses (
	handoff_id INTEGER PRIMARY KEY REFERENCES task_handoffs(id) ON DELETE CASCADE,
	responses TEXT NOT NULL
);
`

var ErrReviewItemsOpen = errors.New("请先确认所有待处理的逐行意见")
var ErrReviewResponses = errors.New("请为当前任务每条待处理意见提供一条有效回应")

type ReviewComment struct {
	Path     string `json:"path"`
	Line     int    `json:"line"`
	Revision string `json:"revision"`
	Side     string `json:"side"`
	Body     string `json:"body"`
}

type ReviewResponse struct {
	ItemID int64  `json:"item_id"`
	Status string `json:"status"`
	Note   string `json:"note"`
}

type TaskReviewItem struct {
	ReviewComment
	ID          int64  `json:"id"`
	FeedbackID  int64  `json:"feedback_id"`
	ResolvedBy  int64  `json:"resolved_by,omitempty"`
	ReplyStatus string `json:"reply_status,omitempty"`
	ReplyNote   string `json:"reply_note,omitempty"`
}

func (s *Store) ReviewItems(ctx context.Context, owner, id, submission int64) ([]TaskReviewItem, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT i.id, i.feedback_id, i.path, i.line, i.revision, i.side, i.body,
		COALESCE(i.resolved_by, 0), COALESCE(r.status, ''), COALESCE(r.note, '')
		FROM task_review_items i JOIN task_events e ON e.id = i.feedback_id JOIN tasks t ON t.id = e.task_id
		LEFT JOIN task_review_responses r ON r.item_id = i.id AND r.submission_id = ?
		WHERE t.user_id = ? AND t.id = ? ORDER BY i.id`, submission, owner, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []TaskReviewItem
	for rows.Next() {
		var i TaskReviewItem
		if err := rows.Scan(&i.ID, &i.FeedbackID, &i.Path, &i.Line, &i.Revision, &i.Side, &i.Body,
			&i.ResolvedBy, &i.ReplyStatus, &i.ReplyNote); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	return items, rows.Err()
}

func (s *Store) DecideReviewItem(ctx context.Context, owner, taskID, submissionID, itemID int64, resolved bool) error {
	var target any
	if resolved {
		target = submissionID
	}
	result, err := s.db.ExecContext(ctx, `UPDATE task_review_items AS i SET resolved_by = ?
		WHERE i.id = ? AND (i.resolved_by IS NULL OR i.resolved_by = ?) AND EXISTS (
			SELECT 1 FROM task_events f JOIN tasks t ON t.id = f.task_id
			JOIN task_events e ON e.task_id = t.id AND e.id = ?
			LEFT JOIN task_reviews r ON r.submission_id = e.id
			WHERE f.id = i.feedback_id AND f.id < e.id AND t.id = ? AND t.user_id = ?
			  AND e.kind = 'submit' AND COALESCE(r.state, '') NOT IN ('queued','running')
			  AND e.id = (SELECT max(id) FROM task_events WHERE task_id = t.id)
		)`, target, itemID, submissionID, submissionID, taskID, owner)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n != 1 {
		return ErrTaskConflict
	}
	return err
}

func openReviewItems(ctx context.Context, tx *sql.Tx, taskID int64) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT i.id FROM task_review_items i JOIN task_events e ON e.id = i.feedback_id
		WHERE e.task_id = ? AND i.resolved_by IS NULL ORDER BY i.id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func verifyReviewResponses(ctx context.Context, tx *sql.Tx, taskID int64, responses []ReviewResponse) error {
	ids, err := openReviewItems(ctx, tx, taskID)
	if err != nil {
		return err
	}
	if len(ids) != len(responses) {
		return ErrReviewResponses
	}
	seen := make(map[int64]bool, len(responses))
	for _, r := range responses {
		if seen[r.ItemID] || r.Note == "" || (r.Status != "addressed" && r.Status != "open" && r.Status != "disagrees") {
			return ErrReviewResponses
		}
		seen[r.ItemID] = true
	}
	for _, id := range ids {
		if !seen[id] {
			return ErrReviewResponses
		}
	}
	return nil
}

func saveReviewDetails(ctx context.Context, tx *sql.Tx, event TaskEvent) error {
	for _, c := range event.Comments {
		if _, err := tx.ExecContext(ctx, `INSERT INTO task_review_items(feedback_id,path,line,revision,side,body)
			VALUES(?,?,?,?,?,?)`, event.ID, c.Path, c.Line, c.Revision, c.Side, c.Body); err != nil {
			return err
		}
	}
	for _, r := range event.Responses {
		if _, err := tx.ExecContext(ctx, `INSERT INTO task_review_responses(submission_id,item_id,status,note)
			VALUES(?,?,?,?)`, event.ID, r.ItemID, r.Status, r.Note); err != nil {
			return err
		}
	}
	return nil
}
