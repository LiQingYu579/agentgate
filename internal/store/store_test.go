package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func openTest(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestChatReadIsolation(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	if _, err := s.db.Exec(`INSERT INTO users VALUES(1,'a','x',0),(2,'b','x',0);
		INSERT INTO tasks VALUES(1,1,NULL,'test','lead','a','review','b')`); err != nil {
		t.Fatal(err)
	}
	for _, reply := range []string{"new", "old", "old"} {
		if err := s.MarkChatRead(ctx, 1, 1, "thread", reply); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		user          int64
		thread, reply string
		want          bool
	}{{1, "thread", "new", true}, {2, "thread", "new", false}, {1, "other", "new", false}, {1, "thread", "next", false}} {
		if got, err := s.ChatRead(ctx, tc.user, 1, tc.thread, tc.reply); err != nil || got != tc.want {
			t.Fatalf("%+v: %v %v", tc, got, err)
		}
	}
}

func TestUsersAndSessions(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	if n, _ := s.CountUsers(ctx); n != 0 {
		t.Fatal("新库应该没有用户")
	}
	uid, err := s.CreateUser(ctx, "alice", "hash")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateUser(ctx, "alice", "hash"); err == nil {
		t.Fatal("用户名应该唯一")
	}
	now := time.Now()
	tok := []byte("token-hash")
	if err := s.CreateLoginSession(ctx, tok, uid, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	u, err := s.UserBySession(ctx, tok, now)
	if err != nil || u.Username != "alice" {
		t.Fatalf("应该找到 alice: %v %v", u, err)
	}
	if _, err := s.UserBySession(ctx, tok, now.Add(2*time.Hour)); !errors.Is(err, ErrNotFound) {
		t.Fatal("过期的会话不应该有效")
	}
	_ = s.DeleteLoginSession(ctx, tok)
	if _, err := s.UserBySession(ctx, tok, now); !errors.Is(err, ErrNotFound) {
		t.Fatal("删除后不应该有效")
	}
}

func TestHostsAreScopedToUser(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	alice, _ := s.CreateUser(ctx, "alice", "h")
	bob, _ := s.CreateUser(ctx, "bob", "h")

	var sealedFor int64
	id, err := s.CreateHost(ctx, &Host{UserID: alice, Name: "vm", Address: "10.0.0.1", Port: 22, Username: "me", AuthType: "password"},
		func(id int64) ([]byte, error) { sealedFor = id; return []byte("sealed"), nil })
	if err != nil {
		t.Fatal(err)
	}
	if sealedFor != id {
		t.Fatal("加密函数应该拿到新行的 id")
	}
	h, err := s.GetHost(ctx, alice, id)
	if err != nil || string(h.Secret) != "sealed" || h.Name != "vm" {
		t.Fatalf("读取主机不对: %+v %v", h, err)
	}
	if _, err := s.GetHost(ctx, bob, id); !errors.Is(err, ErrNotFound) {
		t.Fatal("bob 不应该看到 alice 的主机")
	}
	if err := s.DeleteHost(ctx, bob, id); !errors.Is(err, ErrNotFound) {
		t.Fatal("bob 不应该能删 alice 的主机")
	}
	_ = s.SetHostKey(ctx, alice, id, "SHA256:abc")
	h, _ = s.GetHost(ctx, alice, id)
	if h.HostKey != "SHA256:abc" {
		t.Fatal("主机指纹没有保存")
	}
	list, _ := s.ListHosts(ctx, alice)
	if len(list) != 1 {
		t.Fatal("alice 应该有 1 台主机")
	}
	if err := s.DeleteHost(ctx, alice, id); err != nil {
		t.Fatal(err)
	}
}

func TestCreateHostRollsBackOnSealError(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	uid, _ := s.CreateUser(ctx, "alice", "h")
	_, err := s.CreateHost(ctx, &Host{UserID: uid, Name: "x", Address: "a", Port: 22, Username: "u", AuthType: "password"},
		func(int64) ([]byte, error) { return nil, errors.New("boom") })
	if err == nil {
		t.Fatal("加密失败应该返回错误")
	}
	if list, _ := s.ListHosts(ctx, uid); len(list) != 0 {
		t.Fatal("加密失败时不应该留下半条记录")
	}
}
