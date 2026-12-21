package review

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"regexp"
)

type Model struct {
	Name    string   `json:"model"`
	Default bool     `json:"isDefault"`
	Effort  string   `json:"defaultReasoningEffort"`
	Efforts []string `json:"efforts"`
}

var optionName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_./:-]{0,127}$`)

// Query the installed CLI without starting a conversation or sending a prompt.
func (r *Runner) Models(ctx context.Context) ([]Model, error) {
	cmd := exec.CommandContext(ctx, r.Codex, "app-server", "--listen", "stdio://")
	cmd.Dir = r.Repo
	cmd.Env = reviewEnvironment()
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
	defer func() { in.Close(); out.Close(); cmd.Process.Kill(); cmd.Wait() }()
	return readModels(json.NewEncoder(in), json.NewDecoder(io.LimitReader(out, 4<<20)))
}

func readModels(enc *json.Encoder, dec *json.Decoder) ([]Model, error) {
	var models []Model
	id := 0
	call := func(method string, params any, dst any) error {
		id++
		if err := enc.Encode(map[string]any{"id": id, "method": method, "params": params}); err != nil {
			return err
		}
		for {
			var msg struct {
				ID     int
				Result json.RawMessage
			}
			if err := dec.Decode(&msg); err != nil {
				return err
			}
			if msg.ID != id {
				continue
			}
			if len(msg.Result) == 0 {
				return errors.New("Codex RPC failed")
			}
			if dst == nil {
				return nil
			}
			return json.Unmarshal(msg.Result, dst)
		}
	}
	if err := call("initialize", map[string]any{"clientInfo": map[string]string{"name": "agentgate", "version": "0.12.0"}}, nil); err != nil {
		return nil, err
	}
	if err := enc.Encode(map[string]string{"method": "initialized"}); err != nil {
		return nil, err
	}
	params := map[string]any{"limit": 100}
	for page := 0; page < 10; page++ {
		var result struct {
			Data []struct {
				Model
				Hidden                    bool
				SupportedReasoningEfforts []struct{ ReasoningEffort string }
			}
			NextCursor string
		}
		if err := call("model/list", params, &result); err != nil {
			return nil, err
		}
		for _, m := range result.Data {
			if m.Hidden || !optionName.MatchString(m.Name) {
				continue
			}
			m.Efforts = nil
			for _, e := range m.SupportedReasoningEfforts {
				if optionName.MatchString(e.ReasoningEffort) {
					m.Efforts = append(m.Efforts, e.ReasoningEffort)
				}
			}
			if len(m.Efforts) > 0 {
				models = append(models, m.Model)
			}
		}
		if result.NextCursor == "" {
			break
		}
		params["cursor"] = result.NextCursor
	}
	if len(models) == 0 {
		return nil, errors.New("no model options")
	}
	return models, nil
}
