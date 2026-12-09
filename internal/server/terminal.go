package server

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"

	"github.com/LiQingYu579/agentgate/internal/attention"
	"github.com/LiQingYu579/agentgate/internal/sshx"
	"github.com/LiQingYu579/agentgate/internal/store"
	"github.com/LiQingYu579/agentgate/internal/term"
)

// 终端 WebSocket 协议（第二阶段）。
//
// 浏览器连接时在 URL 里带上：session（tmux 会话名）、cols/rows、viewer（窗口 id），
// 以及上次连接时收到的 sid 和 offset（第一次打开没有）。
//
// 网关 → 浏览器：
//
//	{"t":"hello","sid":"...","offset":N,"reset":true}  接下来的输出从偏移 N 开始；reset 表示先清屏
//	二进制帧：前 8 字节是这段输出的绝对偏移（大端），后面是原始终端输出
//	{"t":"live"}                     补发结束，之后都是实时输出
//	{"t":"size","cols":..,"rows":..,"own":true}  当前终端尺寸，以及是否由这个窗口说了算
//	{"t":"state","state":"exited|lost|closed","code":0,"reason":"..."}  会话结束
//	{"t":"pong","ts":...}  {"t":"error","message":"..."}
//
// 浏览器 → 网关：
//
//	二进制帧：键盘输入
//	{"t":"resize","cols":..,"rows":..,"take":true}  {"t":"ping","ts":...}
type ctlMsg struct {
	T       string `json:"t"`
	SID     string `json:"sid,omitempty"`
	Offset  uint64 `json:"offset"`
	Reset   bool   `json:"reset,omitempty"`
	Cols    int    `json:"cols,omitempty"`
	Rows    int    `json:"rows,omitempty"`
	Own     bool   `json:"own,omitempty"`
	Take    bool   `json:"take,omitempty"`
	TS      int64  `json:"ts,omitempty"`
	State   string `json:"state,omitempty"`
	Code    int    `json:"code"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

const (
	maxCols, maxRows = 500, 200
	frameMax         = 256 << 10 // 补发时每帧最多 256 KiB
)

var viewerRe = regexp.MustCompile(`^[A-Za-z0-9]{1,40}$`)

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
	viewer := q.Get("viewer")
	if !viewerRe.MatchString(viewer) {
		viewer = randomToken(12)
	}
	sid := q.Get("sid")
	offset, err := strconv.ParseUint(q.Get("offset"), 10, 64)
	hasOffset := err == nil && sid != ""

	// Accept 默认检查 Origin 必须和 Host 一致，防止别的网站借你的 Cookie 连上终端。
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(1 << 20)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	fail := func(msg string) {
		sendCtl(ctx, c, ctlMsg{T: "error", Message: msg})
		c.Close(websocket.StatusNormalClosure, "")
	}
	var identity string
	var taskID int64
	role := q.Get("role")
	if q.Has("task") || q.Has("role") {
		taskID, err = strconv.ParseInt(q.Get("task"), 10, 64)
		if err != nil || taskID <= 0 {
			fail("任务链接无效")
			return
		}
		task, err := s.store.GetTask(ctx, u.ID, taskID)
		if err != nil || task.HostID == nil || *task.HostID != h.ID {
			fail("找不到任务对应的会话")
			return
		}
		var bound store.TaskSession
		switch role {
		case "lead":
			bound = task.Lead
		case "reviewer":
			bound = task.Reviewer
		}
		if bound.Name != name || !validTaskSession(bound) {
			fail("找不到任务对应的会话")
			return
		}
		identity = bound.Identity
	}

	opened, err := s.terms.Open(ctx, term.OpenRequest{
		Owner: u.ID, HostID: h.ID, Name: name, Identity: identity, Cols: cols, Rows: rows,
		TaskID: taskID, Role: role,
		Viewer: viewer, SID: sid, Offset: offset, HasOffset: hasOffset,
		Start: func(ctx context.Context, cols, rows int) (*term.Remote, error) {
			return s.startRemote(ctx, u, h, name, identity, cols, rows)
		},
		Observe: func(ctx context.Context, publish func([]attention.Item)) {
			stored, err := s.store.GetHost(ctx, u.ID, h.ID)
			if err != nil {
				return
			}
			client, err := s.connectHost(ctx, u, stored)
			if err != nil {
				return
			}
			defer client.Close()
			if identity == "" {
				sshx.WatchAttention(ctx, client, name, publish)
			} else {
				sshx.WatchExistingAttention(ctx, client, name, identity, publish)
			}
		},
		NotifyWaiting: func(item term.WaitingItem) { s.enqueuePush(u.ID, item) },
	})
	if err != nil {
		switch {
		case errors.Is(err, term.ErrShuttingDown):
			// 网关正在重启：不是致命错误，让浏览器稍后重连
			sendCtl(ctx, c, ctlMsg{T: "state", State: term.StateClosed, Reason: err.Error()})
			c.Close(websocket.StatusTryAgainLater, "")
		case errors.Is(err, term.ErrTooMany), errors.Is(err, term.ErrTooManyViewers), errors.Is(err, errTaskSessionGone):
			fail(err.Error())
		default:
			_, msg := describeConnErr(err)
			fail(msg)
		}
		return
	}
	sess, sub := opened.Session, opened.Sub
	defer sess.Detach(sub)
	s.log.Printf("用户 %q 打开终端：主机 %q，tmux 会话 %q（%s）", u.Username, h.Name, name, map[bool]string{true: "整屏", false: "续传"}[opened.Reset])

	// 1. 告诉浏览器从哪开始、要不要清屏；2. 补发缺的输出；3. 宣布进入实时模式。
	if !sendCtl(ctx, c, ctlMsg{T: "hello", SID: sess.ID, Offset: opened.Start, Reset: opened.Reset}) {
		return
	}
	at, backlog := opened.Start, opened.Backlog
	for len(backlog) > 0 {
		n := min(len(backlog), frameMax)
		if writeChunk(ctx, c, at, backlog[:n]) != nil {
			return
		}
		at += uint64(n)
		backlog = backlog[n:]
	}
	if !sendCtl(ctx, c, ctlMsg{T: "live"}) {
		return
	}

	// 输出方向：会话 → 浏览器。
	go func() {
		defer cancel()
		for {
			select {
			case ch := <-sub.C:
				if writeChunk(ctx, c, ch.Offset, ch.Data) != nil {
					return
				}
			case n := <-sub.Size:
				sendCtl(ctx, c, ctlMsg{T: "size", Cols: n.Cols, Rows: n.Rows, Own: n.Own})
			case ev := <-sub.Events:
				drainAndEnd(ctx, c, sub, &ev)
				return
			case <-sub.Done():
				drainAndEnd(ctx, c, sub, nil)
				return
			case <-ctx.Done():
				return
			}
		}
	}()

	// 输入方向：浏览器 → 会话。这个循环结束就表示浏览器断开了，defer 会退订；
	// 会话本身和 SSH 连接留在网关里，等浏览器回来。
	for {
		typ, data, err := c.Read(ctx)
		if err != nil {
			return
		}
		switch typ {
		case websocket.MessageBinary:
			if err := sess.Write(ctx, data); err != nil {
				if errors.Is(err, term.ErrInputBusy) {
					fail("主机 10 秒没有读取输入，连接已断开，请重试")
				}
				return
			}
		case websocket.MessageText:
			var m ctlMsg
			if json.Unmarshal(data, &m) != nil {
				continue
			}
			switch m.T {
			case "resize":
				sess.Resize(sub, m.Cols, m.Rows, m.Take)
			case "ping":
				sendCtl(ctx, c, ctlMsg{T: "pong", TS: m.TS})
			}
		}
	}
}

// drainAndEnd：订阅结束时，先把已经排队的输出发完，再告诉浏览器为什么结束。
// ev 为 nil 且没有排队的结束事件，说明是网关主动断开了这个窗口（它太慢），
// 浏览器会按偏移量重连，补上缺的部分。
func drainAndEnd(ctx context.Context, c *websocket.Conn, sub *term.Sub, ev *term.Event) {
	for {
		select {
		case ch := <-sub.C:
			if writeChunk(ctx, c, ch.Offset, ch.Data) != nil {
				return
			}
			continue
		default:
		}
		break
	}
	if ev == nil {
		select {
		case e := <-sub.Events:
			ev = &e
		default:
		}
	}
	if ev != nil {
		sendCtl(ctx, c, ctlMsg{T: "state", State: ev.State, Code: ev.Code, Reason: ev.Reason})
		c.Close(websocket.StatusNormalClosure, "")
		return
	}
	c.Close(websocket.StatusTryAgainLater, "too slow")
}

// writeChunk 发送一段输出。浏览器卡住不收时最多等 10 秒，避免这个 goroutine 永远挂着。
func writeChunk(ctx context.Context, c *websocket.Conn, offset uint64, data []byte) error {
	buf := make([]byte, 8+len(data))
	binary.BigEndian.PutUint64(buf, offset)
	copy(buf[8:], data)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return c.Write(ctx, websocket.MessageBinary, buf)
}

func sendCtl(ctx context.Context, c *websocket.Conn, m ctlMsg) bool {
	b, _ := json.Marshal(m)
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return c.Write(ctx, websocket.MessageText, b) == nil
}

// startRemote 连接主机、申请伪终端、在里面 attach tmux。会话的 SSH 连接由网关长期持有，
// 所以这里不使用请求的 ctx 控制连接寿命，只用它控制"连接建立"这一步。
func (s *Server) startRemote(ctx context.Context, u *store.User, h *store.Host, name, identity string, cols, rows int) (*term.Remote, error) {
	client, err := s.connectHost(ctx, u, h)
	if err != nil {
		return nil, err
	}
	command := sshx.AttachCommand(name)
	if identity != "" {
		sessions, err := sshx.ListSessions(ctx, client)
		if err != nil || !hasTaskSession(sessions, store.TaskSession{Name: name, Identity: identity}) {
			client.Close()
			return nil, errTaskSessionGone
		}
		command = sshx.ExistingSessionCommand(name, identity, false)
	}
	sess, err := client.NewSession()
	if err != nil {
		client.Close()
		return nil, err
	}
	fail := func(e error) (*term.Remote, error) {
		sess.Close()
		client.Close()
		return nil, e
	}
	modes := ssh.TerminalModes{ssh.ECHO: 1, ssh.TTY_OP_ISPEED: 115200, ssh.TTY_OP_OSPEED: 115200}
	_ = sess.Setenv("COLORTERM", "truecolor") // 很多服务器不允许设置环境变量，失败无所谓
	if err := sess.RequestPty("xterm-256color", rows, cols, modes); err != nil {
		return fail(errors.New("主机无法分配终端（PTY）"))
	}
	stdin, err1 := sess.StdinPipe()
	stdout, err2 := sess.StdoutPipe()
	stderr, err3 := sess.StderrPipe()
	if err := errors.Join(err1, err2, err3); err != nil {
		return fail(err)
	}
	if err := sess.Start(command); err != nil {
		return fail(err)
	}
	return &term.Remote{
		Stdin:  stdin,
		Stdout: stdout,
		Stderr: stderr,
		Resize: func(c, r int) error { return sess.WindowChange(r, c) },
		Wait: func() (int, bool) {
			err := sess.Wait()
			var ee *ssh.ExitError
			switch {
			case err == nil:
				return 0, true
			case errors.As(err, &ee):
				return ee.ExitStatus(), true
			}
			return -1, false // 连接断了，没有拿到退出码
		},
		Close: func() {
			sess.Close()
			client.Close()
		},
	}, nil
}
