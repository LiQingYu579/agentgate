package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/LiQingYu579/agentgate/internal/store"
	"github.com/LiQingYu579/agentgate/internal/vault"
)

func TestBackupRecovery(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	t.Setenv("AG_DATA_DIR", root)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	key, err := vault.GenerateKey()
	must(err)
	t.Setenv("AG_MASTER_KEY", key)
	raw, err := vault.ParseKey(key)
	must(err)
	v, err := vault.New(raw)
	must(err)
	run := func(args ...string) error { return maintenance(args) }
	file := filepath.Join(root, "safe.agbackup")
	target := filepath.Join(root, "restore")
	if run("backup", file) == nil || run("doctor") == nil {
		t.Fatal("missing source accepted")
	}
	path := filepath.Join(root, "agentgate.db")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("source was created")
	}
	db, err := store.Open(path)
	must(err)
	defer db.Close()
	uid, err := db.CreateUser(ctx, "private-username", "hash")
	must(err)
	hid, err := db.CreateHost(ctx, &store.Host{UserID: uid, Name: "host"}, func(id int64) ([]byte, error) { return v.Seal([]byte("ssh-password"), vault.HostAAD(id)) })
	must(err)
	id, err := db.CreateTask(ctx, uid, hid, "private-title", store.TaskSession{Name: "lead"}, store.TaskSession{Name: "review"})
	must(err)
	token := []byte("session")
	must(db.CreateLoginSession(ctx, token, uid, time.Now().Add(time.Hour)))
	sealed, err := v.Seal([]byte("push"), []byte(vault.PushKeyAAD))
	must(err)
	must(db.PutPushIdentity(ctx, "pub", sealed))
	must(db.PutPushDevice(ctx, token, store.PushDevice{ID: "device", Sealed: []byte("sub")}, 3))
	must(run("doctor"))
	must(run("backup", file))
	must(run("verify-backup", file))
	b, err := os.ReadFile(file)
	must(err)
	for _, s := range []string{"private-username", "private-title", "ssh-password", "SQLite format", key} {
		if bytes.Contains(b, []byte(s)) {
			t.Fatal("plaintext exposed")
		}
	}
	if run("backup", file) == nil || run("restore", file, root) == nil {
		t.Fatal("overwrote existing target")
	}
	same, err := os.ReadFile(file)
	must(err)
	if !bytes.Equal(b, same) {
		t.Fatal("backup replaced")
	}
	wrong, err := vault.GenerateKey()
	must(err)
	t.Setenv("AG_MASTER_KEY", wrong)
	if run("doctor") == nil || run("backup", file+".bad") == nil || run("verify-backup", file) == nil || run("restore", file, target) == nil {
		t.Fatal("wrong key accepted")
	}
	t.Setenv("AG_MASTER_KEY", key)
	b[len(b)-1] ^= 1
	for i, data := range [][]byte{b, b[:12], b[:len(b)-1]} {
		bad := filepath.Join(root, "broken")
		must(os.WriteFile(bad, data, 0600))
		if run("restore", bad, target) == nil || run("verify-backup", bad) == nil {
			t.Fatalf("corruption %d accepted", i)
		}
	}
	must(run("restore", file, target))
	restored := filepath.Join(target, "agentgate.db")
	if runtime.GOOS != "windows" {
		for _, p := range []string{file, target, restored} {
			st, err := os.Stat(p)
			must(err)
			if st.Mode().Perm()&0077 != 0 {
				t.Fatal("permissions too broad")
			}
		}
	}
	copyDB, err := store.Open(restored)
	must(err)
	defer copyDB.Close()
	if _, err = copyDB.UserBySession(ctx, token, time.Now()); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("old login still valid")
	}
	_, err = db.UserBySession(ctx, token, time.Now())
	must(err)
	for conn, count := range map[*store.Store]int{db: 1, copyDB: 0} {
		devices, err := conn.PushDevices(ctx, uid)
		must(err)
		if len(devices) != count {
			t.Fatal("wrong subscriptions")
		}
	}
	host, err := copyDB.GetHost(ctx, uid, hid)
	must(err)
	plain, err := v.Open(host.Secret, vault.HostAAD(hid))
	must(err)
	tasks, err := copyDB.ListTasks(ctx, uid)
	must(err)
	if string(plain) != "ssh-password" || len(tasks) != 1 || tasks[0].Title != "private-title" {
		t.Fatal("lost data")
	}
	_, err = db.QueueHandoff(ctx, uid, hid, id, 0, root, strings.Repeat("a", 40))
	must(err)
	if err = run("backup", file+".busy"); err == nil || !strings.Contains(err.Error(), "排队") {
		t.Fatalf("active backup: %v", err)
	}
}

func TestDoctorWorkspaceRecovery(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	mustGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "core.hooksPath=/dev/null", "-C", root}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	mustGit("init", "-q", "-b", "main", repo)
	mustGit("-C", repo, "commit", "--allow-empty", "-qm", "base")
	w := store.SnapshotWorkspace{ID: 1, Repo: repo, Base: mustGit("-C", repo, "rev-parse", "HEAD"), Target: "main"}
	check := func(ok bool) {
		t.Helper()
		if err := checkWorkspace(t.Context(), root, w); (err == nil) != ok {
			t.Fatalf("expected ok=%v, got %v", ok, err)
		}
	}
	check(false)
	dir := filepath.Join(root, "worktrees", "task-1")
	mustGit("-C", repo, "worktree", "add", "-q", "-b", "agentgate/task-1", dir)
	check(true)
	mustGit("-C", repo, "commit", "--allow-empty", "-qm", "separate")
	w.Revision = mustGit("-C", repo, "rev-parse", "HEAD")
	check(false)
	w.Revision = w.Base
	mustGit("-C", repo, "worktree", "remove", dir)
	check(false)
	w.Cleaned = true
	check(true)
	w.Target = "absent"
	check(false)
}
