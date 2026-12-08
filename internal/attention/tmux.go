// Package attention extracts Codex's structured terminal status from tmux control mode.
package attention

import (
	"bytes"
	"sort"
	"strconv"
	"strings"
	"time"
)

// InventoryCommand is a read-only query on the already attached control client.
const InventoryCommand = "list-panes -s -F 'AGP|#{pane_id}|#{pane_current_command}|#{pane_dead}|#{window_index}|#{pane_index}'\n"

const oscPrefix = "\x1b]7501;"
const maxStatusBytes = 512

type Item struct {
	Pane   string    `json:"pane"`
	Window int       `json:"window"`
	Index  int       `json:"index"`
	Kind   string    `json:"kind"`
	Since  time.Time `json:"since"`
}

type paneInfo struct {
	window, index int
	codex         bool
}

type paneStatus struct {
	partial []byte
	blocked map[string]Item
}

// Tracker belongs to a single tmux control client. It never retains screen text.
type Tracker struct {
	metadata  map[string]paneInfo
	inventory map[string]paneInfo
	panes     map[string]*paneStatus
}

func NewTracker() *Tracker {
	return &Tracker{metadata: map[string]paneInfo{}, panes: map[string]*paneStatus{}}
}

// Feed consumes a control-mode line. A true result means the current snapshot should be published.
func (t *Tracker) Feed(line string, now time.Time) bool {
	switch {
	case strings.HasPrefix(line, "AGP|"):
		fields := strings.Split(line, "|")
		if len(fields) != 6 || !validPane(fields[1]) {
			return false
		}
		window, e1 := strconv.Atoi(fields[4])
		index, e2 := strconv.Atoi(fields[5])
		if e1 != nil || e2 != nil || window < 0 || index < 0 {
			return false
		}
		if t.inventory == nil {
			t.inventory = map[string]paneInfo{}
		}
		t.inventory[fields[1]] = paneInfo{window: window, index: index, codex: fields[2] == "codex" && fields[3] == "0"}
	case strings.HasPrefix(line, "%end ") && t.inventory != nil:
		t.metadata, t.inventory = t.inventory, nil
		for pane := range t.panes {
			if !t.metadata[pane].codex {
				delete(t.panes, pane)
			}
		}
		return true
	case strings.HasPrefix(line, "%error "):
		t.inventory = nil
	default:
		pane, output := paneOutput(line)
		if pane == "" {
			return false
		}
		state := t.panes[pane]
		if (state == nil || len(state.partial) == 0) && !strings.Contains(output, `\033`) {
			return false
		}
		if state == nil {
			state = &paneStatus{blocked: map[string]Item{}}
			t.panes[pane] = state
		}
		return state.feed(pane, decodeOutput(output), now)
	}
	return false
}

func (t *Tracker) Items() []Item {
	var items []Item
	for pane, state := range t.panes {
		meta := t.metadata[pane]
		if !meta.codex {
			continue
		}
		var oldest Item
		for _, item := range state.blocked {
			if oldest.Since.IsZero() || item.Since.Before(oldest.Since) ||
				(item.Since.Equal(oldest.Since) && item.Kind < oldest.Kind) {
				oldest = item
			}
		}
		if !oldest.Since.IsZero() {
			oldest.Window, oldest.Index = meta.window, meta.index
			items = append(items, oldest)
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Since.Equal(items[j].Since) {
			return items[i].Pane < items[j].Pane
		}
		return items[i].Since.Before(items[j].Since)
	})
	return items
}

func paneOutput(line string) (string, string) {
	kind, rest, _ := strings.Cut(line, " ")
	if kind != "%output" && kind != "%extended-output" {
		return "", ""
	}
	pane, data, found := strings.Cut(rest, " ")
	if !found || !validPane(pane) {
		return "", ""
	}
	if kind == "%extended-output" {
		_, data, found = strings.Cut(data, ": ")
		if !found {
			return "", ""
		}
	}
	return pane, data
}

func validPane(pane string) bool {
	if len(pane) < 2 || len(pane) > 12 || pane[0] != '%' {
		return false
	}
	_, err := strconv.ParseUint(pane[1:], 10, 32)
	return err == nil
}

func decodeOutput(text string) []byte {
	decoded := make([]byte, 0, len(text))
	for i := 0; i < len(text); i++ {
		if text[i] == '\\' && i+3 < len(text) {
			if n, err := strconv.ParseUint(text[i+1:i+4], 8, 8); err == nil {
				decoded = append(decoded, byte(n))
				i += 3
				continue
			}
		}
		decoded = append(decoded, text[i])
	}
	return decoded
}

func (p *paneStatus) feed(pane string, chunk []byte, now time.Time) (changed bool) {
	data := append(p.partial, chunk...)
	p.partial = nil
	prefix := []byte(oscPrefix)
	for len(data) > 0 {
		start := bytes.Index(data, prefix)
		if start < 0 {
			for n := min(len(data), len(prefix)-1); n > 0; n-- {
				if bytes.HasSuffix(data, prefix[:n]) {
					p.partial = bytes.Clone(data[len(data)-n:])
					break
				}
			}
			break
		}
		payload := data[start+len(prefix):]
		end := bytes.IndexAny(payload, "\x07\x1b")
		if end < 0 || (payload[end] == '\x1b' && end+1 == len(payload)) {
			if len(payload) <= maxStatusBytes {
				p.partial = bytes.Clone(data[start:])
			}
			break
		}
		switch {
		case payload[end] == '\x07':
			data = payload[end+1:]
		case payload[end+1] == '\\':
			data = payload[end+2:]
		default:
			// An interrupted OSC may be followed by a new one.
			data = payload[end:]
			continue
		}
		if end <= maxStatusBytes && p.record(pane, string(payload[:end]), now) {
			changed = true
		}
	}
	return changed
}

func (p *paneStatus) record(pane, payload string, now time.Time) bool {
	var state, app, kind, id string
	for field := range strings.SplitSeq(payload, ":") {
		key, value, _ := strings.Cut(field, "=")
		switch key {
		case "state":
			state = value
		case "app":
			app = value
		case "kind":
			kind = value
		case "id":
			id = value
		}
	}
	if id != "" && id != "startup/trust" && id != "startup/hooks" && id != "startup/update" {
		return false
	}
	if app != "codex" && !(state == "clear" && app == "") {
		return false
	}
	old, exists := p.blocked[id]
	switch state {
	case "blocked":
		if kind != "permission" && kind != "question" && kind != "auth" {
			return false
		}
		if exists && old.Kind == kind {
			return false
		}
		p.blocked[id] = Item{Pane: pane, Kind: kind, Since: now}
		return true
	case "working", "idle", "done", "error", "clear":
		delete(p.blocked, id)
		return exists
	}
	return false
}
