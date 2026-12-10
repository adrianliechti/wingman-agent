package claude

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/acp/internal/acptest"
)

// Runs as an actual CLI subprocess, with stdin/stdout JSONL pipes.
func TestClaudeDeliveryHelper(t *testing.T) {
	if os.Getenv("CLAUDE_DELIVERY_HELPER") == "" {
		return
	}
	enc := json.NewEncoder(os.Stdout)
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var input cliInput
		if json.Unmarshal(scanner.Bytes(), &input) != nil || input.Type != "user" || len(input.Message.Content) == 0 {
			continue
		}
		switch input.Message.Content[0].Text {
		case "stream":
			_ = enc.Encode(map[string]any{"type": "stream_event", "event": map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "text_delta", "text": "LOST_OUTPUT"}}})
		case "assistant":
			_ = enc.Encode(map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "LOST_OUTPUT"}}}})
		case "rate limit":
			_ = enc.Encode(map[string]any{"type": "rate_limit_event", "status": "LOST_OUTPUT"})
		case "usage":
			_ = enc.Encode(map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "model": "claude-test", "usage": map[string]any{"input_tokens": 3, "output_tokens": 1}, "content": []any{map[string]any{"type": "text", "text": "answer"}}}})
		case "tool result", "tool progress":
			_ = enc.Encode(map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "tool_use", "id": "tool-1", "name": "Bash", "input": map[string]any{"command": "pwd"}}}}})
			if input.Message.Content[0].Text == "tool result" {
				_ = enc.Encode(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": "tool-1", "content": "LOST_OUTPUT"}}}})
			} else {
				_ = enc.Encode(map[string]any{"type": "tool_progress", "tool_use_id": "tool-1", "elapsed_time_seconds": 2})
			}
		default:
			_ = enc.Encode(map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "recovered"}}}})
		}
		_ = enc.Encode(map[string]any{"type": "result", "subtype": "success", "user_message_uuid": input.UUID, "usage": map[string]any{"output_tokens": 1}, "modelUsage": map[string]any{"claude-test": map[string]any{"contextWindow": 200000}}})
	}
	os.Exit(0)
}

// failingDeliveryWriter fails the first write that carries the update under
// test and passes every other one on.
type failingDeliveryWriter struct {
	io.Writer
	lost   func(frame []byte) bool
	s      *session
	mu     sync.Mutex
	failed *claudeProc
}

func (w *failingDeliveryWriter) Write(b []byte) (int, error) {
	w.mu.Lock()
	lost := w.failed == nil && w.s != nil && w.lost(b)
	w.mu.Unlock()
	if lost {
		w.s.mu.Lock()
		proc := w.s.proc
		w.s.mu.Unlock()
		w.mu.Lock()
		w.failed = proc
		w.mu.Unlock()
		return 0, errors.New("injected ACP write failure")
	}
	return w.Writer.Write(b)
}

func TestClaudeDeliveryFailureE2E(t *testing.T) {
	for _, kind := range []string{"stream", "assistant", "tool result", "tool progress", "rate limit", "usage"} {
		t.Run(kind, func(t *testing.T) {
			script, dir, env := acptest.CommandHelper(t, "TestClaudeDeliveryHelper", "CLAUDE_DELIVERY_HELPER")
			env = append(env, "GORACE=atexit_sleep_ms=0")
			a := New(Options{Path: script, Env: env, Stderr: io.Discard})
			t.Cleanup(func() { _ = a.Close() })
			// Model discovery is unrelated to delivery and would start a second CLI.
			a.modelsLoaded = true
			serverIO, clientIO := net.Pipe()
			t.Cleanup(func() { _ = serverIO.Close(); _ = clientIO.Close() })
			writer := &failingDeliveryWriter{Writer: serverIO}
			switch kind {
			case "tool progress":
				// Progress shows a client nothing but the call it belongs to,
				// so it is told from the call's start by coming second.
				calls := 0
				writer.lost = func(frame []byte) bool {
					if bytes.Contains(frame, []byte(`"toolCallId":"tool-1"`)) {
						calls++
					}
					return calls == 2
				}
			case "usage":
				writer.lost = func(frame []byte) bool { return bytes.Contains(frame, []byte("usage_update")) }
			default:
				writer.lost = func(frame []byte) bool { return bytes.Contains(frame, []byte("LOST_OUTPUT")) }
			}
			acp.NewAgentConnection(a, writer, serverIO)
			client := &testClient{}
			conn := acp.NewClientSideConnection(client, clientIO, clientIO)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if _, err := conn.Initialize(ctx, acp.InitializeRequest{Info: liveClientInfo}); err != nil {
				t.Fatal(err)
			}
			ns, err := conn.NewSession(ctx, acp.NewSessionRequest{Cwd: dir})
			if err != nil {
				t.Fatal(err)
			}
			s := a.lookup(ns.SessionId)
			writer.mu.Lock()
			writer.s = s
			writer.mu.Unlock()
			// Call the adapter's handler to see its own result: the error has to
			// name the failed write. The connection still writes real ACP
			// notifications over net.Pipe.
			resp, err := a.Prompt(ctx, acp.PromptRequest{SessionId: ns.SessionId, Prompt: []acp.ContentBlock{acp.TextBlock(kind)}})
			if err == nil || !strings.Contains(err.Error(), "injected ACP write failure") || resp.StopReason == acp.StopReasonEndTurn {
				t.Fatalf("failed delivery reported success: %+v, %v", resp, err)
			}
			writer.mu.Lock()
			failed := writer.failed
			writer.mu.Unlock()
			if failed == nil || failed.cmd.ProcessState == nil || !failed.cmd.ProcessState.Exited() {
				t.Fatal("failed CLI process was not reaped")
			}
			s.mu.Lock()
			retired := s.proc == nil
			s.mu.Unlock()
			if !retired {
				t.Fatal("session retained the failed process")
			}

			// Send another prompt through both ends of the connection. The
			// session must spawn a new process and deliver the answer once.
			result, err := conn.Prompt(ctx, acp.PromptRequest{SessionId: ns.SessionId, Prompt: []acp.ContentBlock{acp.TextBlock("recover")}}, nil)
			client.mu.Lock()
			text := client.text.String()
			client.mu.Unlock()
			if err != nil || result.StopReason != acp.StopReasonEndTurn || !strings.HasSuffix(text, "recovered") || strings.Count(text, "recovered") != 1 {
				t.Fatalf("next prompt: %+v error=%v text=%q", result, err, text)
			}
		})
	}
}
