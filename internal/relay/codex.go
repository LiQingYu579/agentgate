// Package relay sends a handoff through the app server of a local Codex TUI.
package relay

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/LiQingYu579/agentgate/internal/sshx"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type Local struct {
	TmuxSocket string
}

type Target struct {
	Thread string
	socket string
	pinned bool
}

var threadID = regexp.MustCompile(`^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)
var daemonPath = regexp.MustCompile(`^[a-f0-9]{64}$`)
var errShell = errors.New("主做终端已回到命令行，请先接回 Codex")
var errSelect = errors.New("请在主做窗格内用 codex resume 加完整对话 ID 接回原对话")

// Resolve requires one pane in the original tmux session and a foreground
// Codex explicitly resumed with a UUID or attached to its verified private
// server. A name, title, or last-used thread is insufficient.
func (r Local) Resolve(ctx context.Context, name, identity string) (Target, error) {
	return r.resolve(ctx, name, identity, "")
}

// ResolveChat accepts only the original dispatch ID from the gateway database.
func (r Local) ResolveChat(ctx context.Context, name, identity, thread string) (Target, error) {
	if !managedName.MatchString(name) || !threadID.MatchString(thread) {
		return Target{}, errSelect
	}
	return r.resolve(ctx, name, identity, thread)
}

// ResolveBound verifies the original dispatched conversation even while it is
// working. A managed daemon can load extra threads during a tool call.
func (r Local) ResolveBound(ctx context.Context, name, identity, thread string) (Target, error) {
	if thread == "" {
		return r.Resolve(ctx, name, identity)
	}
	t, err := r.ResolveChat(ctx, name, identity, thread)
	if errors.Is(err, errSelect) {
		// An explicitly resumed CLI must still name the exact original thread.
		t, err = r.Resolve(ctx, name, identity)
	}
	if err != nil {
		return Target{}, err
	}
	return verifyBound(ctx, t, thread)
}

func verifyBound(ctx context.Context, t Target, thread string) (Target, error) {
	if !threadID.MatchString(thread) || t.Thread != thread || t.socket == "" {
		return Target{}, errSelect
	}
	c, err := dial(ctx, t.socket)
	if err != nil {
		return Target{}, errSelect
	}
	defer c.conn.CloseNow()
	if !c.matches(t) {
		return Target{}, errSelect
	}
	return t, nil
}

func (r Local) resolve(ctx context.Context, name, identity, pinned string) (Target, error) {
	if !sshx.ValidSessionName(name) || !sshx.ValidSessionIdentity(identity) {
		return Target{}, errors.New("原 tmux 会话不可用")
	}
	out, err := exec.CommandContext(ctx, "tmux", "-S", r.TmuxSocket, "list-panes", "-s",
		"-t", strings.Split(identity, ":")[2]+":",
		"-F", "#{session_name}|#{pid}:#{start_time}:#{session_id}:#{session_created}|#{pane_pid}").Output()
	fields := strings.Split(strings.TrimSpace(string(out)), "|")
	if err != nil || len(fields) != 3 || fields[0] != name || fields[1] != identity {
		return Target{}, errors.New("原 tmux 会话不可用，须有一个主做窗格")
	}
	panePID, err := strconv.Atoi(fields[2])
	if err != nil || panePID <= 0 {
		return Target{}, errors.New("主做窗格不可用")
	}
	pid := foreground(panePID)
	proc := "/proc/" + strconv.Itoa(pid)
	exe, err := os.Readlink(proc + "/exe")
	if pid == panePID && err == nil {
		switch filepath.Base(exe) {
		case "bash", "zsh", "sh", "dash":
			return Target{}, errShell
		}
	}
	if pid <= 0 || err != nil || filepath.Base(exe) != "codex" {
		return Target{}, errors.New("无法确认前台程序，请检查主做终端")
	}
	args, err := os.ReadFile(proc + "/cmdline")
	if err != nil {
		return Target{}, errors.New("无法核对主做 Codex 进程")
	}
	argv := strings.Split(string(args), "\x00")
	thread := resumedThread(argv)
	links, _ := exec.CommandContext(ctx, "ss", "-xanpH").Output()
	socket := connectedDaemon(string(links), pid, os.Getuid())
	if thread == "" || pinned != "" {
		return managedTarget(ctx, name, argv, socket, pinned)
	}
	return Target{Thread: thread, socket: socket}, nil
}

func foreground(pid int) int {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	i := strings.LastIndex(string(raw), ") ")
	if err != nil || i < 0 {
		return 0
	}
	fields := strings.Fields(string(raw[i+2:]))
	if len(fields) < 6 {
		return 0
	}
	id, _ := strconv.Atoi(fields[5])
	return id
}

func resumedThread(args []string) string {
	// Accept the explicit CLI form documented for handoff. Other arguments may
	// be config values or prompt text and cannot identify the current thread.
	if len(args) >= 3 && args[1] == "resume" && threadID.MatchString(args[2]) {
		return args[2]
	}
	return ""
}

func connectedDaemon(out string, pid, uid int) string {
	rows := strings.Split(out, "\n")
	peers := make(map[string]string)
	for _, row := range rows {
		f := strings.Fields(row)
		if len(f) >= 9 && f[0] == "u_str" && f[1] == "ESTAB" &&
			strings.Contains(row, "pid="+strconv.Itoa(pid)+",") {
			peers[f[7]] = f[5]
		}
	}
	socket := ""
	for _, row := range rows {
		f := strings.Fields(row)
		if len(f) < 9 || f[0] != "u_str" || f[1] != "ESTAB" || peers[f[5]] != f[7] ||
			!strings.Contains(row, `"codex",pid=`) {
			continue
		}
		dir := filepath.Dir(f[4])
		managed := filepath.Join("/tmp", "codex-daemon-"+strconv.Itoa(uid))
		if (dir != managed || !daemonPath.MatchString(filepath.Base(f[4]))) &&
			f[4] != filepath.Join(os.Getenv("HOME"), ".codex", "app-server-control", "app-server-control.sock") {
			continue
		}
		if socket != "" && f[4] != socket {
			return ""
		}
		socket = f[4]
	}
	return socket
}

type client struct {
	ctx  context.Context
	conn *websocket.Conn
	next int
}

// probe only reads thread metadata. The caller owns the connection on success.
func probe(ctx context.Context, target Target) (*client, string, string) {
	if target.socket == "" {
		return nil, "offline", "等待主做接入 Codex 后台"
	}
	st, err := os.Lstat(target.socket)
	if err != nil || st.Mode()&os.ModeSocket == 0 {
		return nil, "offline", "等待主做的 Codex 后台连接"
	}
	c, err := dial(ctx, target.socket)
	if err != nil {
		return nil, "offline", "等待主做的 Codex 后台连接"
	}
	if !c.matches(target) {
		c.conn.CloseNow()
		return nil, "unavailable", "等待后台只接入已绑定的主做对话"
	}
	var data struct {
		Thread struct {
			ID     string                `json:"id"`
			Status struct{ Type string } `json:"status"`
		} `json:"thread"`
	}
	err = c.call("thread/read", map[string]any{"threadId": target.Thread, "includeTurns": false}, &data)
	if err != nil || data.Thread.ID != target.Thread {
		c.conn.CloseNow()
		return nil, "unavailable", "暂时无法核对主做对话"
	}
	if data.Thread.Status.Type != "idle" {
		c.conn.CloseNow()
		if data.Thread.Status.Type == "active" {
			return nil, "busy", "等待原 Codex 对话空闲"
		}
		return nil, "unavailable", "主做对话尚未就绪，请检查终端"
	}
	return c, "ready", "主做已就绪"
}

// Deliver probes the connected daemon before claiming a send. Once turn/start
// is attempted, losing the receipt is ambiguous and must never retry silently.
func (r Local) Deliver(ctx context.Context, target Target, message, workdir string, claim func() bool) (state, detail, turn string) {
	c, _, detail := probe(ctx, target)
	if c == nil {
		return "pending", detail, ""
	}
	defer c.conn.CloseNow()
	if !claim() {
		return "", "", ""
	}
	var receipt struct {
		Turn struct{ ID string } `json:"turn"`
	}
	params := map[string]any{
		"threadId": target.Thread,
		"input":    []map[string]any{{"type": "text", "text": message, "text_elements": []string{}}},
	}
	if workdir != "" {
		params["cwd"] = workdir
	}
	err := c.call("turn/start", params, &receipt)
	var rejected rpcError
	if errors.As(err, &rejected) {
		return "failed", "Codex 拒绝接收，请核对主做终端", ""
	}
	if err != nil || receipt.Turn.ID == "" {
		return "unknown", "连接中断，请核对原对话", ""
	}
	return "sent", "", receipt.Turn.ID
}

// FindReceipt only reads the bound conversation. An absent marker is not
// evidence of rejection (the daemon may have truncated the history).
func (r Local) FindReceipt(ctx context.Context, target Target, marker string) (string, error) {
	missing := errors.New("暂未查到回执，请打开主做终端核对原对话")
	if marker == "" || target.socket == "" {
		return "", missing
	}
	c, err := dial(ctx, target.socket)
	if err != nil {
		return "", missing
	}
	defer c.conn.CloseNow()
	var data struct {
		Thread struct {
			ID    string
			Turns []struct {
				ID    string
				Items []struct {
					Type    string
					Content json.RawMessage
				}
			}
		}
	}
	err = c.call("thread/read", map[string]any{"threadId": target.Thread, "includeTurns": true}, &data)
	if err != nil || data.Thread.ID != target.Thread {
		return "", missing
	}
	for _, turn := range data.Thread.Turns {
		for _, item := range turn.Items {
			if item.Type != "userMessage" || turn.ID == "" {
				continue
			}
			var blocks []struct{ Type, Text string }
			if json.Unmarshal(item.Content, &blocks) != nil {
				continue
			}
			for _, block := range blocks {
				if block.Type == "text" && strings.HasPrefix(block.Text, marker+"\n") {
					return turn.ID, nil
				}
			}
		}
	}
	return "", missing
}

func dial(ctx context.Context, socket string) (*client, error) {
	var dialer net.Dialer
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", socket)
		},
	}
	httpClient := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	conn, _, err := websocket.Dial(ctx, "ws://localhost/", &websocket.DialOptions{HTTPClient: httpClient})
	if err != nil {
		transport.CloseIdleConnections()
		return nil, err
	}
	conn.SetReadLimit(4 << 20)
	c := &client{ctx: ctx, conn: conn}
	if err := c.call("initialize", map[string]any{
		"clientInfo": map[string]string{"name": "agentgate", "version": "0.3.0"},
	}, nil); err != nil {
		conn.CloseNow()
		return nil, err
	}
	if err := wsjson.Write(ctx, conn, map[string]string{"method": "initialized"}); err != nil {
		conn.CloseNow()
		return nil, err
	}
	return c, nil
}

type rpcError struct{}

func (rpcError) Error() string { return "Codex refused the request" }

func (c *client) call(method string, params any, dst any) error {
	c.next++
	if err := wsjson.Write(c.ctx, c.conn, map[string]any{
		"id": c.next, "method": method, "params": params,
	}); err != nil {
		return err
	}
	for {
		_, data, err := c.conn.Read(c.ctx)
		if err != nil {
			return err
		}
		var reply struct {
			ID     json.RawMessage
			Result json.RawMessage
			Error  json.RawMessage
		}
		if json.Unmarshal(data, &reply) != nil || string(reply.ID) != strconv.Itoa(c.next) {
			continue
		}
		if len(reply.Error) != 0 && string(reply.Error) != "null" {
			return rpcError{}
		}
		if len(reply.Result) == 0 {
			return io.ErrUnexpectedEOF
		}
		if dst != nil {
			return json.Unmarshal(reply.Result, dst)
		}
		return nil
	}
}
