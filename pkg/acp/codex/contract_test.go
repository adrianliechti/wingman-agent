package codex

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/acp/internal/acptest"
)

func TestACPContract(t *testing.T) {
	acptest.Run(t, newContractAgent)
}

func TestACPLoginContract(t *testing.T) {
	acptest.RunLogin(t, func(t *testing.T) acptest.Agent { return contractAgent(t, "openai") })
}

func TestACPSteeringContract(t *testing.T) {
	for _, transport := range []string{"direct", "wire"} {
		t.Run(transport, func(t *testing.T) {
			acptest.RunSteering(t, func(t *testing.T, result acptest.SteerResult) (acptest.Agent, func()) {
				s := &contractAppServer{provider: "contract", steer: result, blocked: make(chan turnCompleted, 1)}
				agent := s.start(t)
				var backend acp.Agent = agent
				if transport == "wire" {
					// Hide the in-process Steer shortcut, as with wingman acp codex.
					backend = struct {
						acp.Agent
						acp.SessionSteerer
					}{agent, agent}
				}
				return backend, func() {
					select {
					case end := <-s.blocked:
						s.notify("turn/completed", end)
					default:
						t.Fatal("no blocking turn to finish")
					}
				}
			})
		})
	}
}

func newContractAgent(t *testing.T) acptest.Agent { return contractAgent(t, "contract") }

func contractAgent(t *testing.T, provider string) acptest.Agent {
	return (&contractAppServer{provider: provider}).start(t)
}

func (s *contractAppServer) start(t *testing.T) *Agent {
	t.Helper()
	agentIO, serverIO := net.Pipe()
	s.conn = serverIO
	s.threads = map[string]threadInfo{}
	s.active = map[string]string{}
	go s.run()
	t.Cleanup(func() {
		_ = serverIO.Close()
		_ = agentIO.Close()
	})

	rpc := newRPCClient(agentIO, agentIO)
	client := newCodexClient(rpc)
	rpc.start()
	return newAgent(client, "default", "")
}

type contractAppServer struct {
	conn        net.Conn
	mu          sync.Mutex
	initialized bool
	provider    string
	threads     map[string]threadInfo
	active      map[string]string
	steer       acptest.SteerResult
	blocked     chan turnCompleted
}

func (s *contractAppServer) run() {
	scanner := bufio.NewScanner(s.conn)
	for scanner.Scan() {
		var msg rpcMessage
		if json.Unmarshal(scanner.Bytes(), &msg) != nil || msg.Method == "" {
			continue
		}
		if msg.Method == "initialized" && len(msg.ID) == 0 {
			s.initialized = true
			continue
		}
		if len(msg.ID) == 0 {
			continue
		}
		s.handle(msg)
	}
	if err := scanner.Err(); err != nil {
		fmt.Fprintf(os.Stderr, "codex-contract-server: scan error: %v\n", err)
	}
}

func (s *contractAppServer) handle(msg rpcMessage) {
	switch msg.Method {
	case "initialize", "thread/unsubscribe", "thread/settings/update":
		s.respond(msg, map[string]any{})
	case "account/read":
		s.respond(msg, map[string]any{"requiresOpenaiAuth": true, "account": map[string]any{"type": "apiKey"}})
	case "model/list":
		if !s.initialized {
			s.respondError(msg, -32600, "missing initialized notification")
			return
		}
		s.respond(msg, map[string]any{"data": []any{map[string]any{
			"id": "contract-model", "displayName": "Contract Model", "description": "ACP contract model",
			"supportedReasoningEfforts": []any{map[string]any{"reasoningEffort": "medium", "description": "Balanced"}},
			"isDefault":                 true, "serviceTiers": []modelServiceTier{{ID: "priority"}, {ID: "ultrafast"}},
		}}})
	case "thread/start", "thread/fork":
		var p threadForkParams
		_ = json.Unmarshal(msg.Params, &p)
		thread := threadInfo{ID: uuid.NewString(), Cwd: p.Cwd, Model: "contract-model"}
		if msg.Method == "thread/fork" {
			source, ok := s.threads[p.ThreadID]
			if !ok {
				s.respondError(msg, -32602, "thread not found")
				return
			}
			for _, turn := range source.Turns {
				thread.Turns = append(thread.Turns, turn)
				if p.LastTurnID == turn.ID {
					break
				}
			}
		}
		s.threads[thread.ID] = thread
		s.respond(msg, map[string]any{
			"thread": thread,
			"model":  "contract-model", "reasoningEffort": "medium",
		})
	case "turn/start":
		var p struct {
			ThreadID string `json:"threadId"`
			Input    []struct {
				Text string `json:"text"`
			} `json:"input"`
		}
		_ = json.Unmarshal(msg.Params, &p)
		turnID := uuid.NewString()
		s.respond(msg, map[string]any{"turn": map[string]any{"id": turnID, "status": "inProgress"}})
		s.notify("thread/tokenUsage/updated", usageParams(p.ThreadID))
		itemID := uuid.NewString()
		s.notify("item/started", map[string]any{"threadId": p.ThreadID, "item": map[string]any{"id": itemID, "type": "agentMessage", "phase": "final_answer", "text": ""}})
		s.notify("item/agentMessage/delta", map[string]any{"threadId": p.ThreadID, "itemId": itemID, "delta": ""})
		text := strings.Join(inputTexts(p.Input), " ")
		if strings.Contains(text, acptest.CancelPrompt) {
			s.active[p.ThreadID] = turnID
			if s.blocked != nil {
				s.blocked <- turnCompleted{ThreadID: p.ThreadID, Turn: turn{ID: turnID, Status: "completed"}}
			}
			s.notify("item/agentMessage/delta", map[string]any{"threadId": p.ThreadID, "itemId": itemID, "delta": acptest.CancelText})
			return
		}
		if strings.Contains(text, acptest.LoginPrompt) {
			s.notify("turn/completed", map[string]any{"threadId": p.ThreadID, "turn": map[string]any{
				"id": turnID, "status": "failed", "error": map[string]any{"message": "401 Unauthorized", "codexErrorInfo": "unauthorized"},
			}})
			return
		}
		s.notify("item/agentMessage/delta", map[string]any{"threadId": p.ThreadID, "itemId": itemID, "delta": acptest.NormalText})
		toolID := uuid.NewString()
		s.notify("item/started", map[string]any{"threadId": p.ThreadID, "item": map[string]any{
			"id": toolID, "type": "commandExecution", "command": "pwd", "cwd": "/contract", "status": "inProgress",
		}})
		s.notify("item/commandExecution/outputDelta", map[string]any{"threadId": p.ThreadID, "itemId": toolID, "delta": "/contract\n"})
		s.notify("item/completed", map[string]any{"threadId": p.ThreadID, "item": map[string]any{
			"id": toolID, "type": "commandExecution", "command": "pwd", "cwd": "/contract", "status": "completed", "aggregatedOutput": "/contract\n",
		}})
		s.notify("item/completed", map[string]any{"threadId": p.ThreadID, "item": map[string]any{"id": itemID, "type": "agentMessage", "phase": "final_answer", "text": acptest.NormalText}})
		thread := s.threads[p.ThreadID]
		question, _ := json.Marshal(map[string]any{"id": uuid.NewString(), "type": "userMessage", "content": p.Input})
		answer, _ := json.Marshal(map[string]any{"id": itemID, "type": "agentMessage", "text": acptest.NormalText})
		thread.Turns = append(thread.Turns, rawTurn{ID: turnID, Items: []json.RawMessage{question, answer}})
		s.threads[p.ThreadID] = thread
		s.notify("turn/completed", map[string]any{"threadId": p.ThreadID, "turn": map[string]any{"id": turnID, "status": "completed"}})
	case "turn/steer":
		var p turnSteerParams
		if json.Unmarshal(msg.Params, &p) != nil || p.ExpectedTurnID == "" || p.ExpectedTurnID != s.active[p.ThreadID] || p.ClientUserMessageID == "" || len(p.Input) == 0 {
			s.respondError(msg, -32602, "invalid steering request")
			return
		}
		switch s.steer {
		case acptest.SteerTooLate:
			s.respondError(msg, -32600, "no active turn to steer")
		case acptest.SteerRejected:
			s.respondError(msg, -32600, "cannot steer a review turn")
		case acptest.SteerUnknown:
			s.respondError(msg, -32603, "internal error")
		case acptest.SteerWrongTurn:
			s.respond(msg, turnSteerResponse{TurnID: "a-different-turn"})
		default:
			s.respond(msg, turnSteerResponse{TurnID: p.ExpectedTurnID})
		}
	case "turn/interrupt":
		var p turnInterruptParams
		_ = json.Unmarshal(msg.Params, &p)
		delete(s.active, p.ThreadID)
		s.respond(msg, map[string]any{})
	case "thread/list":
		var list threadListParams
		_ = json.Unmarshal(msg.Params, &list)
		if list.Cursor != nil {
			s.respondError(msg, -32600, "invalid cursor: "+*list.Cursor)
			return
		}
		sessions := []threadSummary{}
		for _, t := range s.threads {
			if cwd, ok := list.Cwd.(string); ok && cwd != t.Cwd {
				continue
			}
			sessions = append(sessions, threadSummary{ID: t.ID, Cwd: t.Cwd, Name: &t.Name})
		}
		s.respond(msg, map[string]any{"data": sessions})
	case "config/read":
		s.respond(msg, map[string]any{"config": map[string]any{"model_provider": s.provider}})
	case "thread/archive", "thread/resume", "thread/read", "thread/name/set":
		var thread struct{ ThreadID, Name string }
		_ = json.Unmarshal(msg.Params, &thread)
		current, ok := s.threads[thread.ThreadID]
		if !ok {
			s.respondError(msg, -32602, "thread not found")
			return
		}
		if msg.Method == "thread/archive" {
			delete(s.threads, thread.ThreadID)
			s.respond(msg, map[string]any{})
			return
		}
		if msg.Method == "thread/name/set" {
			current.Name = thread.Name
			s.threads[thread.ThreadID] = current
			s.respond(msg, map[string]any{})
			return
		}
		s.respond(msg, map[string]any{"thread": current, "model": "contract-model", "reasoningEffort": "medium"})
	default:
		s.respondError(msg, -32601, "method not found")
	}
}

func inputTexts(input []struct {
	Text string `json:"text"`
}) []string {
	out := make([]string, 0, len(input))
	for _, item := range input {
		out = append(out, item.Text)
	}
	return out
}

func usageParams(threadID string) map[string]any {
	return map[string]any{
		"threadId": threadID,
		"tokenUsage": map[string]any{
			"last": map[string]any{
				"totalTokens": 20, "inputTokens": 15, "cachedInputTokens": 5,
				"outputTokens": 5, "reasoningOutputTokens": 1,
			},
			"modelContextWindow": 1000,
		},
	}
}

func (s *contractAppServer) respond(req rpcMessage, result any) {
	b, _ := json.Marshal(result)
	s.send(rpcMessage{Jsonrpc: "2.0", ID: req.ID, Result: b})
}

func (s *contractAppServer) respondError(req rpcMessage, code int, message string) {
	s.send(rpcMessage{Jsonrpc: "2.0", ID: req.ID, Error: &rpcError{Code: code, Message: message}})
}

func (s *contractAppServer) notify(method string, params any) {
	b, _ := json.Marshal(params)
	s.send(rpcMessage{Jsonrpc: "2.0", Method: method, Params: b})
}

func (s *contractAppServer) send(msg rpcMessage) {
	b, _ := json.Marshal(msg)
	s.mu.Lock()
	_, _ = s.conn.Write(append(b, '\n'))
	s.mu.Unlock()
}

func TestACPV2Contract(t *testing.T) { acptest.RunV2(t, newContractAgent) }

func TestACPTCK(t *testing.T) { acptest.ServeTCK(t, newContractAgent) }
