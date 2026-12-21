//go:build linux

package relay

import (
	"context"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestDeliverDistinguishesAcceptedRejectedAndMissingReceipt(t *testing.T) {
	for _, scenario := range []struct{ response, want string }{
		{"accepted", "sent"}, {"rejected", "failed"}, {"disconnect", "unknown"},
	} {
		t.Run(scenario.response, func(t *testing.T) {
			dir, err := os.MkdirTemp("", "ag-rpc-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.RemoveAll(dir) })
			path := filepath.Join(dir, "app.sock")
			listener, err := net.Listen("unix", path)
			if err != nil {
				t.Fatal(err)
			}
			const thread = "test-thread"
			var starts atomic.Int32
			var multiple atomic.Bool
			server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer conn.CloseNow()
				ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
				defer cancel()
				for {
					var msg struct {
						ID     *int   `json:"id"`
						Method string `json:"method"`
					}
					if wsjson.Read(ctx, conn, &msg) != nil {
						return
					}
					if msg.ID == nil {
						continue
					}
					reply := map[string]any{"id": *msg.ID}
					switch msg.Method {
					case "initialize":
						reply["result"] = map[string]any{}
					case "thread/loaded/list":
						reply["result"] = map[string]any{"data": []string{thread}}
						if multiple.Load() {
							reply["result"] = map[string]any{"data": []string{thread, "11111111-1111-1111-1111-111111111111"}}
						}
					case "thread/read":
						reply["result"] = map[string]any{"thread": map[string]any{
							"id": thread, "status": map[string]string{"type": "idle"},
							"turns": []any{map[string]any{
								"id": "other-turn", "items": []any{
									map[string]any{"type": "toolResult", "content": "unrelated"},
									map[string]any{"type": "agentMessage", "content": []any{map[string]string{"type": "text", "text": "marker\nreview"}}},
								},
							}, map[string]any{
								"id": "current-turn", "items": []any{map[string]any{
									"type": "userMessage", "content": []any{map[string]string{"type": "text", "text": "marker\nreview"}},
								}},
							}},
						}}
					case "turn/start":
						starts.Add(1)
						if scenario.response == "disconnect" {
							return
						}
						if scenario.response == "rejected" {
							reply["error"] = map[string]any{"code": -32602, "message": "rejected"}
						} else {
							reply["result"] = map[string]any{"turn": map[string]string{"id": "current-turn"}}
						}
					default:
						return
					}
					if wsjson.Write(ctx, conn, reply) != nil {
						return
					}
				}
			})}
			go server.Serve(listener)
			t.Cleanup(func() { server.Close() })
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			claims := 0
			c, state, _ := probe(ctx, Target{Thread: thread, socket: path})
			if c == nil || state != "ready" {
				t.Fatalf("probe failed: %s", state)
			}
			c.conn.CloseNow()
			multiple.Store(true)
			other, err := dial(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			bound := Target{Thread: "11111111-1111-1111-1111-111111111111", socket: path, pinned: true}
			if other.onlyThread() != "" || !other.matches(bound) {
				t.Fatal("ambiguous daemon must resolve only the pinned thread")
			}
			if got, err := verifyBound(ctx, bound, bound.Thread); err != nil || got != bound {
				t.Fatal("bound handoff lost its original thread", err)
			}
			if _, err := verifyBound(ctx, bound, "22222222-2222-2222-2222-222222222222"); err == nil {
				t.Fatal("accepted another dispatch")
			}
			bound.Thread = "22222222-2222-2222-2222-222222222222"
			if _, err := verifyBound(ctx, bound, bound.Thread); err == nil {
				t.Fatal("accepted unloaded dispatch")
			}
			if other.matches(bound) {
				t.Fatal("matched absent thread")
			}
			other.conn.CloseNow()
			multiple.Store(false)
			if c, state, _ := probe(ctx, Target{Thread: "different", socket: path}); c != nil || state != "unavailable" || starts.Load() != 0 {
				t.Fatal("probe accepted the wrong thread or started a turn")
			}
			got, _, turn := (Local{}).Deliver(ctx, Target{Thread: thread, socket: path}, "review", "/repo", func() bool {
				claims++
				return true
			})
			if got != scenario.want || (got == "sent") != (turn == "current-turn") || claims != 1 || starts.Load() != 1 {
				t.Fatalf("state=%s turn=%q claims=%d starts=%d", got, turn, claims, starts.Load())
			}
			if got == "unknown" {
				target := Target{Thread: thread, socket: path}
				if _, err := (Local{}).FindReceipt(ctx, target, "mark"); err == nil {
					t.Fatal("partial delivery marker matched")
				}
				found, err := (Local{}).FindReceipt(ctx, target, "marker")
				if err != nil || found != "current-turn" || starts.Load() != 1 {
					t.Fatalf("receipt readback: turn=%q err=%v starts=%d", found, err, starts.Load())
				}
			}
		})
	}
}

func TestLeadRecoveryOnlyForOriginalSingleShell(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	r := Local{TmuxSocket: filepath.Join(t.TempDir(), "qa.sock")}
	tmux := func(args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(ctx, "tmux", append([]string{"-S", r.TmuxSocket, "-f", "/dev/null"}, args...)...).Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	tmux("new-session", "-d", "-s", "lead", "/bin/bash", "--noprofile", "--norc", "-i")
	defer exec.Command("tmux", "-S", r.TmuxSocket, "kill-server").Run()
	identity := tmux("display-message", "-p", "-t", "lead", "#{pid}:#{start_time}:#{session_id}:#{session_created}")
	const id = "00000000-0000-0000-0000-000000000001"
	var got LeadStatus
	for i := 0; i < 50; i++ {
		got = r.Inspect(ctx, "lead", identity, 7, 5, id)
		if got.State == "shell" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got.State != "shell" || !strings.HasSuffix(got.Command, " "+id) || got.SourceTask != 5 {
		t.Fatalf("unexpected suggestion: %+v", got)
	}
	if r.Inspect(ctx, "lead", identity, 7, 7, id+"\n").Command != "" {
		t.Fatal("unsafe command")
	}
	if r.Inspect(ctx, "lead", identity+"0", 7, 7, id).Command != "" {
		t.Fatal("wrong session")
	}
	tmux("split-window", "-d", "-t", "lead")
	if r.Inspect(ctx, "lead", identity, 7, 7, id).Command != "" {
		t.Fatal("ambiguous pane")
	}
}
