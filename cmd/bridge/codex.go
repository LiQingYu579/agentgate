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
	Params struct{ Turn turn }
}

func (c *rpc) close() {
	c.in.Close()
	c.cmd.Process.Kill()
	c.cmd.Wait()
}
func connect(ctx context.Context, home string) (*rpc, error) {
	cmd := exec.CommandContext(ctx, "codex", "app-server")
	cmd.Env = append(os.Environ(), "CODEX_HOME="+home)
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
func (t thread) view() params {
	v := t.summary()
	messages := []params{}
	for _, turn := range t.Turns {
		for _, i := range turn.Items {
			switch i.Type {
			case "userMessage":
				for _, part := range i.Content {
					if part.Type == "text" {
						messages = append(messages, params{"user": true, "text": part.Text})
					}
				}
			case "agentMessage":
				messages = append(messages, params{"text": i.Text})
			}
		}
	}
	v["messages"] = messages
	if n := len(t.Turns); n > 0 && t.Turns[n-1].Status == "completed" {
		v["revision"] = t.Turns[n-1].ID
	}
	return v
}
func (c *rpc) read(id string) (thread, error) {
	var r struct{ Thread thread }
	err := c.call("thread/read", params{"threadId": id, "includeTurns": true}, &r)
	return r.Thread, err
}
func (c *rpc) ask(t thread, text string) error {
	var resumed struct{ Thread thread }
	if err := c.call("thread/resume", params{"threadId": t.ID, "cwd": t.Cwd, "sandbox": "read-only", "approvalPolicy": "never"}, &resumed); err != nil {
		return err
	}
	if resumed.Thread.view()["revision"] != t.view()["revision"] {
		return errors.New("changed")
	}
	var started struct{ Turn turn }
	if err := c.call("turn/start", params{"threadId": t.ID, "input": []params{{"type": "text", "text": text}}, "sandboxPolicy": params{"type": "readOnly", "networkAccess": false}, "approvalPolicy": "never"}, &started); err != nil {
		return err
	}
	for {
		var msg packet
		if err := c.out.Decode(&msg); err != nil {
			return err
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
