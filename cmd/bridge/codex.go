package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type params map[string]any

type rpc struct {
	cmd *exec.Cmd
	in  io.WriteCloser
	out *json.Decoder
	id  int
}
type packet struct {
	ID     int
	Error  json.RawMessage
	Result json.RawMessage
	Method string
	Params struct {
		Turn  turn
		Delta string
	}
}

func (c *rpc) close() {
	c.in.Close()
	c.cmd.Process.Kill()
	c.cmd.Wait()
}
func connect(ctx context.Context, home string, credentials ...account) (*rpc, error) {
	cmd := exec.CommandContext(ctx, "codex", "app-server")
	cmd.Env = append(os.Environ(), "CODEX_HOME="+home)
	if len(credentials) > 0 {
		if err := credentials[0].apply(cmd); err != nil {
			return nil, err
		}
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	c := &rpc{cmd: cmd, in: in, out: json.NewDecoder(out)}
	if err = c.call("initialize", params{"clientInfo": params{"name": "agentgate", "version": "1"}}, nil); err != nil {
		c.close()
		return nil, err
	}
	return c, nil
}
func (c *rpc) call(method string, p params, result any) error {
	c.id++
	if err := json.NewEncoder(c.in).Encode(params{"id": c.id, "method": method, "params": p}); err != nil {
		return err
	}
	for {
		var msg packet
		if err := c.out.Decode(&msg); err != nil {
			return err
		}
		if msg.ID != c.id || msg.Method != "" {
			continue
		}
		if msg.Error != nil {
			return errors.New("Codex request failed")
		}
		if result == nil {
			return nil
		}
		return json.Unmarshal(msg.Result, result)
	}
}

type thread struct {
	ID, Name, Preview, Cwd string
	UpdatedAt              int64
	Turns                  []turn
}
type turn struct {
	ID, Status string
	Items      []struct {
		Type, Text string
		Content    []struct{ Type, Text string }
	}
}

func (t thread) summary() params {
	name := strings.TrimSpace(t.Name)
	if name == "" {
		name = string([]rune(t.Preview)[:min(80, len([]rune(t.Preview)))])
	}
	return params{"id": t.ID, "title": name, "project": filepath.Base(t.Cwd), "updated": t.UpdatedAt}
}
func (c *rpc) models() ([]string, error) {
	var list struct{ Data []struct{ Model string } }
	if err := c.call("model/list", params{}, &list); err != nil {
		return nil, err
	}
	names := []string{}
	for _, m := range list.Data {
		names = append(names, m.Model)
	}
	return names, nil
}
func (c *rpc) ask(t *entry, q prompt, emit func(string)) error {
	var resumed struct{ Thread thread }

	settings := params{"cwd": t.Cwd, "sandbox": "read-only", "approvalPolicy": "never"}
	if q.main.ID != "" {
		settings["modelProvider"] = "agentgate"
		settings["model"] = q.Model
	}
	method := "thread/start"
	if t.ID != "" {
		method = "thread/resume"
		settings["threadId"] = t.ID
	}
	if err := c.call(method, settings, &resumed); err != nil {
		return err
	}
	turns := resumed.Thread.Turns
	if t.ID != "" && (len(turns) == 0 || turns[len(turns)-1].ID != q.Revision || turns[len(turns)-1].Status != "completed") {
		return errors.New("changed")
	}
	t.ID = resumed.Thread.ID
	input := []params{{"type": "text", "text": q.Text}}
	if q.Image != "" {
		input = append(input, params{"type": "image", "url": q.Image})
	}
	args := params{"threadId": t.ID, "input": input, "sandboxPolicy": params{"type": "readOnly", "networkAccess": false}, "approvalPolicy": "never"}
	if q.Write {
		args["sandboxPolicy"] = params{"type": "workspaceWrite", "writableRoots": []string{t.Cwd}, "networkAccess": false, "excludeTmpdirEnvVar": true, "excludeSlashTmp": true}
	}
	if q.Model != "" {
		args["model"] = q.Model
	}
	if q.Effort != "" {
		args["effort"] = q.Effort
	}
	var started struct{ Turn turn }
	if err := c.call("turn/start", args, &started); err != nil {
		return err
	}
	for {
		var msg packet
		if err := c.out.Decode(&msg); err != nil {
			return err
		}
		if msg.Method == "item/agentMessage/delta" {
			emit(msg.Params.Delta)
		}
		if msg.Method == "turn/completed" && msg.Params.Turn.ID == started.Turn.ID {
			if msg.Params.Turn.Status != "completed" {
				return errors.New("turn failed")
			}
			// Allow the rollout writer to flush before releasing the process.
			time.Sleep(250 * time.Millisecond)
			return nil
		}
	}
}
