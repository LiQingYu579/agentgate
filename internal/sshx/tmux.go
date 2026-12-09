package sshx

import (
	"bufio"
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/crypto/ssh"
)

// ErrNoTmux 表示目标主机上没装 tmux。
var ErrNoTmux = errors.New("目标主机没有安装 tmux")

// tmux 会话名只允许字母、数字、下划线和短横线。
// 名字会被拼进远端命令，限制字符集 + 单引号转义，双重保证不会被注入命令。
var sessionNameRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
var sessionIdentityRe = regexp.MustCompile(`^[0-9]{1,16}:[0-9]{1,16}:\$[0-9]{1,16}:[0-9]{1,16}$`)

func ValidSessionName(s string) bool     { return sessionNameRe.MatchString(s) }
func ValidSessionIdentity(s string) bool { return sessionIdentityRe.MatchString(s) }

// QuoteShell 用 POSIX shell 的单引号把 s 包起来。单引号里一切字符都是字面量，
// 唯一要处理的是单引号本身：' 变成 '\”（结束引号、转义的引号、重新开始引号）。
func QuoteShell(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// 非交互的 SSH 命令拿不到 .bashrc 里的 PATH，补上常见的安装位置。
const pathPrefix = `PATH="$HOME/.local/bin:$HOME/bin:/usr/local/bin:$PATH"; `

// AttachCommand 返回在远端执行的命令：接入名为 name 的 tmux 会话，不存在就新建。
// 关键是 tmux 的 -A 参数（attach-or-create）。脚本本身是固定文本，
// 唯一的变量 name 作为位置参数 $1 传入，并且经过校验和转义。
func AttachCommand(name string) string {
	script := pathPrefix +
		`if command -v tmux >/dev/null 2>&1; then exec tmux -u new-session -A -s "$1"; ` +
		`else printf '\r\n[agentgate] 这台主机没有安装 tmux，改用普通 shell（断线后不会保留）。\r\n'; exec "${SHELL:-/bin/sh}" -l; fi`
	return "sh -c " + QuoteShell(script) + " agentgate " + QuoteShell(name)
}

const sessionIdentityFormat = "#{pid}:#{start_time}:#{session_id}:#{session_created}"

// ExistingSessionCommand checks the identity inside tmux's command queue before
// attaching. A missing session or a new session with the same name is never opened.
func ExistingSessionCommand(name, identity string, observe bool) string {
	if !ValidSessionName(name) || !ValidSessionIdentity(identity) {
		return "exit 1"
	}
	target := strings.Split(identity, ":")[2]
	match := "#{==:#{session_name}:" + sessionIdentityFormat + "," + name + ":" + identity + "}"
	mode, attach := "-u", "attach-session -t "
	if observe {
		mode, attach = "-C", "attach-session -f read-only,ignore-size -t "
	}
	return pathPrefix + "exec tmux " + mode + " if-shell -F -t " + QuoteShell(target+":") +
		" " + QuoteShell(match) + " " + QuoteShell(attach+"'"+target+"'")
}

const listScript = pathPrefix +
	`command -v tmux >/dev/null 2>&1 || exit 127; ` +
	// 没有 tmux 服务器在跑时 list-sessions 会报错，那等于"没有会话"，不算失败。
	// tmux rewrites literal tabs in format arguments. Split the fixed tail so a
	// pipe in an unsupported session name is still displayed as part of its name.
	"tmux list-sessions -F '#{session_name}|#{session_windows}|#{session_attached}|#{session_created}|" + sessionIdentityFormat + "' 2>/dev/null || true"

type TmuxSession struct {
	Name     string `json:"name"`
	Windows  int    `json:"windows"`
	Attached int    `json:"attached"` // 有几个客户端正接着它
	Created  int64  `json:"created"`  // unix 秒
	Valid    bool   `json:"valid"`    // 名字是否符合规则（不符合的不能从网页接入）
	Identity string `json:"identity,omitempty"`
}

// ListSessions 列出目标主机上的 tmux 会话。
func ListSessions(ctx context.Context, client *ssh.Client) ([]TmuxSession, error) {
	sess, err := client.NewSession()
	if err != nil {
		return nil, err
	}
	defer sess.Close()

	type result struct {
		out []byte
		err error
	}
	done := make(chan result, 1)
	go func() {
		out, err := sess.Output("sh -c " + QuoteShell(listScript))
		done <- result{out, err}
	}()
	var r result
	select {
	case r = <-done:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if r.err != nil {
		var ee *ssh.ExitError
		if errors.As(r.err, &ee) && ee.ExitStatus() == 127 {
			return nil, ErrNoTmux
		}
		return nil, r.err
	}
	return parseSessions(string(r.out)), nil
}

func parseSessions(out string) []TmuxSession {
	list := []TmuxSession{}
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		f := strings.Split(sc.Text(), "|")
		if len(f) < 5 {
			continue
		}
		name := strings.Join(f[:len(f)-4], "|")
		tail := f[len(f)-4:]
		w, err := strconv.Atoi(tail[0])
		if name == "" || err != nil {
			continue
		}
		a, _ := strconv.Atoi(tail[1])
		c, _ := strconv.ParseInt(tail[2], 10, 64)
		session := TmuxSession{Name: name, Windows: w, Attached: a, Created: c, Valid: ValidSessionName(name)}
		if session.Valid && ValidSessionIdentity(tail[3]) {
			session.Identity = tail[3]
		}
		list = append(list, session)
	}
	return list
}
