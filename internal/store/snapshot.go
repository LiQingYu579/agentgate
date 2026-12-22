package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/LiQingYu579/agentgate/internal/vault"
)

type SnapshotInfo struct {
	Users, Hosts, Tasks, Events, Reviews, Archives, Secrets int
	Workspaces                                              []SnapshotWorkspace
}

type SnapshotWorkspace struct {
	ID                           int64
	Repo, Base, Target, Revision string
	Cleaned                      bool
}

func snapshotDB(path, mode string) (*sql.DB, error) {
	p, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if strings.ContainsAny(p, "?#%") {
		return nil, errors.New("数据库路径含 SQLite URI 特殊字符")
	}
	info, err := os.Lstat(p)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return nil, errors.New("需要非空的常规数据库文件")
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(p)+"?mode="+mode+"&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

// Snapshot copies a consistent view including committed WAL pages. dest must
// be a fresh path in a private temporary directory owned by the caller.
func Snapshot(ctx context.Context, src, dest string) error {
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) || !filepath.IsAbs(dest) || strings.ContainsAny(dest, "?#%") {
		return errors.New("需要新的临时数据库路径")
	}
	db, err := snapshotDB(src, "ro")
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err = db.ExecContext(ctx, "VACUUM INTO ?", dest); err != nil {
		return err
	}
	copyDB, err := snapshotDB(dest, "rw")
	if err != nil {
		return err
	}
	defer copyDB.Close()
	// Only the detached copy is modified. The FK also removes push subscriptions.
	_, err = copyDB.ExecContext(ctx, `PRAGMA journal_mode=DELETE; PRAGMA secure_delete=ON; DELETE FROM login_sessions;`)
	return err
}

// Inspect opens an existing database without running migrations or starting workers.
func Inspect(ctx context.Context, path string, v *vault.Vault, detached bool) (SnapshotInfo, error) {
	var s SnapshotInfo
	db, err := snapshotDB(path, "ro")
	if err != nil {
		return s, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return s, err
	}
	defer tx.Rollback()
	var integrity string
	var broken, busy, sessions int
	if err = tx.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil {
		return s, err
	}
	if integrity != "ok" {
		return s, errors.New("SQLite 完整性检查失败")
	}
	err = tx.QueryRowContext(ctx, `SELECT
 (SELECT count(*) FROM pragma_foreign_key_check),
 (SELECT count(*) FROM users),(SELECT count(*) FROM hosts),
 (SELECT count(*) FROM tasks),(SELECT count(*) FROM task_events),
 (SELECT count(*) FROM task_reviews),(SELECT count(*) FROM task_archives WHERE archived_at>0),
 (SELECT count(*) FROM login_sessions)+(SELECT count(*) FROM push_subscriptions),
 EXISTS (SELECT 1 FROM task_reviews WHERE state IN ('queued','running')
 UNION ALL SELECT 1 FROM task_handoffs WHERE state IN ('queued','running')
 UNION ALL SELECT 1 FROM task_deliveries WHERE state IN ('pending','sending')
 UNION ALL SELECT 1 FROM task_dispatches WHERE state IN ('pending','sending')
 UNION ALL SELECT 1 FROM task_merges WHERE state IN ('merging','queued','checking')
 UNION ALL SELECT 1 FROM task_archives WHERE cleaning<>0)`).Scan(&broken, &s.Users, &s.Hosts, &s.Tasks, &s.Events, &s.Reviews, &s.Archives, &sessions, &busy)
	if err != nil {
		return s, err
	}
	if broken != 0 || s.Users == 0 {
		return s, errors.New("数据库缺少用户或外键检查失败")
	}
	if detached && sessions != 0 {
		return s, errors.New("备份中仍有登录会话或订阅")
	}
	if detached && busy != 0 {
		return s, errors.New("尚有排队或执行中的任务操作，请等待完成后重新备份")
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,secret FROM hosts UNION ALL SELECT 0,private_key FROM push_identity`)
	if err != nil {
		return s, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var blob []byte
		if err := rows.Scan(&id, &blob); err != nil {
			return s, err
		}
		aad := vault.HostAAD(id)
		if id == 0 {
			aad = []byte(vault.PushKeyAAD)
		}
		if _, err := v.Open(blob, aad); err != nil {
			return s, errors.New("无法解密主机或推送凭据，请检查 AG_MASTER_KEY")
		}
		s.Secrets++
	}
	if err := rows.Err(); err != nil {
		return s, err
	}
	work, err := tx.QueryContext(ctx, `SELECT w.task_id,w.repo,w.base,w.target,COALESCE(a.cleaned_at,0)<>0,
 COALESCE((SELECT revision FROM task_events WHERE task_id=w.task_id AND kind='submit' ORDER BY id DESC LIMIT 1),'')
 FROM task_workspaces w LEFT JOIN task_archives a ON a.task_id=w.task_id ORDER BY w.task_id`)
	if err != nil {
		return s, err
	}
	defer work.Close()
	for work.Next() {
		var w SnapshotWorkspace
		if err := work.Scan(&w.ID, &w.Repo, &w.Base, &w.Target, &w.Cleaned, &w.Revision); err != nil {
			return s, err
		}
		s.Workspaces = append(s.Workspaces, w)
	}
	return s, work.Err()
}
