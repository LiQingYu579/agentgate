package review

import "testing"

func TestReviewCommandsUsesCompletedToolEvents(t *testing.T) {
	data := []byte(`{"type":"item.started","item":{"type":"command_execution","command":"node --test old.mjs","exit_code":null}}
{"type":"item.completed","item":{"type":"agent_message","text":"I ran an invented test"}}
{"type":"item.completed","item":{"type":"command_execution","command":"node --test old.mjs","exit_code":1,"aggregated_output":"not persisted"}}
{"type":"item.completed","item":{"type":"command_execution","command":"node --test fixed.mjs","exit_code":0}}
`)
	commands := reviewCommands(data)
	if len(commands) != 2 || commands[0].Command != "node --test old.mjs" || commands[0].ExitCode != 1 ||
		commands[1].Command != "node --test fixed.mjs" || commands[1].ExitCode != 0 {
		t.Fatalf("unexpected command evidence: %v", commands)
	}
}
