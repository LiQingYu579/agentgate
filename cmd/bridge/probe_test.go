package main

import (
	"strings"
	"testing"
)

func TestClaudeEvents(t *testing.T) {
	input := `{"type":"system","event":"init"}
{"type":"stream_event","event":{"delta":{"text":"hello"}}}
{"type":"result","result":"hello"}`
	var text strings.Builder
	err := decodeClaude(strings.NewReader(input), func(delta string) { text.WriteString(delta) })
	if err != nil || text.String() != "hello" {
		t.Fatal(text.String(), err)
	}
}
