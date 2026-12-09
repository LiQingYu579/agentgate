package sshx

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestQuoteShell(t *testing.T) {
	cases := map[string]string{
		"main":      `'main'`,
		"it's":      `'it'\''s'`,
		"$(rm -rf)": `'$(rm -rf)'`,
		"a b; c":    `'a b; c'`,
	}
	for in, want := range cases {
		if got := QuoteShell(in); got != want {
			t.Errorf("QuoteShell(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestValidSessionName(t *testing.T) {
	for _, ok := range []string{"main", "work-1", "A_b"} {
		if !ValidSessionName(ok) {
			t.Errorf("%q 应该合法", ok)
		}
	}
	for _, bad := range []string{"", "a b", "a;b", "$(x)", "中文", "a/b", string(make([]byte, 65))} {
		if ValidSessionName(bad) {
			t.Errorf("%q 应该不合法", bad)
		}
	}
}

func TestParseSessions(t *testing.T) {
	out := "main|2|1|1700000000|12:1700000000:$3:1700000000\nbad |name|1|0|1700000001|12:1700000000:$4:1700000001\n\ngarbage\n"
	got := parseSessions(out)
	if len(got) != 2 {
		t.Fatalf("应该解析出 2 个会话，得到 %d", len(got))
	}
	if got[0].Name != "main" || got[0].Windows != 2 || got[0].Attached != 1 || !got[0].Valid || got[0].Identity != "12:1700000000:$3:1700000000" {
		t.Fatalf("第一个会话解析不对: %+v", got[0])
	}
	if got[1].Valid || got[1].Name != "bad |name" || got[1].Identity != "" {
		t.Fatal("带空格的名字应该标记为不可接入")
	}
}

// startTestServer 在本机起一个最小的 SSH 服务器，只接受 alice/secret，
// 收到 exec 请求就回一行字。用来测试 Dial 的认证和首次信任逻辑。
func startTestServer(t *testing.T) (addr string, port int) {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
			if c.User() == "alice" && string(pw) == "secret" {
				return nil, nil
			}
			return nil, errors.New("denied")
		},
	}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go serveConn(nc, cfg)
		}
	}()
	host, p, _ := net.SplitHostPort(ln.Addr().String())
	port, _ = strconv.Atoi(p)
	return host, port
}

func serveConn(nc net.Conn, cfg *ssh.ServerConfig) {
	_, chans, reqs, err := ssh.NewServerConn(nc, cfg)
	if err != nil {
		nc.Close()
		return
	}
	go ssh.DiscardRequests(reqs)
	for nch := range chans {
		ch, in, err := nch.Accept()
		if err != nil {
			continue
		}
		go func() {
			for req := range in {
				if req.Type == "exec" {
					req.Reply(true, nil)
					io.WriteString(ch, "main|1|0|1700000000|12:1700000000:$0:1700000000\n")
					ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
					ch.Close()
					return
				}
				req.Reply(false, nil)
			}
		}()
	}
}

func TestDialTrustOnFirstUse(t *testing.T) {
	host, port := startTestServer(t)
	ctx := context.Background()

	r, err := Dial(ctx, Target{Address: host, Port: port, User: "alice", Password: "secret"})
	if err != nil {
		t.Fatalf("第一次连接应该成功: %v", err)
	}
	if r.Fingerprint == "" {
		t.Fatal("应该返回主机指纹")
	}
	sessions, err := ListSessions(ctx, r.Client)
	if err != nil || len(sessions) != 1 || sessions[0].Name != "main" {
		t.Fatalf("列会话不对: %+v %v", sessions, err)
	}
	r.Client.Close()

	// 带着正确的指纹再连：成功
	r2, err := Dial(ctx, Target{Address: host, Port: port, User: "alice", Password: "secret", KnownFingerprint: r.Fingerprint})
	if err != nil {
		t.Fatalf("指纹一致应该成功: %v", err)
	}
	r2.Client.Close()

	// 指纹对不上：必须拒绝，而且要在发送密码之前就拒绝
	_, err = Dial(ctx, Target{Address: host, Port: port, User: "alice", Password: "secret", KnownFingerprint: "SHA256:something-else"})
	if !errors.Is(err, ErrHostKeyChanged) {
		t.Fatalf("指纹变化应该报 ErrHostKeyChanged，得到 %v", err)
	}
}

func TestDialWrongPassword(t *testing.T) {
	host, port := startTestServer(t)
	_, err := Dial(context.Background(), Target{Address: host, Port: port, User: "alice", Password: "nope"})
	if !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("密码错误应该报 ErrAuthFailed，得到 %v", err)
	}
}

func TestDialHandshakeDeadline(t *testing.T) {
	listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	// TCP 可以接通，测试服务保持安静，不发送 SSH 握手数据。
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	addr := listener.Addr().(*net.TCPAddr)
	_, err = Dial(ctx, Target{Address: addr.IP.String(), Port: addr.Port, User: "alice", Password: "secret"})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("SSH 握手应返回 deadline exceeded，得到 %v", err)
	}
}

func TestAttachCommandQuotesName(t *testing.T) {
	cmd := AttachCommand("main")
	if want := " agentgate 'main'"; cmd[len(cmd)-len(want):] != want {
		t.Fatalf("会话名应该作为转义后的位置参数传入: %s", cmd)
	}
}
