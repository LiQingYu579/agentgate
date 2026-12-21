package store

import (
	"context"
	"database/sql"
	"errors"
)

type Launch struct {
	ReworkLimit  int    `json:"rework_limit,omitempty"`
	ReviewAgent  string `json:"review_agent,omitempty"`
	ReviewModel  string `json:"review_model,omitempty"`
	ReviewEffort string `json:"review_effort,omitempty"`

	Key    string `json:"key"`
	Model  string `json:"model"`
	Effort string `json:"effort"`
	Source int64  `json:"source"`
}

type LeadHistory struct {
	ID     int64  `json:"id"`
	Title  string `json:"title"`
	Thread string `json:"-"`
}

// Never enumerate the Linux account's private Codex history.
func (s *Store) LeadHistory(ctx context.Context, owner, host int64, repo string) ([]LeadHistory, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.id,t.title,d.thread FROM tasks t
		JOIN task_dispatches d ON d.task_id=t.id
		JOIN task_workspaces w ON w.task_id=t.id
		WHERE t.user_id=? AND t.host_id=? AND w.repo=? AND d.repo=? AND d.state='sent'
		ORDER BY t.id DESC`, owner, host, repo, repo)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []LeadHistory{}
	for rows.Next() {
		var item LeadHistory
		if err := rows.Scan(&item.ID, &item.Title, &item.Thread); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) FindLaunch(ctx context.Context, owner int64, key string) (Task, Launch, error) {
	var l Launch
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT task_id,request_key,model,effort,source_task,review_agent,review_model,review_effort,rework_limit
		FROM task_launches WHERE user_id=? AND request_key=?`, owner, key).Scan(&id, &l.Key, &l.Model, &l.Effort, &l.Source, &l.ReviewAgent, &l.ReviewModel, &l.ReviewEffort, &l.ReworkLimit)
	if errors.Is(err, sql.ErrNoRows) {
		return Task{}, l, ErrNotFound
	}
	if err != nil {
		return Task{}, l, err
	}
	task, err := s.GetTask(ctx, owner, id)
	return task, l, err
}

func (s *Store) PendingLaunch(ctx context.Context, owner, id int64) (*Launch, error) {
	var l Launch
	err := s.db.QueryRowContext(ctx, `SELECT request_key,model,effort,source_task,review_agent,review_model,review_effort,rework_limit
		FROM task_launches l JOIN tasks t ON t.id=l.task_id
		WHERE t.user_id=? AND l.user_id=t.user_id AND t.id=? AND t.lead_identity=''`, owner, id).
		Scan(&l.Key, &l.Model, &l.Effort, &l.Source, &l.ReviewAgent, &l.ReviewModel, &l.ReviewEffort, &l.ReworkLimit)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &l, err
}

func (s *Store) BindLaunch(ctx context.Context, owner, id int64, lead TaskSession) error {
	res, err := s.db.ExecContext(ctx, `UPDATE tasks SET lead_identity=? WHERE id=? AND user_id=? AND lead_name=?
		AND lead_identity='' AND host_id IS NOT NULL AND id IN (SELECT task_id FROM task_launches)`, lead.Identity, id, owner, lead.Name)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return ErrTaskConflict
	}
	return nil
}
