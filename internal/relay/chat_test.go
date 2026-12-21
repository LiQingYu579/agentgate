package relay

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestChatProjection(t *testing.T) {
	var turns []chatTurn
	err := json.Unmarshal([]byte(`[{"id":"new","items":[{"type":"reasoning","text":"private"},{"type":"agentMessage","id":"a","text":"answer"}]},
 {"id":"old","items":[{"type":"userMessage","id":"u","content":[{"type":"text","text":"AgentGate 主做任务 1\n\n任务要求\nhello\n\n完成代码改动、自测 --proof SECRET"},{"type":"image","text":"private"}]},{"type":"commandExecution","text":"private"}]}]`), &turns)
	if err != nil {
		t.Fatal(err)
	}
	var full, preview ChatPage
	full.collect(turns, false)
	preview.collect(turns, true)
	if len(full.Messages) != 2 || full.Messages[0].Text != "hello" || full.Messages[1].Text != "answer" || full.Reply != "new/a" || full.Last != "new" || len(preview.Messages) != 0 || preview.Reply != full.Reply {
		t.Fatalf("unexpected chat: %+v %+v", full, preview)
	}
	if strings.Contains(chatText("echo --proof SECRET"), "SECRET") || !utf8.ValidString(chatText("x"+strings.Repeat("字", 9000))) {
		t.Fatal("unsafe chat text")
	}
}
