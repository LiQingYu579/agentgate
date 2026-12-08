package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

var ErrPushLimit = errors.New("push subscription limit")

type PushDevice struct {
	ID     string
	Sealed []byte
}

func (s *Store) PushIdentity(ctx context.Context) (public string, sealed []byte, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT public_key, private_key FROM push_identity WHERE id = 1`).Scan(&public, &sealed)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return
}

func (s *Store) PutPushIdentity(ctx context.Context, public string, sealed []byte) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO push_identity VALUES(1, ?, ?) ON CONFLICT(id) DO NOTHING`, public, sealed)
	return err
}

func (s *Store) PutPushDevice(ctx context.Context, token []byte, device PushDevice, limit int) error {
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO push_subscriptions (endpoint_hash, session_hash, sealed)
		SELECT ?, token_hash, ? FROM login_sessions AS current WHERE token_hash = ? AND expires_at > ?
		  AND (SELECT COUNT(*) FROM push_subscriptions p JOIN login_sessions ls ON ls.token_hash = p.session_hash
		       WHERE ls.user_id = current.user_id AND ls.expires_at > ? AND p.endpoint_hash <> ?) < ?
		ON CONFLICT(endpoint_hash) DO UPDATE SET session_hash = excluded.session_hash, sealed = excluded.sealed`,
		device.ID, device.Sealed, token, time.Now().Unix(), time.Now().Unix(), device.ID, limit)
	if err != nil {
		return err
	}
	rows, err := res.RowsAffected()
	if err == nil && rows == 0 {
		return ErrPushLimit
	}
	return err
}

func (s *Store) HasPushDevice(ctx context.Context, token []byte, id string) (bool, error) {
	var yes bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM push_subscriptions WHERE endpoint_hash = ? AND session_hash = ?)`, id, token).Scan(&yes)
	return yes, err
}

func (s *Store) DeletePushDevice(ctx context.Context, token []byte, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM push_subscriptions WHERE endpoint_hash = ? AND session_hash = ?`, id, token)
	return err
}

func (s *Store) ExpirePushDevice(ctx context.Context, device PushDevice) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM push_subscriptions WHERE endpoint_hash = ? AND sealed = ?`, device.ID, device.Sealed)
	return err
}

func (s *Store) PushDevices(ctx context.Context, userID int64) ([]PushDevice, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT p.endpoint_hash, p.sealed FROM push_subscriptions p
		JOIN login_sessions s ON s.token_hash = p.session_hash WHERE s.user_id = ? AND s.expires_at > ?`, userID, time.Now().Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var devices []PushDevice
	for rows.Next() {
		var d PushDevice
		if err := rows.Scan(&d.ID, &d.Sealed); err != nil {
			return nil, err
		}
		devices = append(devices, d)
	}
	return devices, rows.Err()
}
