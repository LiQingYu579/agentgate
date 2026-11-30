package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"

	"github.com/LiQingYu579/agentgate/internal/sshx"
	"github.com/LiQingYu579/agentgate/internal/store"
)

// 终端 WebSocket 协议（第一阶段，尽量简单）：
//
//	二进制帧：原始字节。浏览器 → 网关是键盘输入，网关 → 浏览器是终端输出。
//	文本帧：JSON 控制消息，字段 t 表示类型。
//	  浏览器 → 网关：{"t":"resize","cols":120,"rows":40}  {"t":"ping","ts":...}
//	  网关 → 浏览器：{"t":"ready"}  {"t":"pong","ts":...}
//	                 {"t":"exit","code":0}  {"t":"error","message":"..."}
//
// 持久性靠目标主机上的 tmux：浏览器断开时网关关掉这条 SSH 连接，但 tmux 会话
// 和里面的 Claude Code 继续在主机上跑；浏览器重连时用 tmux new-session -A 接回去。
type ctlMsg struct {
	T       string `json:"t"`
	Cols    int    `json:"cols,omitempty"`
	Rows    int    `json:"rows,omitempty"`
	TS      int64  `json:"ts,omitempty"`
	Code    *int   `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

const (
	maxCols, maxRows = 500, 200
	readChunk        = 32 << 10
)

func clampSize(v, lo, hi, def int) int {
	if v == 0 {
		return def
	}
	return min(max(v, lo), hi)
}

func (s *Server) handleTerminal(w http.ResponseWriter, r *http.Request, u *store.User) {
	h, ok := s.hostFromPath(w, r, u)
	if !ok {
		return
	}
	q := r.URL.Query()
	name := q.Get("session")
	if !sshx.ValidSessionName(name) {
		writeErr(w, http.StatusBadRequest, "会话名只能包含字母、数字、_ 和 -，最长 64 个字符")
		return
	}
	cols, _ := strconv.Atoi(q.Get("cols"))
	rows, _ := strconv.Atoi(q.Get("rows"))
	cols, rows = clampSize(cols, 20, maxCols, 80), clampSize(rows, 5, maxRows, 24)

	// Accept 默认会检查 Origin 头必须和 Host 一致：别的网站的页面
	// 不能借用户的 Cookie 偷偷连上终端（跨站 WebSocket 劫持）。
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return // Accept 已经写好了错误响应
	}
	defer c.CloseNow()
	c.SetReadLimit(1 << 20)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	fail := func(msg string) {
		sendCtl(ctx, c, ctlMsg{T: "error", Message: msg})
		c.Close(websocket.StatusNormalClosure, "")
	}

	client, err := s.connectHost(ctx, u, h)
	if err != nil {
		_, msg := describeConnErr(err)
		fail(msg)
		return
	}
	defer client.Close()

	sess, err := client.NewSession()
	if err != nil {
		fail("主机拒绝打开新会话")
		return
	}
	defer sess.Close()

	modes := ssh.TerminalModes{ssh.ECHO: 1, ssh.TTY_OP_ISPEED: 115200, ssh.TTY_OP_OSPEED: 115200}
	_ = sess.Setenv("COLORTERM", "truecolor") // 很多服务器不允许设置环境变量，失败无所谓
	if err := sess.RequestPty("xterm-256color", rows, cols, modes); err != nil {
		fail("主机无法分配终端（PTY）")
		return
	}
	stdin, err1 := sess.StdinPipe()
	stdout, err2 := sess.StdoutPipe()
	stderr, err3 := sess.StderrPipe()
	if err := errors.Join(err1, err2, err3); err != nil {
		fail("无法建立终端管道")
		return
	}
	if err := sess.Start(sshx.AttachCommand(name)); err != nil {
		fail("无法在主机上启动 tmux")
		return
	}
	s.log.Printf("用户 %q 打开终端：主机 %q，tmux 会话 %q", u.Username, h.Name, name)
	sendCtl(ctx, c, ctlMsg{T: "ready"})

	// 输出方向：SSH → 浏览器。stdout 和 stderr 各一个 goroutine。
	var pumps sync.WaitGroup
	pump := func(rd io.Reader) {
		defer pumps.Done()
		buf := make([]byte, readChunk)
		for {
			n, err := rd.Read(buf)
			if n > 0 {
				// 浏览器太慢写不进去时，Write 会阻塞，这里也就不再读 SSH，
				// SSH 的流量控制会让远端程序慢下来：这就是"反压"。
				if werr := c.Write(ctx, websocket.MessageBinary, buf[:n]); werr != nil {
					cancel()
					return
				}
			}
			if err != nil {
				return
			}
		}
	}
	pumps.Add(2)
	go pump(stdout)
	go pump(stderr)

	// 远端程序结束（tmux 被 detach 或退出）：把剩余输出发完，告诉浏览器，然后关闭。
	go func() {
		err := sess.Wait()
		pumps.Wait()
		code := 0
		var ee *ssh.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitStatus()
		} else if err != nil {
			code = -1
		}
		sendCtl(ctx, c, ctlMsg{T: "exit", Code: &code})
		c.Close(websocket.StatusNormalClosure, "")
		cancel()
	}()

	// 输入方向：浏览器 → SSH。这个循环结束，就意味着浏览器断开了，
	// 函数返回时的 defer 会依次关掉 SSH 会话和连接；tmux 在主机上继续运行。
	for {
		typ, data, err := c.Read(ctx)
		if err != nil {
			return
		}
		switch typ {
		case websocket.MessageBinary:
			if _, err := stdin.Write(data); err != nil {
				return
			}
		case websocket.MessageText:
			var m ctlMsg
			if json.Unmarshal(data, &m) != nil {
				continue
			}
			switch m.T {
			case "resize":
				if m.Cols >= 2 && m.Rows >= 1 && m.Cols <= maxCols && m.Rows <= maxRows {
					_ = sess.WindowChange(m.Rows, m.Cols)
				}
			case "ping":
				sendCtl(ctx, c, ctlMsg{T: "pong", TS: m.TS})
			}
		}
	}
}

func sendCtl(ctx context.Context, c *websocket.Conn, m ctlMsg) {
	b, _ := json.Marshal(m)
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_ = c.Write(ctx, websocket.MessageText, b)
}
