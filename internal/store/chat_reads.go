package store

import "context"

// Replies have opaque IDs. Independent receipts make delayed and duplicate
// requests harmless even when two devices come online in reverse order.
func (s *Store) MarkChatRead(ctx context.Context, owner, task int64, thread, reply string) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO chat_reads(task_id,user_id,thread,reply)
        SELECT id,user_id,?,? FROM tasks WHERE id=? AND user_id=?`, thread, reply, task, owner)
	return err
}

func (s *Store) ChatRead(ctx context.Context, owner, task int64, thread, reply string) (bool, error) {
	var read bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM chat_reads
        WHERE task_id=? AND user_id=? AND thread=? AND reply=?)`, task, owner, thread, reply).Scan(&read)
	return read, err
}
