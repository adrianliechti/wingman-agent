package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/acpjson"
	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

// scriptedAgent answers app-server requests with handle and records every
// request method in order.
func scriptedAgent(t *testing.T, handle func(s *contractAppServer, req rpcMessage)) (*Agent, func() []string) {
	t.Helper()
	appIO, backendIO := net.Pipe()
	t.Cleanup(func() {
		_ = appIO.Close()
		_ = backendIO.Close()
	})
	rpc := newRPCClient(appIO, appIO)
	agent := newAgent(newCodexClient(rpc), "default", "")
	rpc.start()
	server := &contractAppServer{conn: backendIO}
	var mu sync.Mutex
	var methods []string
	go func() {
		scanner := bufio.NewScanner(backendIO)
		for scanner.Scan() {
			var req rpcMessage
			if json.Unmarshal(scanner.Bytes(), &req) != nil || len(req.ID) == 0 {
				continue
			}
			mu.Lock()
			methods = append(methods, req.Method)
			mu.Unlock()
			handle(server, req)
		}
	}()
	return agent, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), methods...)
	}
}

func TestUnsubscribeWaitsForMatchingThreadClosed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, _ := scriptedAgent(t, func(s *contractAppServer, req rpcMessage) {
			s.respond(req, map[string]string{"status": "unsubscribed"})
			s.notify("thread/closed", map[string]string{"threadId": "other"})
			time.Sleep(100 * time.Millisecond)
			s.notify("thread/closed", map[string]string{"threadId": "source"})
		})
		start := time.Now()
		if err := a.codex.threadUnsubscribe(t.Context(), threadUnsubscribeParams{ThreadID: "source"}); err != nil {
			t.Fatal(err)
		}
		if elapsed := time.Since(start); elapsed != 100*time.Millisecond {
			t.Fatalf("unsubscribe waited %v", elapsed)
		}
	})
}

func TestSpeedIsAppliedAndExplicitlyClearedOnTurnStart(t *testing.T) {
	tiers := make(chan string, 3)
	a, _ := scriptedAgent(t, func(s *contractAppServer, req rpcMessage) {
		if req.Method != "turn/start" {
			s.respond(req, map[string]any{})
			return
		}
		var params map[string]json.RawMessage
		if err := json.Unmarshal(req.Params, &params); err != nil {
			t.Error(err)
		}
		tiers <- string(params["serviceTier"])
		s.respond(req, turnStartResponse{Turn: turn{ID: "turn", Status: "inProgress"}})
		s.notify("turn/completed", map[string]any{"threadId": "s", "turn": map[string]any{"id": "turn", "status": "completed"}})
	})
	a.models = modelsFromCodex([]codexModel{{ID: "m", AdditionalSpeedTiers: []string{"fast"}}})
	a.sessions["s"] = newSession("s", "m", "", nil)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for _, tc := range []struct{ choice, want string }{{"", ""}, {"fast", `"fast"`}, {"off", "null"}} {
		if tc.choice != "" {
			_, err := a.SetSessionConfigOption(ctx, acp.SetSessionConfigOptionRequest{ValueId: &acp.SetSessionConfigOptionValueId{
				ConfigId: speedConfigID, SessionId: "s", Value: acp.SessionConfigValueId(tc.choice),
			}})
			if err != nil {
				t.Fatal(err)
			}
		}
		result, err := a.Prompt(ctx, acp.PromptRequest{SessionId: "s", Prompt: []acp.ContentBlock{acp.TextBlock("test")}})
		if err != nil || result.StopReason != acp.StopReasonEndTurn {
			t.Fatalf("prompt: %+v, %v", result, err)
		}
		if got := <-tiers; got != tc.want {
			t.Fatalf("speed %q set serviceTier to %q, want %q", tc.choice, got, tc.want)
		}
	}
}

func TestCancelRetriesInterruptUntilTurnIsInterruptible(t *testing.T) {
	for _, tt := range []struct {
		name       string
		failures   int
		message    string
		wantCalls  int32
		interrupts bool
	}{
		{"registers after retries", 2, "no active turn to interrupt", 3, true},
		{"gives up after bounded retries", 100, "no active turn to interrupt", 6, false},
		{"other errors are final", 100, "thread not loaded: thread-1", 1, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var calls atomic.Int32
				agent, _ := scriptedAgent(t, func(s *contractAppServer, req rpcMessage) {
					switch req.Method {
					case "turn/start":
						s.respond(req, turnStartResponse{Turn: turn{ID: "t1", Status: "inProgress"}})
					case "turn/interrupt":
						if int(calls.Add(1)) <= tt.failures {
							s.respondError(req, -32600, tt.message)
							return
						}
						s.respond(req, map[string]any{})
						s.notify("turn/completed", map[string]any{"threadId": "thread-1", "turn": map[string]any{"id": "t1", "status": "interrupted"}})
					}
				})
				agent.sessions["thread-1"] = newSession("thread-1", "default", "", nil)
				done := make(chan acp.TurnResult, 1)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				go func() {
					resp, err := agent.Prompt(ctx, acp.PromptRequest{SessionId: "thread-1", Prompt: []acp.ContentBlock{acp.TextBlock("hi")}})
					if err != nil {
						t.Errorf("prompt: %v", err)
					}
					done <- resp
				}()
				synctest.Wait()
				cancel()
				if resp := <-done; resp.StopReason != acp.StopReasonCancelled {
					t.Fatalf("stop = %q", resp.StopReason)
				}
				if got := calls.Load(); got != tt.wantCalls {
					t.Fatalf("turn/interrupt calls = %d, want %d", got, tt.wantCalls)
				}
			})
		})
	}
}

func TestPromptUsageExcludesInterruptCleanupFromNextPrompt(t *testing.T) {
	for _, updateAfterReply := range []bool{false, true} {
		t.Run(fmt.Sprintf("update after interrupt reply=%t", updateAfterReply), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				first := tokenBreakdown{TotalTokens: 150, InputTokens: 120, OutputTokens: 30}
				second := tokenBreakdown{TotalTokens: 200, InputTokens: 170, OutputTokens: 30}
				starts := 0
				notifyUsage := func(s *contractAppServer, turnID string, total, last tokenBreakdown) {
					s.notify("thread/tokenUsage/updated", map[string]any{
						"threadId": "thread-1", "turnId": turnID,
						"tokenUsage": map[string]any{"total": total, "last": last},
					})
				}
				agent, _ := scriptedAgent(t, func(s *contractAppServer, req rpcMessage) {
					switch req.Method {
					case "turn/start":
						starts++
						id := fmt.Sprintf("t%d", starts)
						s.respond(req, turnStartResponse{Turn: turn{ID: id, Status: "inProgress"}})
						if starts == 2 {
							s.notify("item/started", map[string]any{"threadId": "thread-1", "turnId": id, "item": map[string]any{"id": "a2", "type": "agentMessage"}})
							notifyUsage(s, id, first.combine(second, add), second)
							s.notify("turn/completed", map[string]any{"threadId": "thread-1", "turn": map[string]any{"id": id, "status": "completed"}})
						}
					case "turn/interrupt":
						if updateAfterReply {
							s.respond(req, map[string]any{})
						}
						notifyUsage(s, "t1", first, first)
						s.notify("turn/completed", map[string]any{"threadId": "thread-1", "turn": map[string]any{"id": "t1", "status": "interrupted"}})
						if !updateAfterReply {
							s.respond(req, map[string]any{})
						}
					}
				})
				agent.sessions["thread-1"] = newSession("thread-1", "default", "", nil)
				agent.codex.setThreadTokenTotal("thread-1", tokenBreakdown{})
				prompt := acp.PromptRequest{SessionId: "thread-1", Prompt: []acp.ContentBlock{acp.TextBlock("hello")}}
				done := make(chan acp.TurnResult, 1)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				go func() {
					r, err := agent.Prompt(ctx, prompt)
					if err != nil {
						t.Errorf("prompt: %v", err)
					}
					done <- r
				}()
				synctest.Wait()
				cancel()
				if r := <-done; r.StopReason != acp.StopReasonCancelled {
					t.Fatalf("stop reason = %q, want cancelled", r.StopReason)
				}
				synctest.Wait()
				r, err := agent.Prompt(context.Background(), prompt)
				if err != nil {
					t.Fatal(err)
				}
				if r.Usage == nil || r.Usage.TotalTokens != 200 || r.Usage.InputTokens != 170 || r.Usage.OutputTokens != 30 {
					t.Fatalf("second prompt usage = %+v, want only the 200-token second request", r.Usage)
				}
			})
		})
	}
}

func TestPromptUsageUsesRestoredHistoryQueuedDuringStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		history := tokenBreakdown{TotalTokens: 1000, InputTokens: 900, OutputTokens: 100}
		compact := tokenBreakdown{TotalTokens: 300, InputTokens: 250, OutputTokens: 50}
		request := tokenBreakdown{TotalTokens: 200, InputTokens: 170, OutputTokens: 30}
		agent, _ := scriptedAgent(t, func(s *contractAppServer, req rpcMessage) {
			if req.Method != "turn/start" {
				return
			}
			usage := func(turnID string, total, last tokenBreakdown) {
				s.notify("thread/tokenUsage/updated", map[string]any{"threadId": "thread-1", "turnId": turnID, "tokenUsage": map[string]any{"total": total, "last": last}})
			}
			// thread/resume can answer before its restored usage notification
			// arrives. It belongs to the old turn, but supplies the baseline.
			usage("old-turn", history, history)
			s.respond(req, turnStartResponse{Turn: turn{ID: "current", Status: "inProgress"}})
			compaction := map[string]any{"threadId": "thread-1", "turnId": "current", "item": map[string]any{"id": "compact", "type": "contextCompaction"}}
			s.notify("item/started", compaction)
			usage("current", history, history)
			usage("current", history.combine(compact, add), compact)
			s.notify("item/completed", compaction)
			s.notify("item/started", map[string]any{"threadId": "thread-1", "turnId": "current", "item": map[string]any{"id": "answer", "type": "agentMessage"}})
			usage("current", history.combine(compact, add).combine(request, add), request)
			s.notify("turn/completed", map[string]any{"threadId": "thread-1", "turn": map[string]any{"id": "current", "status": "completed"}})
		})
		agent.SetClientConnection(discardingConn(t))
		agent.sessions["thread-1"] = newSession("thread-1", "default", "", nil)
		r, err := agent.Prompt(context.Background(), acp.PromptRequest{SessionId: "thread-1", Prompt: []acp.ContentBlock{acp.TextBlock("hello")}})
		if err != nil {
			t.Fatal(err)
		}
		if r.Usage == nil || r.Usage.TotalTokens != 500 || r.Usage.InputTokens != 420 || r.Usage.OutputTokens != 80 {
			t.Fatalf("prompt usage = %+v, want only compaction and the ordinary request", r.Usage)
		}
	})
}

func TestInterruptDeadlineDuringRetryRetiresTransport(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		agent, _ := scriptedAgent(t, func(s *contractAppServer, req rpcMessage) {
			if req.Method == "turn/interrupt" {
				// Leave less time than the first retry delay so the deadline
				// expires during backoff rather than during the RPC.
				time.Sleep(1990 * time.Millisecond)
				s.respondError(req, -32600, "no active turn to interrupt")
			}
		})
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		err := requestTurnInterrupt(ctx, agent.codex, "thread-1", "turn-1")
		retireTimedOutTurnControl(agent.codex, "turn/interrupt", err)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("interrupt error = %v, want context deadline exceeded", err)
		}
		select {
		case <-agent.codex.rpc.done:
		default:
			t.Error("transport remains reusable after the interrupt deadline")
		}
	})
}

func TestUnpromptedResumeAndReplayPreserveSelectedModelAndEffort(t *testing.T) {
	for _, operation := range []string{"resume", "replay"} {
		t.Run(operation, func(t *testing.T) {
			started := make(chan turnStartParams, 1)
			agent, _ := scriptedAgent(t, func(s *contractAppServer, req rpcMessage) {
				switch req.Method {
				case "thread/start":
					s.respond(req, map[string]any{"thread": map[string]any{"id": "thread-1"}, "model": "initial-model", "reasoningEffort": "low"})
				case "thread/resume":
					s.respondError(req, -32600, "no rollout found for thread id thread-1")
				case "thread/read":
					s.respond(req, map[string]any{"thread": map[string]any{"id": "thread-1", "model": "initial-model", "reasoningEffort": "low"}})
				case "turn/start":
					var params turnStartParams
					_ = json.Unmarshal(req.Params, &params)
					started <- params
					s.respond(req, turnStartResponse{Turn: turn{ID: "turn-1", Status: "inProgress"}})
					s.notify("turn/completed", map[string]any{"threadId": "thread-1", "turn": map[string]any{"id": "turn-1", "status": "completed"}})
				default:
					s.respond(req, map[string]any{})
				}
			})
			agent.models = []modelEntry{
				{ID: "initial-model", Default: true, EffortLevels: []string{"low", "high"}},
				{ID: "selected-model", EffortLevels: []string{"low", "high"}},
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			created, err := agent.NewSession(ctx, acp.NewSessionRequest{Cwd: workCwd})
			if err != nil {
				t.Fatal(err)
			}
			for _, selection := range []struct{ id, value string }{{modelConfigID, "selected-model"}, {effortConfigID, "high"}} {
				_, err := agent.SetSessionConfigOption(ctx, acp.SetSessionConfigOptionRequest{ValueId: &acp.SetSessionConfigOptionValueId{
					SessionId: created.SessionId, ConfigId: acp.SessionConfigId(selection.id), Value: acp.SessionConfigValueId(selection.value),
				}})
				if err != nil {
					t.Fatal(err)
				}
			}
			var options []acp.SessionConfigOption
			if operation == "resume" {
				resumed, err := agent.ResumeSession(ctx, acp.ResumeSessionRequest{SessionId: created.SessionId, Cwd: workCwd})
				if err != nil {
					t.Fatal(err)
				}
				options = resumed.ConfigOptions
			} else {
				replayed, err := agent.ResumeSession(ctx, acp.ResumeSessionRequest{SessionId: created.SessionId, Cwd: workCwd, ReplayFrom: replayFromStart()})
				if err != nil {
					t.Fatal(err)
				}
				options = replayed.ConfigOptions
			}
			values := make(map[string]string)
			for _, option := range options {
				if option.Select != nil {
					values[string(option.Select.ConfigId)] = string(option.Select.CurrentValue)
				}
			}
			if values[modelConfigID] != "selected-model" || values[effortConfigID] != "high" {
				t.Errorf("%s lost selected settings: %v", operation, values)
			}
			response, err := agent.Prompt(ctx, acp.PromptRequest{SessionId: created.SessionId, Prompt: []acp.ContentBlock{acp.TextBlock("hi")}})
			if err != nil || response.StopReason != acp.StopReasonEndTurn {
				t.Fatalf("prompt = %#v, %v", response, err)
			}
			if params := <-started; params.Model != "selected-model" || params.Effort != "high" {
				t.Fatalf("first turn used model=%q effort=%q, want selected-model/high", params.Model, params.Effort)
			}
		})
	}
}

func TestUnmaterializedThreadCanBeResumedReplayedAndDeleted(t *testing.T) {
	for _, known := range []bool{true, false} {
		t.Run(map[bool]string{true: "live thread", false: "unknown thread"}[known], func(t *testing.T) {
			agent, methods := scriptedAgent(t, func(s *contractAppServer, req rpcMessage) {
				switch req.Method {
				case "config/read":
					s.respond(req, map[string]any{"config": map[string]any{}})
				case "thread/resume":
					s.respondError(req, -32600, "no rollout found for thread id thread-1")
				case "thread/read":
					if !known {
						s.respondError(req, -32600, "thread not loaded: thread-1")
						return
					}
					s.respond(req, map[string]any{"thread": map[string]any{"id": "thread-1", "model": "gpt-live", "reasoningEffort": "high", "historyMode": "paginated"}})
				case "thread/archive":
					s.respondError(req, -32600, "no rollout found for thread id thread-1")
				default:
					s.respond(req, map[string]any{})
				}
			})
			ctx := context.Background()
			resumed, err := agent.ResumeSession(ctx, acp.ResumeSessionRequest{SessionId: "thread-1", Cwd: workCwd})
			if !known {
				if rpc, ok := err.(*acp.RequestError); !ok || rpc.Code != -32002 || !strings.Contains(string(rpc.Data), "thread-1") {
					t.Fatalf("unknown thread resume = %v", err)
				}
				if _, err := agent.ResumeSession(ctx, acp.ResumeSessionRequest{SessionId: "thread-1", Cwd: workCwd, McpServers: []acp.McpServer{}, ReplayFrom: replayFromStart()}); err == nil {
					t.Fatal("unknown thread was replayed")
				}
			} else {
				if err != nil || resumed.ConfigOptions[0].Select.CurrentValue != "gpt-live" {
					t.Fatalf("resume = %#v, %v", resumed, err)
				}
				if s := agent.lookup("thread-1"); s == nil || s.effort != "high" {
					t.Fatalf("resumed session = %#v", s)
				}
				if _, err := agent.ResumeSession(ctx, acp.ResumeSessionRequest{SessionId: "thread-1", Cwd: workCwd, McpServers: []acp.McpServer{}, ReplayFrom: replayFromStart()}); err != nil {
					t.Fatalf("replay: %v", err)
				}
				for _, method := range methods() {
					if method == "thread/turns/list" {
						t.Fatal("unmaterialized thread history was paginated")
					}
				}
			}
			for _, message := range []string{"no rollout found for thread id thread-1", "invalid thread id: not-a-uuid", "thread not loaded: x"} {
				agent, _ := scriptedAgent(t, func(s *contractAppServer, req rpcMessage) {
					if req.Method == "thread/archive" {
						s.respondError(req, -32600, message)
						return
					}
					s.respond(req, map[string]any{})
				})
				if _, err := agent.DeleteSession(ctx, acp.DeleteSessionRequest{SessionId: "not-a-uuid"}); err != nil {
					t.Fatalf("delete with %q: %v", message, err)
				}
			}
		})
	}
	agent, _ := scriptedAgent(t, func(s *contractAppServer, req rpcMessage) {
		if req.Method == "thread/archive" {
			s.respondError(req, -32603, "disk full")
			return
		}
		s.respond(req, map[string]any{})
	})
	if _, err := agent.DeleteSession(context.Background(), acp.DeleteSessionRequest{SessionId: "thread-1"}); err == nil {
		t.Fatal("archive failure was hidden")
	}
}

func TestMCPStartupAwaitTimeout(t *testing.T) {
	servers := []acp.McpServer{{Stdio: &acp.McpServerStdio{Name: "docs", Command: filepath.Join(workCwd, "docs-mcp")}}, {Http: &acp.McpServerHttp{Name: "remote", Url: "https://example.com/mcp"}}}
	status := func(s *contractAppServer, name, state string) {
		s.notify("mcpServer/startupStatus/updated", map[string]any{"threadId": "thread-1", "name": name, "status": state, "error": nil})
	}
	for _, tt := range []struct {
		name     string
		meta     map[string]any
		settle   bool
		wantWait time.Duration
	}{
		{"waits for terminal states", map[string]any{"mcpStartupAwaitTimeoutMs": float64(5000)}, true, time.Second},
		{"stops at timeout", map[string]any{"mcpStartupAwaitTimeoutMs": float64(3000)}, false, 3 * time.Second},
		{"omitted", nil, false, 0},
		{"non-positive", map[string]any{"mcpStartupAwaitTimeoutMs": float64(-1)}, false, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				agent, _ := scriptedAgent(t, func(s *contractAppServer, req rpcMessage) {
					if req.Method != "thread/start" {
						s.respond(req, map[string]any{})
						return
					}
					s.respond(req, map[string]any{"thread": map[string]any{"id": "thread-1"}, "model": "m"})
					status(s, "remote", "failed")
					if tt.settle {
						time.Sleep(time.Second)
						status(s, "docs", "ready")
					}
				})
				// A state from before the request must not satisfy this wait.
				agent.codex.recordMCPStartup(json.RawMessage(`{"threadId":"thread-1","name":"docs","status":"ready"}`))
				start := time.Now()
				if _, err := agent.NewSession(context.Background(), acp.NewSessionRequest{Cwd: workCwd, McpServers: servers, Meta: acpjson.Metadata(tt.meta)}); err != nil {
					t.Fatal(err)
				}
				if waited := time.Since(start); waited != tt.wantWait {
					t.Fatalf("session/new waited %v, want %v", waited, tt.wantWait)
				}
			})
		})
	}
	synctest.Test(t, func(t *testing.T) {
		agent, _ := scriptedAgent(t, func(s *contractAppServer, req rpcMessage) {
			s.respond(req, map[string]any{"thread": map[string]any{"id": "thread-1"}, "model": "m"})
			_ = s.conn.Close()
		})
		_, err := agent.NewSession(context.Background(), acp.NewSessionRequest{Cwd: workCwd, McpServers: servers, Meta: acpjson.Metadata(map[string]any{"mcpStartupAwaitTimeoutMs": float64(5000)})})
		if err == nil || !strings.Contains(err.Error(), "MCP server startup") {
			t.Fatalf("backend exit during MCP startup = %v", err)
		}
	})
}

func TestMCPStartupWaitsForRequestedThread(t *testing.T) {
	server := &acp.McpServerStdio{Name: "docs", Command: filepath.Join(workCwd, "docs-mcp")}
	servers := []acp.McpServer{{Stdio: server}}
	meta := map[string]any{"mcpStartupAwaitTimeoutMs": 5000}
	for _, operation := range []string{"new", "resume", "fork"} {
		for _, terminal := range []string{"ready", "failed", "cancelled"} {
			t.Run(operation+"/"+terminal, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					threadID, otherID := "thread-1", "other-thread"
					if operation == "fork" {
						threadID, otherID = "fork-1", "thread-1"
					}
					agent, _ := scriptedAgent(t, func(s *contractAppServer, req rpcMessage) {
						switch req.Method {
						case "thread/start", "thread/resume", "thread/fork":
							s.respond(req, map[string]any{"thread": map[string]any{"id": threadID}, "model": "m"})
							status := func(id any, state string) {
								s.notify("mcpServer/startupStatus/updated", map[string]any{"threadId": id, "name": "docs", "status": state})
							}
							status(threadID, "starting")
							status(otherID, terminal)
							status(nil, terminal)
							time.Sleep(time.Second)
							status(threadID, terminal)
						default:
							s.respond(req, map[string]any{})
						}
					})
					ctx := context.Background()
					start := time.Now()
					var err error
					switch operation {
					case "new":
						_, err = agent.NewSession(ctx, acp.NewSessionRequest{Cwd: workCwd, McpServers: servers, Meta: acpjson.Metadata(meta)})
					case "resume":
						_, err = agent.ResumeSession(ctx, acp.ResumeSessionRequest{SessionId: "thread-1", Cwd: workCwd, McpServers: servers, Meta: acpjson.Metadata(meta)})
					case "fork":
						_, err = agent.ForkSession(ctx, acp.ForkSessionRequest{
							SessionId: "thread-1", Cwd: workCwd, McpServers: []acp.McpServer{{Stdio: server}}, Meta: acpjson.Metadata(meta),
						})
					}
					if err != nil {
						t.Fatal(err)
					}
					if waited := time.Since(start); waited != time.Second {
						t.Fatalf("session/%s waited %v, want to wait 1s for its own thread's MCP server", operation, waited)
					}
				})
			})
		}
	}
}

func TestInitializeReturnsStandardCapabilities(t *testing.T) {
	agent := newContractAgent(t).(*Agent)
	init, err := agent.Initialize(context.Background(), acp.InitializeRequest{ProtocolVersion: acp.ProtocolVersionNumber})
	if err != nil {
		t.Fatal(err)
	}
	steering, _ := init.Meta[acp.SteeringMetaKey].(acp.Meta)
	if len(init.Meta) != 1 || len(steering) != 1 || steering["supported"] != true {
		t.Fatalf("unexpected initialize metadata: %#v", init.Meta)
	}
	session, err := agent.NewSession(context.Background(), acp.NewSessionRequest{Cwd: contractCwd, McpServers: []acp.McpServer{}})
	if err != nil {
		t.Fatal(err)
	}
	for _, opt := range session.ConfigOptions {
		if opt.Select != nil && opt.Select.Meta != nil {
			t.Fatalf("unexpected config metadata: %#v", opt.Select.Meta)
		}
	}
}

func TestCommandApprovalCarriesCodexToolName(t *testing.T) {
	session, client := faultBackend(t, func(conn net.Conn, request rpcMessage) {
		replyTurnStarted(conn, request)
		writeRPCMessage(conn, rpcMessage{Method: "item/started", Params: json.RawMessage(`{"threadId":"thread-1","turnId":"new-turn","item":{"id":"cmd","type":"commandExecution","command":"make","source":"unifiedExecStartup","status":"inProgress"}}`)})
		writeRPCMessage(conn, rpcMessage{ID: json.RawMessage(`100`), Method: "item/commandExecution/requestApproval", Params: json.RawMessage(`{"threadId":"thread-1","turnId":"new-turn","itemId":"cmd","command":"make"}`)})
		var reply rpcMessage
		_ = json.NewDecoder(conn).Decode(&reply)
		writeRPCMessage(conn, rpcMessage{Method: "item/completed", Params: json.RawMessage(`{"threadId":"thread-1","turnId":"new-turn","item":{"id":"cmd","type":"commandExecution","command":"make","source":"unifiedExecStartup","status":"completed"}}`)})
		writeRPCMessage(conn, rpcMessage{Method: "turn/completed", Params: json.RawMessage(`{"threadId":"thread-1","turn":{"id":"new-turn","status":"completed"}}`)})
	})
	agent := newAgent(client, "default", "")
	agent.sessions[session.id] = session
	peer := newPresetPeer(t, agent, `{}`)
	peer.send(t, `"prompt"`, "session/prompt", `{"sessionId":"thread-1","prompt":[{"type":"text","text":"Build"}]}`)
	named := 0
	for {
		frame := peer.next(t)
		if strings.Contains(string(frame.Params), `"name":"exec_command"`) {
			named++
		}
		end := turnEnd(frame)
		switch {
		case frame.Method == "session/request_permission":
			peer.reply(t, frame.ID, `{"outcome":{"outcome":"selected","optionId":"allow-once"}}`)
		case end != nil:
			if end.Error != nil || stopReason(end) != acp.StopReasonEndTurn || named != 3 {
				t.Fatalf("turn end = %s; frames naming exec_command = %d, want start, approval, completion", frame.Params, named)
			}
			return
		case frame.Method == "session/update":
		case frame.Method == "":
			if string(frame.ID) != `"prompt"` || frame.Error != nil {
				t.Fatalf("prompt receipt = %+v", frame)
			}
		default:
			t.Fatalf("unexpected frame %+v", frame)
		}
	}
}

func TestWriteStdinApprovalKeepsRunningCommand(t *testing.T) {
	for _, resolved := range []bool{false, true} {
		t.Run(map[bool]string{false: "answered", true: "resolved by backend"}[resolved], func(t *testing.T) {
			shown := make(chan struct{})
			decision := make(chan any, 1)
			session, client := faultBackend(t, func(conn net.Conn, request rpcMessage) {
				replyTurnStarted(conn, request)
				writeRPCMessage(conn, rpcMessage{Method: "item/started", Params: json.RawMessage(`{"threadId":"thread-1","turnId":"new-turn","item":{"id":"cmd","type":"commandExecution","command":"python3","source":"unifiedExecStartup","status":"inProgress"}}`)})
				writeRPCMessage(conn, rpcMessage{ID: json.RawMessage(`100`), Method: "item/commandExecution/requestApproval", Params: json.RawMessage(`{"kind":"writeStdin","threadId":"thread-1","turnId":"new-turn","itemId":"cmd","approvalId":"stdin-1","command":"write_stdin --session-id 7 'print(1)'","cwd":"/work","availableDecisions":["accept","cancel"]}`)})
				if resolved {
					<-shown
					writeRPCMessage(conn, rpcMessage{Method: "serverRequest/resolved", Params: json.RawMessage(`{"threadId":"thread-1","requestId":100}`)})
				}
				var reply rpcMessage
				_ = json.NewDecoder(conn).Decode(&reply)
				var response execApprovalResponse
				_ = json.Unmarshal(reply.Result, &response)
				decision <- response.Decision
				writeRPCMessage(conn, rpcMessage{Method: "item/completed", Params: json.RawMessage(`{"threadId":"thread-1","turnId":"new-turn","item":{"id":"cmd","type":"commandExecution","command":"python3","source":"unifiedExecStartup","status":"completed"}}`)})
				writeRPCMessage(conn, rpcMessage{Method: "turn/completed", Params: json.RawMessage(`{"threadId":"thread-1","turn":{"id":"new-turn","status":"completed"}}`)})
			})
			agent := newAgent(client, "default", "")
			agent.sessions[session.id] = session
			peer := newPresetPeer(t, agent, `{}`)
			peer.send(t, `"prompt"`, "session/prompt", `{"sessionId":"thread-1","prompt":[{"type":"text","text":"Run"}]}`)
			var permissionID json.RawMessage
			approvalFinished, commandStarted := false, false
			for {
				frame := peer.next(t)
				end := turnEnd(frame)
				switch {
				case frame.Method == "session/request_permission":
					var request acp.RequestPermissionRequest
					if err := json.Unmarshal(frame.Params, &request); err != nil {
						t.Fatal(err)
					}
					if request.Subject == nil || request.Subject.ToolCall == nil {
						t.Fatalf("permission subject = %s", frame.Params)
					}
					tc := request.Subject.ToolCall.ToolCall
					if tc.ToolCallId != "approval:stdin-1" || tc.Title.Ptr() == nil || *tc.Title.Ptr() != "Send input to terminal" || tc.Name.Ptr() == nil || *tc.Name.Ptr() != "write_stdin" {
						t.Fatalf("permission tool call = %s", frame.Params)
					}
					if len(request.Options) != 2 || request.Options[0].OptionId != optionAllowOnce || request.Options[1].OptionId != optionCancel {
						t.Fatalf("options = %#v", request.Options)
					}
					permissionID = frame.ID
					if resolved {
						close(shown)
					} else {
						peer.reply(t, frame.ID, `{"outcome":{"outcome":"selected","optionId":"cancel"}}`)
					}
				case frame.Method == "$/cancel_request":
					if !resolved || !strings.Contains(string(frame.Params), string(permissionID)) {
						t.Fatalf("unexpected dismissal %s", frame.Params)
					}
					peer.reply(t, permissionID, `{"outcome":{"outcome":"selected","optionId":"allow-once"}}`)
				case end != nil:
					if end.Error != nil || stopReason(end) != acp.StopReasonEndTurn {
						t.Fatalf("turn end = %s", frame.Params)
					}
					if got := <-decision; got != "cancel" {
						t.Fatalf("backend decision = %v, want cancel", got)
					}
					if !approvalFinished {
						t.Fatal("input approval card was left pending")
					}
					return
				case frame.Method == "session/update":
					var n acp.SessionNotification
					_ = json.Unmarshal(frame.Params, &n)
					if u := n.Update.ToolCallUpdate; u != nil {
						// The first update of the command creates it and sets every field.
						if u.ToolCallId == "cmd" && !commandStarted {
							commandStarted = true
						} else if u.ToolCallId == "cmd" && (u.Status.Ptr() != nil && *u.Status.Ptr() == acp.ToolCallStatusPending || u.Title.Ptr() != nil || u.RawInput.Ptr() != nil) {
							t.Fatalf("input approval clobbered the running command: %s", frame.Params)
						}
						if u.ToolCallId == "approval:stdin-1" && u.Status.Ptr() != nil && *u.Status.Ptr() == acp.ToolCallStatusFailed {
							approvalFinished = true
						}
					}
				case frame.Method == "":
					if string(frame.ID) != `"prompt"` || frame.Error != nil {
						t.Fatalf("prompt receipt = %+v", frame)
					}
				default:
					t.Fatalf("unexpected frame %+v", frame)
				}
			}
		})
	}
}

func TestResumeReplayAndForkReportPlanMode(t *testing.T) {
	planMode := map[string]any{"mode": "plan", "settings": map[string]any{"model": "m", "reasoning_effort": nil, "developer_instructions": nil}}
	collaboration := func(options []acp.SessionConfigOption) string {
		for _, option := range options {
			if option.Select != nil && option.Select.ConfigId == collaborationModeConfigID {
				return string(option.Select.CurrentValue)
			}
		}
		return ""
	}
	for _, tt := range []struct {
		name           string
		mode           any
		localMode      string
		unmaterialized bool
		forkFails      bool
		want           string
		wantFork       string
	}{
		{name: "restored plan", mode: planMode, want: planCollaborationMode, wantFork: planCollaborationMode},
		{name: "fork cannot apply plan", mode: planMode, forkFails: true, want: planCollaborationMode, wantFork: defaultCollaborationMode},
		{name: "older server resets local plan", localMode: planCollaborationMode, want: defaultCollaborationMode, wantFork: defaultCollaborationMode},
		{name: "restored default overrides local plan", mode: map[string]any{"mode": "default"}, localMode: planCollaborationMode, want: defaultCollaborationMode, wantFork: defaultCollaborationMode},
		{name: "unprompted plan", unmaterialized: true, localMode: planCollaborationMode, want: planCollaborationMode, wantFork: planCollaborationMode},
		{name: "unprompted default", unmaterialized: true, localMode: defaultCollaborationMode, want: defaultCollaborationMode, wantFork: defaultCollaborationMode},
		{name: "unprompted without local session", unmaterialized: true, want: defaultCollaborationMode, wantFork: defaultCollaborationMode},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var settings []string
			var mu sync.Mutex
			agent, _ := scriptedAgent(t, func(s *contractAppServer, req rpcMessage) {
				switch req.Method {
				case "thread/resume":
					if tt.unmaterialized {
						s.respondError(req, -32600, "no rollout found for thread id thread-1")
						return
					}
					s.respond(req, map[string]any{"thread": map[string]any{"id": "thread-1"}, "model": "m", "collaborationMode": tt.mode})
				case "thread/read":
					s.respond(req, map[string]any{"thread": map[string]any{"id": "thread-1", "model": "m", "turns": []any{}}})
				case "thread/fork":
					s.respond(req, map[string]any{"thread": map[string]any{"id": "fork-1"}, "model": "m"})
				case "thread/settings/update":
					var p threadSettingsUpdateParams
					_ = json.Unmarshal(req.Params, &p)
					mu.Lock()
					settings = append(settings, p.ThreadID+":"+p.CollaborationMode.Mode)
					mu.Unlock()
					if tt.forkFails {
						s.respondError(req, -32600, "settings unavailable")
						return
					}
					s.respond(req, map[string]any{})
				default:
					s.respond(req, map[string]any{})
				}
			})
			ctx := context.Background()
			if tt.localMode != "" {
				agent.registerSession("thread-1", "", "m", "", tt.localMode, nil)
			}
			resumed, err := agent.ResumeSession(ctx, acp.ResumeSessionRequest{SessionId: "thread-1", Cwd: workCwd})
			if err != nil || collaboration(resumed.ConfigOptions) != tt.want {
				t.Fatalf("resume = %#v, %v", resumed.ConfigOptions, err)
			}
			if tt.localMode != "" {
				agent.registerSession("thread-1", "", "m", "", tt.localMode, nil)
			}
			replayed, err := agent.ResumeSession(ctx, acp.ResumeSessionRequest{SessionId: "thread-1", Cwd: workCwd, McpServers: []acp.McpServer{}, ReplayFrom: replayFromStart()})
			if err != nil || collaboration(replayed.ConfigOptions) != tt.want {
				t.Fatalf("replay = %#v, %v", replayed.ConfigOptions, err)
			}
			if s := agent.lookup("thread-1"); s == nil || s.collaborationMode != tt.want {
				t.Fatalf("replayed session = %#v", s)
			}
			forked, err := agent.ForkSession(ctx, acp.ForkSessionRequest{SessionId: "thread-1", Cwd: workCwd})
			if err != nil {
				t.Fatal(err)
			}
			var forkMode string
			for _, option := range forked.ConfigOptions {
				if option.Select != nil && option.Select.ConfigId == collaborationModeConfigID {
					forkMode = string(option.Select.CurrentValue)
				}
			}
			if forkMode != tt.wantFork {
				t.Fatalf("fork collaboration mode = %q, want %q", forkMode, tt.wantFork)
			}
			mu.Lock()
			defer mu.Unlock()
			if tt.want == planCollaborationMode && (len(settings) != 1 || settings[0] != "fork-1:plan") {
				t.Fatalf("settings updates = %v, want plan applied to the fork only", settings)
			}
			if tt.want == defaultCollaborationMode && len(settings) != 0 {
				t.Fatalf("settings updates = %v", settings)
			}
		})
	}
}

// Codex's own config must not replace the effort Wingman was started with.
func TestNewSessionStartsWithTheLaunchEffort(t *testing.T) {
	agent, _ := scriptedAgent(t, func(s *contractAppServer, req rpcMessage) {
		if req.Method != "thread/start" {
			s.respond(req, map[string]any{})
			return
		}
		var p threadStartParams
		_ = json.Unmarshal(req.Params, &p)
		effort, ok := p.Config["model_reasoning_effort"].(string)
		if !ok {
			effort = "xhigh"
		}
		s.respond(req, map[string]any{"thread": map[string]any{"id": "thread-1"}, "model": "m", "reasoningEffort": effort})
	})
	agent.defaultEffort = "low"
	agent.models = []modelEntry{{ID: "m", Default: true, EffortLevels: []string{"low", "xhigh"}}}
	created, err := agent.NewSession(t.Context(), acp.NewSessionRequest{Cwd: workCwd})
	if err != nil {
		t.Fatal(err)
	}
	if s := agent.lookup(created.SessionId); s == nil || s.effort != "low" {
		t.Fatalf("session = %+v, want effort low", s)
	}
}

func TestForkBeforeFirstPromptPreservesConfiguration(t *testing.T) {
	for _, empty := range []bool{false, true} {
		t.Run(fmt.Sprintf("empty=%v", empty), func(t *testing.T) {
			started := make(chan threadStartParams, 1)
			agent, _ := scriptedAgent(t, func(s *contractAppServer, req rpcMessage) {
				switch req.Method {
				case "thread/fork":
					s.respondError(req, -32600, "no rollout found for thread id source")
				case "thread/start":
					var p threadStartParams
					_ = json.Unmarshal(req.Params, &p)
					started <- p
					s.respond(req, map[string]any{"thread": map[string]any{"id": "fork"}, "model": "m", "reasoningEffort": "high"})
				default:
					s.respond(req, map[string]any{})
				}
			})
			cwd := t.TempDir()
			source := agent.registerSession("source", cwd, "m", "high", defaultCollaborationMode, nil)
			source.unprompted = empty
			response, err := agent.ForkSession(context.Background(), acp.ForkSessionRequest{SessionId: source.id, Cwd: cwd})
			if !empty {
				if err == nil || len(started) != 0 {
					t.Fatalf("missing persisted history must not create an empty fork: %v", err)
				}
				return
			}
			if err != nil || response.SessionId != "fork" {
				t.Fatalf("fork = %#v, %v", response, err)
			}
			p := <-started
			if p.Model != "m" || p.Config["model_reasoning_effort"] != "high" {
				t.Fatalf("fork configuration = %#v", p)
			}
			if agent.lookup(source.id) != source || !agent.lookup(response.SessionId).unprompted {
				t.Fatal("fork replaced the source or lost its empty state")
			}
		})
	}
}

func (a *Agent) registerSession(id acp.SessionId, cwd, model, effort, collaborationMode string, additionalDirectories []string) *session {
	s := a.prepareSession(id, cwd, model, effort, collaborationMode, additionalDirectories)
	a.storeSession(context.Background(), s, 0)
	return s
}
