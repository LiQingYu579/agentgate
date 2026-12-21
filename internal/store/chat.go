package store

import "context"

// Claim before turn/start. A lost receipt must not allow a second start from
// the same snapshot, including after a gateway restart or on another device.
func (s *Store) ClaimChat(ctx context.Context, owner, id int64, thread, after, key string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO task_chat_sends(task_id,after_turn,request_key)
		SELECT t.id,?,? FROM tasks t JOIN task_launches l ON l.task_id=t.id
		JOIN task_dispatches d ON d.task_id=t.id AND d.state='sent'
		WHERE t.id=? AND t.user_id=? AND d.thread=? AND t.host_id IS NOT NULL
		AND NOT EXISTS (SELECT 1 FROM task_events e WHERE e.task_id=t.id AND e.kind='approved')
		ON CONFLICT DO NOTHING`, after, key, id, owner, thread)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (s *Store) ReleaseRejectedChat(ctx context.Context, id int64, key string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM task_chat_sends WHERE task_id=? AND request_key=?`, id, key)
	return err
}
