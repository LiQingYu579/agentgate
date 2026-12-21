package relay

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"
)

type ChatMessage struct {
	ID   string `json:"id"`
	Role string `json:"role"`
	Text string `json:"text"`
}
type ChatPage struct {
	Thread   string        `json:"thread"`
	Status   string        `json:"status"`
	Last     string        `json:"last"`
	Reply    string        `json:"reply"`
	Cursor   string        `json:"cursor,omitempty"`
	Messages []ChatMessage `json:"messages"`
}
type chatTurn struct {
	ID    string
	Items []struct {
		ID, Type, Text string
		Content        []struct{ Type, Text string }
	}
}

// Only forward visible conversation text. Strip signed handoff commands.
func chatText(s string) string {
	if strings.HasPrefix(s, "AgentGate 主做任务 ") {
		if _, note, ok := strings.Cut(s, "\n\n任务要求\n"); ok {
			s, _, _ = strings.Cut(note, "\n\n完成代码改动、自测")
		}
	} else if strings.HasPrefix(s, "[AgentGate feedback ") || strings.HasPrefix(s, "AgentGate 评审发回修改。") {
		if _, note, ok := strings.Cut(s, "\n\n评审意见\n"); ok {
			note, _, _ = strings.Cut(note, "\n\n如果本轮确实修改")
			s = "评审意见\n" + note
		}
	}
	if strings.Contains(s, "--proof") || strings.Contains(s, "[AgentGate feedback ") {
		return "含交付凭据的内容已隐藏，请在原终端查看。"
	}
	if len(s) > 24000 {
		n := 24000
		for !utf8.RuneStart(s[n]) {
			n--
		}
		s = s[:n] + "\n… 长消息已截断，请在终端查看全文。"
	}
	return strings.TrimSpace(s)
}

func (p *ChatPage) collect(turns []chatTurn, preview bool) {
	p.Messages = []ChatMessage{}
	if len(turns) > 0 {
		p.Last = turns[0].ID
	}
	for i := len(turns) - 1; i >= 0; i-- {
		turn := turns[i]
		for _, item := range turn.Items {
			m := ChatMessage{ID: turn.ID + "/" + item.ID}
			switch item.Type {
			case "userMessage":
				if preview {
					continue
				}
				var lines []string
				for _, block := range item.Content {
					if block.Type == "text" {
						lines = append(lines, block.Text)
					}
				}
				m.Role = "user"
				m.Text = chatText(strings.Join(lines, "\n"))
			case "agentMessage":
				m.Role = "assistant"
				m.Text = chatText(item.Text)
				if m.Text != "" {
					p.Reply = m.ID
				}
			default:
				continue
			}
			if !preview && m.Text != "" {
				p.Messages = append(p.Messages, m)
			}
		}
	}
}

func (r Local) Chat(ctx context.Context, target Target, cursor string, preview bool) (ChatPage, error) {
	var p ChatPage
	stale := errors.New("无法核对原对话，请打开主做终端检查")
	if target.socket == "" || !threadID.MatchString(target.Thread) {
		return p, stale
	}
	c, err := dial(ctx, target.socket)
	if err != nil {
		return p, stale
	}
	defer c.conn.CloseNow()
	if !c.matches(target) {
		return p, stale
	}
	var meta struct {
		Thread struct {
			ID     string
			Status struct{ Type string }
		}
	}
	if c.call("thread/read", map[string]any{"threadId": target.Thread, "includeTurns": false}, &meta) != nil || meta.Thread.ID != target.Thread {
		return p, stale
	}
	p.Thread = target.Thread
	p.Status = meta.Thread.Status.Type
	limit := 10
	if preview {
		limit = 2
	}
	params := map[string]any{"threadId": p.Thread, "limit": limit, "sortDirection": "desc", "itemsView": "summary"}
	if cursor != "" {
		params["cursor"] = cursor
	}
	var page struct {
		Data       []chatTurn
		NextCursor string
	}
	if err = c.call("thread/turns/list", params, &page); err != nil {
		return p, errors.New("暂时读取不到对话记录，请稍后重试或打开原终端")
	}
	p.Cursor = page.NextCursor
	p.collect(page.Data, preview)
	return p, nil
}
