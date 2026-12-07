// Package sshx 负责以用户的身份 SSH 到目标主机。
package sshx

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// ErrHostKeyChanged 表示主机这次出示的公钥和第一次记下的不一样。
// 可能是重装了系统，也可能是中间人攻击，所以一律拒绝，让用户自己确认。
var ErrHostKeyChanged = errors.New("主机公钥变了")

// ErrAuthFailed 表示用户名或密码/私钥不对。
var ErrAuthFailed = errors.New("认证失败")

const dialTimeout = 15 * time.Second

type Target struct {
	Address    string
	Port       int
	User       string
	Password   string
	PrivateKey []byte
	// KnownFingerprint 是之前记下的主机公钥指纹；空字符串表示第一次连接。
	KnownFingerprint string
}

type Result struct {
	Client *ssh.Client
	// Fingerprint 是这次看到的主机公钥指纹。第一次连接时，调用方把它存起来（TOFU）。
	Fingerprint string
}

// Dial 建立 SSH 连接。ctx 被取消时（比如浏览器关掉了），握手会立即中止。
func Dial(ctx context.Context, t Target) (*Result, error) {
	var auths []ssh.AuthMethod
	if len(t.PrivateKey) > 0 {
		signer, err := ssh.ParsePrivateKey(t.PrivateKey)
		if err != nil {
			return nil, fmt.Errorf("私钥无法使用: %w", err)
		}
		auths = append(auths, ssh.PublicKeys(signer))
	}
	if t.Password != "" {
		pw := t.Password
		auths = append(auths,
			ssh.Password(pw),
			// 有些服务器只开了 keyboard-interactive，这里把密码当作回答。
			ssh.KeyboardInteractive(func(_, _ string, questions []string, echos []bool) ([]string, error) {
				answers := make([]string, len(questions))
				for i := range questions {
					if !echos[i] {
						answers[i] = pw
					}
				}
				return answers, nil
			}))
	}
	if len(auths) == 0 {
		return nil, errors.New("这台主机没有保存凭据")
	}

	var seen string
	cfg := &ssh.ClientConfig{
		User:    t.User,
		Auth:    auths,
		Timeout: dialTimeout,
		// TOFU（Trust On First Use，首次信任）：第一次连接记下指纹，之后必须一致。
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			fp := ssh.FingerprintSHA256(key)
			if seen != "" { // 同一连接后续的重新协商密钥，必须还是同一把公钥
				if fp != seen {
					return ErrHostKeyChanged
				}
				return nil
			}
			if t.KnownFingerprint != "" && fp != t.KnownFingerprint {
				return fmt.Errorf("%w：之前是 %s，现在是 %s", ErrHostKeyChanged, t.KnownFingerprint, fp)
			}
			seen = fp
			return nil
		},
	}

	addr := net.JoinHostPort(t.Address, strconv.Itoa(t.Port))
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	// 握手期间如果 ctx 结束，直接关掉 socket，握手立刻失败返回。
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	c, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	stop()
	if cause := ctx.Err(); cause != nil {
		// 关闭 socket 会让 SSH 握手报连接关闭。保留超时或取消的真实原因。
		if c != nil {
			c.Close()
		} else {
			conn.Close()
		}
		return nil, cause
	}
	if err != nil {
		conn.Close()
		if errors.Is(err, ErrHostKeyChanged) {
			return nil, err
		}
		if isAuthError(err) {
			return nil, ErrAuthFailed
		}
		return nil, err
	}
	client := ssh.NewClient(c, chans, reqs)
	go keepalive(client)
	return &Result{Client: client, Fingerprint: seen}, nil
}

// isAuthError 识别 x/crypto/ssh 在认证失败时给出的错误文字。
func isAuthError(err error) bool {
	s := err.Error()
	return strings.Contains(s, "unable to authenticate") || strings.Contains(s, "no supported methods remain")
}

// keepalive 每 30 秒问一次服务器"你还在吗"，连续 3 次没回应就关闭连接。
// 否则网络断了（比如虚拟机挂起）连接会无声地挂着，浏览器一直等不到任何东西。
func keepalive(c *ssh.Client) {
	closed := make(chan struct{})
	go func() {
		_ = c.Wait()
		close(closed)
	}()
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	misses := 0
	for {
		select {
		case <-closed:
			return
		case <-t.C:
		}
		errc := make(chan error, 1)
		go func() {
			_, _, err := c.SendRequest("keepalive@openssh.com", true, nil)
			errc <- err
		}()
		select {
		case <-closed:
			return
		case err := <-errc:
			if err != nil {
				misses++
			} else {
				misses = 0
			}
		case <-time.After(15 * time.Second):
			misses++
		}
		if misses >= 3 {
			c.Close()
			return
		}
	}
}
