package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const taskSchema = `
CREATE TABLE IF NOT EXISTS tasks (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	host_id INTEGER REFERENCES hosts(id) ON DELETE SET NULL,
	title TEXT NOT NULL,
	lead_name TEXT NOT NULL,
	lead_identity TEXT NOT NULL,
	reviewer_name TEXT NOT NULL,
	reviewer_identity TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS tasks_user ON tasks(user_id, id);
CREATE TABLE IF NOT EXISTS task_events (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	task_id INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
	kind TEXT NOT NULL CHECK (kind IN ('submit', 'changes_requested', 'approved')),
	revision TEXT NOT NULL,
	note TEXT NOT NULL,
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS task_events_task ON task_events(task_id, id);
CREATE TABLE IF NOT EXISTS task_reviews (
	submission_id INTEGER PRIMARY KEY REFERENCES task_events(id) ON DELETE CASCADE,
	repo TEXT NOT NULL,
	state TEXT NOT NULL CHECK (state IN ('queued', 'running', 'completed', 'failed')),
	result TEXT NOT NULL DEFAULT '',
	commands TEXT NOT NULL DEFAULT '[]',
	error TEXT NOT NULL DEFAULT ''
);
`

var ErrTaskConflict = errors.New("task state changed or invalid transition")

type TaskSession struct {
	Name     string `json:"name"`
	Identity string `json:"identity"`
}

type Task struct {
	ID       int64       `json:"id"`
	Title    string      `json:"title"`
	HostID   *int64      `json:"host_id"`
	Lead     TaskSession `json:"lead"`
	Reviewer TaskSession `json:"reviewer"`
	Latest   *TaskEvent  `json:"latest"`
}

type TaskEvent struct {
	ID        int64       `json:"id"`
	Kind      string      `json:"kind"`
	Revision  string      `json:"revision"`
	Note      string      `json:"note"`
	CreatedAt int64       `json:"created_at"`
	Review    *TaskReview `json:"review,omitempty"`
}

const taskSelect = `
	SELECT t.id, t.title, t.host_id, t.lead_name, t.lead_identity,
	       t.reviewer_name, t.reviewer_identity, e.id, e.kind, e.revision, e.note, e.created_at
	FROM tasks t
	LEFT JOIN task_events e ON e.id = (SELECT id FROM task_events WHERE task_id = t.id ORDER BY id DESC LIMIT 1)
	WHERE t.user_id = ?`

func scanTask(row interface{ Scan(...any) error }) (Task, error) {
	var task Task
	var id, created sql.NullInt64
	var kind, revision, note sql.NullString
	err := row.Scan(&task.ID, &task.Title, &task.HostID, &task.Lead.Name, &task.Lead.Identity,
		&task.Reviewer.Name, &task.Reviewer.Identity, &id, &kind, &revision, &note, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return Task{}, ErrNotFound
	}
	if err != nil {
		return Task{}, err
	}
	if id.Valid {
		task.Latest = &TaskEvent{ID: id.Int64, Kind: kind.String, Revision: revision.String, Note: note.String, CreatedAt: created.Int64}
	}
	return task, nil
}

func (s *Store) CreateTask(ctx context.Context, owner, hostID int64, title string, lead, reviewer TaskSession) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `
		INSERT INTO tasks(user_id, host_id, title, lead_name, lead_identity, reviewer_name, reviewer_identity)
		SELECT user_id, id, ?, ?, ?, ?, ? FROM hosts WHERE user_id = ? AND id = ? RETURNING id`,
		title, lead.Name, lead.Identity, reviewer.Name, reviewer.Identity, owner, hostID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return id, err
}

func (s *Store) ListTasks(ctx context.Context, owner int64) ([]Task, error) {
	rows, err := s.db.QueryContext(ctx, taskSelect+` ORDER BY t.id DESC`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tasks := []Task{}
	for rows.Next() {
		task, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, task)
	}
	return tasks, rows.Err()
}

func (s *Store) GetTask(ctx context.Context, owner, id int64) (Task, error) {
	return scanTask(s.db.QueryRowContext(ctx, taskSelect+` AND t.id = ?`, owner, id))
}

func (s *Store) TaskHistory(ctx context.Context, owner, id int64) ([]TaskEvent, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT e.id, e.kind, e.revision, e.note, e.created_at, r.state, r.result, r.commands, r.error FROM task_events e
		JOIN tasks t ON t.id = e.task_id LEFT JOIN task_reviews r ON r.submission_id = e.id
		WHERE t.user_id = ? AND t.id = ? ORDER BY e.id DESC`, owner, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []TaskEvent{}
	for rows.Next() {
		var event TaskEvent
		var state, result, commands, message sql.NullString
		if err := rows.Scan(&event.ID, &event.Kind, &event.Revision, &event.Note, &event.CreatedAt,
			&state, &result, &commands, &message); err != nil {
			return nil, err
		}
		if state.Valid {
			review, err := decodeReview(state.String, result.String, commands.String, message.String)
			if err != nil {
				return nil, err
			}
			event.Review = &review
		}
		events = append(events, event)
	}
	return events, rows.Err()
}

// AppendTaskEvent checks the last event and writes the next one in one transaction.
// A request left open on another device cannot review a newer revision.
func (s *Store) AppendTaskEvent(ctx context.Context, owner, id, after int64, event TaskEvent, reviewRepo string) (TaskEvent, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return TaskEvent{}, err
	}
	defer tx.Rollback()
	task, err := scanTask(tx.QueryRowContext(ctx, taskSelect+` AND t.id = ?`, owner, id))
	if err != nil {
		return TaskEvent{}, err
	}
	previous := TaskEvent{}
	if task.Latest != nil {
		previous = *task.Latest
	}
	if after != previous.ID {
		return TaskEvent{}, ErrTaskConflict
	}
	switch event.Kind {
	case "submit":
		if (previous.Kind != "" && previous.Kind != "changes_requested") || event.Revision == previous.Revision {
			return TaskEvent{}, ErrTaskConflict
		}
	case "changes_requested", "approved":
		if previous.Kind != "submit" || reviewRepo != "" {
			return TaskEvent{}, ErrTaskConflict
		}
		event.Revision = previous.Revision
	default:
		return TaskEvent{}, ErrTaskConflict
	}
	event.CreatedAt = time.Now().Unix()
	err = tx.QueryRowContext(ctx, `INSERT INTO task_events(task_id, kind, revision, note, created_at)
		VALUES (?, ?, ?, ?, ?) RETURNING id`, id, event.Kind, event.Revision, event.Note, event.CreatedAt).Scan(&event.ID)
	if err != nil {
		return TaskEvent{}, err
	}
	if reviewRepo != "" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO task_reviews(submission_id, repo, state) VALUES (?, ?, 'queued')`,
			event.ID, reviewRepo); err != nil {
			return TaskEvent{}, err
		}
		event.Review = &TaskReview{State: "queued"}
	}
	return event, tx.Commit()
}
