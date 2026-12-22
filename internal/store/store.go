// Package store 是 SQLite 数据访问层。只有这里写 SQL，其他包通过方法调用。
package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite" // 纯 Go 的 SQLite 驱动，不需要 CGO，交叉编译方便
)

var ErrNotFound = errors.New("not found")

type Store struct {
	db *sql.DB
}

const schema = `
CREATE TABLE IF NOT EXISTS users (
	id            INTEGER PRIMARY KEY,
	username      TEXT NOT NULL UNIQUE,
	password_hash TEXT NOT NULL,
	created_at    INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS login_sessions (
	token_hash BLOB PRIMARY KEY,
	user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	expires_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS hosts (
	id         INTEGER PRIMARY KEY,
	user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	name       TEXT NOT NULL,
	address    TEXT NOT NULL,
	port       INTEGER NOT NULL,
	username   TEXT NOT NULL,
	auth_type  TEXT NOT NULL,
	secret     BLOB NOT NULL,
	host_key   TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS hosts_user ON hosts(user_id);
CREATE TABLE IF NOT EXISTS push_identity (
	id          INTEGER PRIMARY KEY CHECK (id = 1),
	public_key  TEXT NOT NULL,
	private_key BLOB NOT NULL
);
CREATE TABLE IF NOT EXISTS push_subscriptions (
	endpoint_hash TEXT PRIMARY KEY,
	session_hash  BLOB NOT NULL REFERENCES login_sessions(token_hash) ON DELETE CASCADE,
	sealed        BLOB NOT NULL
);
CREATE INDEX IF NOT EXISTS push_subscriptions_session ON push_subscriptions(session_hash);
`

// Open 打开（或新建）数据库并建表。
func Open(path string) (*Store, error) {
	dsn := "file:" + filepath.ToSlash(path) + "?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// SQLite 同一时间只允许一个写者；只开一个连接最简单，自用完全够。
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema + taskSchema + mergeSchema + archiveSchema); err != nil {
		db.Close()
		return nil, err
	}
	if err := migrateTaskColumns(db); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

// ---------- 用户 ----------

type User struct {
	ID           int64  `json:"id"`
	Username     string `json:"username"`
	PasswordHash string `json:"-"`
}

func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

func (s *Store) CreateUser(ctx context.Context, username, hash string) (int64, error) {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO users(username, password_hash, created_at) VALUES(?, ?, ?)`,
		username, hash, time.Now().Unix())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) UserByName(ctx context.Context, username string) (*User, error) {
	u := &User{}
	err := s.db.QueryRowContext(ctx,
		`SELECT id, username, password_hash FROM users WHERE username = ?`, username).
		Scan(&u.ID, &u.Username, &u.PasswordHash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return u, err
}

// ---------- 登录会话 ----------
// 数据库里只存 token 的 SHA-256。即使数据库泄露，也拿不到能用的 Cookie。

func (s *Store) CreateLoginSession(ctx context.Context, tokenHash []byte, userID int64, expires time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO login_sessions(token_hash, user_id, expires_at) VALUES(?, ?, ?)`,
		tokenHash, userID, expires.Unix())
	return err
}

func (s *Store) UserBySession(ctx context.Context, tokenHash []byte, now time.Time) (*User, error) {
	u := &User{}
	err := s.db.QueryRowContext(ctx, `
		SELECT u.id, u.username, u.password_hash
		FROM login_sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = ? AND s.expires_at > ?`, tokenHash, now.Unix()).
		Scan(&u.ID, &u.Username, &u.PasswordHash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return u, err
}

func (s *Store) DeleteLoginSession(ctx context.Context, tokenHash []byte) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM login_sessions WHERE token_hash = ?`, tokenHash)
	return err
}

func (s *Store) DeleteExpiredSessions(ctx context.Context, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM login_sessions WHERE expires_at <= ?`, now.Unix())
	return err
}

// ---------- 主机 ----------

type Host struct {
	ID        int64  `json:"id"`
	UserID    int64  `json:"-"`
	Name      string `json:"name"`
	Address   string `json:"address"`
	Port      int    `json:"port"`
	Username  string `json:"username"`
	AuthType  string `json:"auth_type"` // "password" 或 "key"
	Secret    []byte `json:"-"`         // 加密后的密码或私钥，永远不发给浏览器
	HostKey   string `json:"host_key"`  // 首次连接时记下的主机公钥指纹；空表示还没连过
	CreatedAt int64  `json:"created_at"`
}

// CreateHost 在一个事务里：先插入拿到 id，再用 seal(id) 加密凭据写回。
// 这样密文能绑定到它所在的那一行（见 vault 包的 AAD 说明）。
func (s *Store) CreateHost(ctx context.Context, h *Host, seal func(id int64) ([]byte, error)) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback() // 已提交时这是空操作

	res, err := tx.ExecContext(ctx, `
		INSERT INTO hosts(user_id, name, address, port, username, auth_type, secret, created_at)
		VALUES(?, ?, ?, ?, ?, ?, x'', ?)`,
		h.UserID, h.Name, h.Address, h.Port, h.Username, h.AuthType, time.Now().Unix())
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	sealed, err := seal(id)
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE hosts SET secret = ? WHERE id = ?`, sealed, id); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

const hostCols = `id, user_id, name, address, port, username, auth_type, secret, host_key, created_at`

func scanHost(row interface{ Scan(...any) error }) (*Host, error) {
	h := &Host{}
	err := row.Scan(&h.ID, &h.UserID, &h.Name, &h.Address, &h.Port, &h.Username, &h.AuthType, &h.Secret, &h.HostKey, &h.CreatedAt)
	return h, err
}

func (s *Store) ListHosts(ctx context.Context, userID int64) ([]*Host, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+hostCols+` FROM hosts WHERE user_id = ? ORDER BY name, id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Host{}
	for rows.Next() {
		h, err := scanHost(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// GetHost 总是带上 user_id 条件：用户只能拿到自己的主机，
// 猜别人的主机 id 也只会得到"不存在"。
func (s *Store) GetHost(ctx context.Context, userID, id int64) (*Host, error) {
	h, err := scanHost(s.db.QueryRowContext(ctx, `SELECT `+hostCols+` FROM hosts WHERE id = ? AND user_id = ?`, id, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return h, err
}

func (s *Store) DeleteHost(ctx context.Context, userID, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM hosts WHERE id = ? AND user_id = ?`, id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) SetHostKey(ctx context.Context, userID, id int64, fingerprint string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE hosts SET host_key = ? WHERE id = ? AND user_id = ?`, fingerprint, id, userID)
	return err
}
