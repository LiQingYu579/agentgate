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
CREATE TABLE IF NOT EXISTS chat_reads (
    task_id INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    thread TEXT NOT NULL,
    reply TEXT NOT NULL,
    PRIMARY KEY(task_id,user_id,thread,reply)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS task_launches (
	task_id INTEGER PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	request_key TEXT NOT NULL,
	model TEXT NOT NULL,
	effort TEXT NOT NULL,
	source_task INTEGER NOT NULL,
	review_agent TEXT NOT NULL DEFAULT '',
	review_model TEXT NOT NULL DEFAULT '',
	review_effort TEXT NOT NULL DEFAULT '',
	rework_limit INTEGER NOT NULL DEFAULT 0,
	rework_stopped INTEGER NOT NULL DEFAULT 0,
	UNIQUE(user_id, request_key)
);
CREATE TABLE IF NOT EXISTS task_chat_sends (
	task_id INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
	after_turn TEXT NOT NULL,
	request_key TEXT NOT NULL,
	PRIMARY KEY(task_id,after_turn),
	UNIQUE(task_id,request_key)
);
CREATE TABLE IF NOT EXISTS task_workspaces (
	task_id INTEGER PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
	repo TEXT NOT NULL,
	base TEXT NOT NULL,
 target TEXT NOT NULL DEFAULT ''
);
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
	verdict TEXT NOT NULL DEFAULT '',
	reason TEXT NOT NULL DEFAULT '',
	return_event INTEGER NOT NULL DEFAULT 0,
	commands TEXT NOT NULL DEFAULT '[]',
	error TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS task_deliveries (
	event_id INTEGER PRIMARY KEY REFERENCES task_events(id) ON DELETE CASCADE,
	thread TEXT NOT NULL,
	state TEXT NOT NULL CHECK (state IN ('pending', 'sending', 'sent', 'failed', 'unknown', 'superseded')),
	detail TEXT NOT NULL DEFAULT '',
	turn TEXT NOT NULL DEFAULT '',
	checked_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS task_dispatches (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	task_id INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
	thread TEXT NOT NULL,
	repo TEXT NOT NULL,
	note TEXT NOT NULL,
	state TEXT NOT NULL CHECK (state IN ('pending', 'sending', 'sent', 'failed', 'unknown', 'superseded')),
	detail TEXT NOT NULL DEFAULT '',
	turn TEXT NOT NULL DEFAULT '',
	checked_at INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS task_dispatches_task ON task_dispatches(task_id, id);
CREATE UNIQUE INDEX IF NOT EXISTS task_dispatches_active ON task_dispatches(task_id)
	WHERE state IN ('pending', 'sending', 'sent', 'unknown');
CREATE TABLE IF NOT EXISTS task_handoffs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	task_id INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
	after_event INTEGER NOT NULL,
	repo TEXT NOT NULL,
	revision TEXT NOT NULL,
	state TEXT NOT NULL CHECK (state IN ('queued', 'running', 'passed', 'failed', 'superseded')),
	commands TEXT NOT NULL DEFAULT '[]',
	error TEXT NOT NULL DEFAULT '',
	submission_id INTEGER REFERENCES task_events(id) ON DELETE SET NULL
);
CREATE INDEX IF NOT EXISTS task_handoffs_task ON task_handoffs(task_id, id);
CREATE UNIQUE INDEX IF NOT EXISTS task_handoffs_active ON task_handoffs(task_id)
	WHERE state IN ('queued', 'running');
` + reviewItemsSchema

var ErrTaskConflict = errors.New("task state changed or invalid transition")

func migrateTaskColumns(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for table, columns := range map[string][]string{
		"task_workspaces": {"target"},
		"task_handoffs":   {"queued_at", "started_at", "finished_at"},
		"task_reviews":    {"started_at", "finished_at", "verdict", "reason", "return_event"},
		"task_deliveries": {"receipt_key"},
		"task_launches":   {"review_agent", "review_model", "review_effort", "rework_limit", "rework_stopped"},
	} {
		for _, column := range columns {
			var exists bool
			if err := tx.QueryRow("SELECT EXISTS (SELECT 1 FROM pragma_table_info(?) WHERE name = ?)", table, column).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				definition := " INTEGER NOT NULL DEFAULT 0"
				if column == "target" || column == "receipt_key" || column == "verdict" || column == "reason" || (table == "task_launches" && column != "rework_limit" && column != "rework_stopped") {
					definition = " TEXT NOT NULL DEFAULT ''"
				}
				if _, err := tx.Exec("ALTER TABLE " + table + " ADD COLUMN " + column + definition); err != nil {
					return err
				}
			}
		}
	}
	return tx.Commit()
}

type TaskSession struct {
	Name     string `json:"name"`
	Identity string `json:"identity"`
}

type Task struct {
	Archive
	Project       string         `json:"project,omitempty"`
	Target        string         `json:"target,omitempty"`
	ReworkLimit   int            `json:"rework_limit,omitempty"`
	ReworkStopped bool           `json:"rework_stopped,omitempty"`
	ReworkUsed    int            `json:"rework_used,omitempty"`
	ReviewAgent   string         `json:"review_agent,omitempty"`
	ReviewModel   string         `json:"review_model,omitempty"`
	ReviewEffort  string         `json:"review_effort,omitempty"`
	LeadModel     string         `json:"lead_model,omitempty"`
	LeadEffort    string         `json:"lead_effort,omitempty"`
	ID            int64          `json:"id"`
	Title         string         `json:"title"`
	HostID        *int64         `json:"host_id"`
	Lead          TaskSession    `json:"lead"`
	Reviewer      TaskSession    `json:"reviewer"`
	Latest        *TaskEvent     `json:"latest"`
	Workspace     *TaskWorkspace `json:"-"`
	ChatThread    string         `json:"-"`
	Chat          bool           `json:"chat,omitempty"`
}

type TaskWorkspace struct {
	Target string
	Repo   string
	Base   string
}

type WorkbenchTask struct {
	MergeState string `json:"merge_state,omitempty"`
	Task
	ReviewVerdict string `json:"review_verdict,omitempty"`
	ReviewState   string `json:"review_state,omitempty"`
	DeliveryState string `json:"delivery_state,omitempty"`
	DispatchState string `json:"dispatch_state,omitempty"`
	HandoffState  string `json:"handoff_state,omitempty"`
}

type TaskEvent struct {
	ID        int64            `json:"id"`
	Kind      string           `json:"kind"`
	Revision  string           `json:"revision"`
	Note      string           `json:"note"`
	CreatedAt int64            `json:"created_at"`
	Review    *TaskReview      `json:"review,omitempty"`
	Delivery  *TaskDelivery    `json:"delivery,omitempty"`
	Comments  []ReviewComment  `json:"-"`
	Responses []ReviewResponse `json:"-"`
}

const taskColumns = `COALESCE(arc.generation,0), COALESCE(arc.archived_at,0), COALESCE(arc.cleaned_at,0), COALESCE(arc.cleaning,0), t.id, t.title, t.host_id, t.lead_name, t.lead_identity,
	       t.reviewer_name, t.reviewer_identity, e.id, e.kind, e.revision, e.note, e.created_at, w.repo, w.base, COALESCE(w.target,''),
	       COALESCE(l.model,''),COALESCE(l.effort,''),COALESCE(l.review_agent,''),COALESCE(l.review_model,''),COALESCE(l.review_effort,''),COALESCE(l.rework_limit,0),COALESCE(l.rework_stopped,0),
           (SELECT COUNT(*) FROM task_events re JOIN task_reviews rr ON rr.submission_id=re.id WHERE re.task_id=t.id AND rr.return_event<>0),
	       COALESCE((SELECT cd.thread FROM task_launches cl JOIN task_dispatches cd ON cd.task_id=cl.task_id
	         WHERE cl.task_id=t.id AND cl.user_id=t.user_id AND cd.state='sent' AND cd.repo=w.repo), '')`

const taskFrom = `
	FROM tasks t
	LEFT JOIN task_archives arc ON arc.task_id=t.id
	LEFT JOIN task_events e ON e.id = (SELECT id FROM task_events WHERE task_id = t.id ORDER BY id DESC LIMIT 1)
	LEFT JOIN task_workspaces w ON w.task_id = t.id
	LEFT JOIN task_launches l ON l.task_id=t.id AND l.user_id=t.user_id`
const taskSelect = `SELECT ` + taskColumns + taskFrom + ` WHERE t.user_id = ?`

func scanTask(row interface{ Scan(...any) error }, extra ...any) (Task, error) {
	var task Task
	var id, created sql.NullInt64
	var kind, revision, note, repo, base sql.NullString
	fields := []any{&task.Generation, &task.ArchivedAt, &task.CleanedAt, &task.Cleaning, &task.ID, &task.Title, &task.HostID, &task.Lead.Name, &task.Lead.Identity,
		&task.Reviewer.Name, &task.Reviewer.Identity, &id, &kind, &revision, &note, &created, &repo, &base, &task.Target, &task.LeadModel, &task.LeadEffort, &task.ReviewAgent, &task.ReviewModel, &task.ReviewEffort, &task.ReworkLimit, &task.ReworkStopped, &task.ReworkUsed, &task.ChatThread}
	err := row.Scan(append(fields, extra...)...)
	if errors.Is(err, sql.ErrNoRows) {
		return Task{}, ErrNotFound
	}
	if err != nil {
		return Task{}, err
	}
	if id.Valid {
		task.Latest = &TaskEvent{ID: id.Int64, Kind: kind.String, Revision: revision.String, Note: note.String, CreatedAt: created.Int64}
	}
	if repo.Valid {
		task.Workspace = &TaskWorkspace{Repo: repo.String, Base: base.String, Target: task.Target}
	}
	task.Chat = task.CleanedAt == 0 && task.ChatThread != "" && task.HostID != nil
	return task, nil
}

func (s *Store) CreateTask(ctx context.Context, owner, hostID int64, title string, lead, reviewer TaskSession) (int64, error) {
	return s.CreateTaskWithWorkspace(ctx, owner, hostID, title, lead, reviewer, nil)
}

func (s *Store) CreateTaskWithWorkspace(ctx context.Context, owner, hostID int64, title string, lead, reviewer TaskSession, workspace *TaskWorkspace) (int64, error) {
	return s.CreateTaskWithLaunch(ctx, owner, hostID, title, lead, reviewer, workspace, nil)
}

func (s *Store) CreateTaskWithLaunch(ctx context.Context, owner, hostID int64, title string, lead, reviewer TaskSession, workspace *TaskWorkspace, launch *Launch) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var id int64
	err = tx.QueryRowContext(ctx, `
		INSERT INTO tasks(user_id, host_id, title, lead_name, lead_identity, reviewer_name, reviewer_identity)
		SELECT user_id, id, ?, ?, ?, ?, ? FROM hosts WHERE user_id = ? AND id = ? RETURNING id`,
		title, lead.Name, lead.Identity, reviewer.Name, reviewer.Identity, owner, hostID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	if workspace != nil {
		if _, err := tx.ExecContext(ctx, "INSERT INTO task_workspaces(task_id, repo, base, target) VALUES (?, ?, ?, ?)", id, workspace.Repo, workspace.Base, workspace.Target); err != nil {
			return 0, err
		}
	}
	if launch != nil {
		if _, err := tx.ExecContext(ctx, `INSERT INTO task_launches(task_id,user_id,request_key,model,effort,source_task,review_agent,review_model,review_effort,rework_limit)
			VALUES (?,?,?,?,?,?,?,?,?,?)`, id, owner, launch.Key, launch.Model, launch.Effort, launch.Source, launch.ReviewAgent, launch.ReviewModel, launch.ReviewEffort, launch.ReworkLimit); err != nil {
			return 0, err
		}
	}
	return id, tx.Commit()
}

func (s *Store) ListTasks(ctx context.Context, owner int64) ([]WorkbenchTask, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+taskColumns+`,
		COALESCE(r.state, ''), COALESCE(r.verdict,''), COALESCE(f.state, ''), COALESCE(d.state, ''), COALESCE(h.state, ''),COALESCE(m.state,'')`+taskFrom+`
 LEFT JOIN task_merges m ON m.task_id=t.id
		LEFT JOIN task_reviews r ON r.submission_id = e.id
		LEFT JOIN task_deliveries f ON f.event_id = e.id
		LEFT JOIN task_dispatches d ON d.id = (
			SELECT id FROM task_dispatches WHERE task_id = t.id ORDER BY id DESC LIMIT 1)
		LEFT JOIN task_handoffs h ON h.id = (
			SELECT id FROM task_handoffs WHERE task_id = t.id AND after_event = COALESCE(e.id, 0)
				AND state <> 'superseded' ORDER BY id DESC LIMIT 1)
		WHERE t.user_id = ? ORDER BY t.id DESC`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tasks := []WorkbenchTask{}
	for rows.Next() {
		var item WorkbenchTask
		task, err := scanTask(rows, &item.ReviewState, &item.ReviewVerdict, &item.DeliveryState, &item.DispatchState, &item.HandoffState, &item.MergeState)
		if err != nil {
			return nil, err
		}
		item.Task = task
		tasks = append(tasks, item)
	}
	return tasks, rows.Err()
}

func (s *Store) GetTask(ctx context.Context, owner, id int64) (Task, error) {
	return scanTask(s.db.QueryRowContext(ctx, taskSelect+` AND t.id = ?`, owner, id))
}

func (s *Store) TaskHistory(ctx context.Context, owner, id int64) ([]TaskEvent, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT e.id, e.kind, e.revision, e.note, e.created_at, r.state, r.result, r.commands, r.error,
			r.started_at, r.finished_at, COALESCE(r.verdict,''),COALESCE(r.reason,''),COALESCE(r.return_event,0), d.state, d.detail, d.turn, d.checked_at, COALESCE(d.receipt_key,'') FROM task_events e
		JOIN tasks t ON t.id = e.task_id LEFT JOIN task_reviews r ON r.submission_id = e.id
		LEFT JOIN task_deliveries d ON d.event_id = e.id
		WHERE t.user_id = ? AND t.id = ? ORDER BY e.id DESC`, owner, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []TaskEvent{}
	for rows.Next() {
		var event TaskEvent
		var state, result, commands, message sql.NullString
		var verdict, reason string
		var returned int64
		var deliveryState, detail, turn sql.NullString
		var receiptKey string
		var started, finished, checked sql.NullInt64
		if err := rows.Scan(&event.ID, &event.Kind, &event.Revision, &event.Note, &event.CreatedAt,
			&state, &result, &commands, &message, &started, &finished, &verdict, &reason, &returned, &deliveryState, &detail, &turn, &checked, &receiptKey); err != nil {
			return nil, err
		}
		if state.Valid {
			review, err := decodeReview(state.String, result.String, commands.String, message.String)
			if err != nil {
				return nil, err
			}
			review.StartedAt, review.FinishedAt = started.Int64, finished.Int64
			review.Verdict, review.Reason, review.ReturnEvent = verdict, reason, returned
			event.Review = &review
		}
		if deliveryState.Valid {
			event.Delivery = &TaskDelivery{State: deliveryState.String, Detail: detail.String, Turn: turn.String, CheckedAt: checked.Int64, ReceiptKey: receiptKey}
		}
		events = append(events, event)
	}
	return events, rows.Err()
}

// AppendTaskEvent checks the last event and writes the next one in one transaction.
// A request left open on another device cannot review a newer revision.
func (s *Store) AppendTaskEvent(ctx context.Context, owner, id, after int64, event TaskEvent, reviewRepo, thread string) (TaskEvent, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return TaskEvent{}, err
	}
	defer tx.Rollback()
	event, err = appendTaskEvent(ctx, tx, owner, id, after, event, reviewRepo, thread)
	if err != nil {
		return TaskEvent{}, err
	}
	return event, tx.Commit()
}

func appendTaskEvent(ctx context.Context, tx *sql.Tx, owner, id, after int64, event TaskEvent, reviewRepo, thread string) (TaskEvent, error) {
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
	if thread != "" && event.Kind != "changes_requested" {
		return TaskEvent{}, ErrTaskConflict
	}
	if (len(event.Comments) > 0 && event.Kind != "changes_requested") || (len(event.Responses) > 0 && event.Kind != "submit") {
		return TaskEvent{}, ErrTaskConflict
	}
	switch event.Kind {
	case "submit":
		if task.ReviewAgent == "manual" && reviewRepo != "" {
			return TaskEvent{}, ErrTaskConflict
		}
		if (previous.Kind != "" && previous.Kind != "changes_requested") || event.Revision == previous.Revision {
			return TaskEvent{}, ErrTaskConflict
		}
		if len(event.Responses) > 0 {
			if err := verifyReviewResponses(ctx, tx, id, event.Responses); err != nil {
				return TaskEvent{}, err
			}
		}
		if previous.ID == 0 {
			if err := endPendingDispatch(ctx, tx, id); err != nil {
				return TaskEvent{}, err
			}
		}
		if previous.ID != 0 {
			if err := endPendingFeedback(ctx, tx, previous.ID); err != nil {
				return TaskEvent{}, err
			}
		}
	case "changes_requested", "approved":
		if previous.Kind != "submit" || reviewRepo != "" {
			return TaskEvent{}, ErrTaskConflict
		}
		event.Revision = previous.Revision
		if event.Kind == "approved" {
			ids, err := openReviewItems(ctx, tx, id)
			if err != nil {
				return TaskEvent{}, err
			}
			if len(ids) > 0 {
				return TaskEvent{}, ErrReviewItemsOpen
			}
		}
	default:
		return TaskEvent{}, ErrTaskConflict
	}
	event.CreatedAt = time.Now().Unix()
	err = tx.QueryRowContext(ctx, `INSERT INTO task_events(task_id, kind, revision, note, created_at)
		VALUES (?, ?, ?, ?, ?) RETURNING id`, id, event.Kind, event.Revision, event.Note, event.CreatedAt).Scan(&event.ID)
	if err != nil {
		return TaskEvent{}, err
	}
	if err := saveReviewDetails(ctx, tx, event); err != nil {
		return TaskEvent{}, err
	}
	if reviewRepo != "" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO task_reviews(submission_id, repo, state) VALUES (?, ?, 'queued')`,
			event.ID, reviewRepo); err != nil {
			return TaskEvent{}, err
		}
		event.Review = &TaskReview{State: "queued"}
	}
	if thread != "" {
		event.Delivery = &TaskDelivery{State: "pending"}
		if err := tx.QueryRowContext(ctx, `INSERT INTO task_deliveries(event_id, thread, state, receipt_key)
			VALUES (?, ?, 'pending', lower(hex(randomblob(16)))) RETURNING receipt_key`,
			event.ID, thread).Scan(&event.Delivery.ReceiptKey); err != nil {
			return TaskEvent{}, err
		}
	}
	return event, nil
}
