package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"maps"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/acp/internal/acptest"
)

// presetAgent serves an adapter whose sessions a test created itself. Its
// backend answers neither the handshake nor a resume, so both stay local.
type presetAgent struct{ *Agent }

func (a presetAgent) Initialize(ctx context.Context, p acp.InitializeRequest) (acp.InitializeResponse, error) {
	a.initMu.Lock()
	a.initialized = true
	a.initMu.Unlock()
	return a.Agent.Initialize(ctx, p)
}

func (a presetAgent) ResumeSession(ctx context.Context, p acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
	if s := a.lookup(p.SessionId); s != nil {
		return acp.ResumeSessionResponse{ConfigOptions: s.configOptions(a.models)}, nil
	}
	return a.Agent.ResumeSession(ctx, p)
}

// openPresetSessions initializes a connection to a presetAgent and resumes
// the sessions the test put into the adapter, so that the connection serves
// prompts for them.
func openPresetSessions(t *testing.T, cc *acp.ClientSideConnection, agent *Agent, capabilities *acp.ClientCapabilities) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := cc.Initialize(ctx, acp.InitializeRequest{Info: liveClientInfo, Capabilities: capabilities}); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	agent.mu.Lock()
	ids := slices.Collect(maps.Keys(agent.sessions))
	agent.mu.Unlock()
	for _, id := range ids {
		if _, err := cc.ResumeSession(ctx, acp.ResumeSessionRequest{SessionId: id, Cwd: workCwd}); err != nil {
			t.Fatalf("resume %s: %v", id, err)
		}
	}
}

// Exercise the actual JSON-RPC envelopes.
type protocolPeer struct {
	io     net.Conn
	frames chan rpcMessage
}

func newProtocolPeer(t *testing.T, agent acp.Agent) *protocolPeer {
	t.Helper()
	agentIO, clientIO := net.Pipe()
	t.Cleanup(func() {
		_ = agentIO.Close()
		_ = clientIO.Close()
	})
	acp.NewAgentConnection(agent, agentIO, agentIO)
	peer := &protocolPeer{io: clientIO, frames: make(chan rpcMessage, 64)}
	go func() {
		defer close(peer.frames)
		scanner := bufio.NewScanner(clientIO)
		for scanner.Scan() {
			var frame rpcMessage
			if err := json.Unmarshal(scanner.Bytes(), &frame); err != nil {
				t.Errorf("invalid ACP frame: %v", err)
				return
			}
			peer.frames <- frame
		}
	}()
	return peer
}

func (p *protocolPeer) send(t *testing.T, id, method, params string) {
	t.Helper()
	_ = p.io.SetWriteDeadline(time.Now().Add(3 * time.Second))
	if err := json.NewEncoder(p.io).Encode(rpcMessage{
		Jsonrpc: "2.0", ID: json.RawMessage(id), Method: method, Params: json.RawMessage(params),
	}); err != nil {
		t.Fatal(err)
	}
}

func (p *protocolPeer) next(t *testing.T) rpcMessage {
	t.Helper()
	select {
	case frame, ok := <-p.frames:
		if !ok {
			t.Fatal("ACP peer disconnected")
		}
		if frame.Jsonrpc != "2.0" {
			t.Fatalf("invalid JSON-RPC version: %q", frame.Jsonrpc)
		}
		return frame
	case <-time.After(3 * time.Second):
		t.Fatal("ACP peer did not answer")
		return rpcMessage{}
	}
}

func (p *protocolPeer) reply(t *testing.T, id json.RawMessage, result string) {
	t.Helper()
	_ = p.io.SetWriteDeadline(time.Now().Add(3 * time.Second))
	if err := json.NewEncoder(p.io).Encode(rpcMessage{Jsonrpc: "2.0", ID: id, Result: json.RawMessage(result)}); err != nil {
		t.Fatal(err)
	}
}

func (p *protocolPeer) response(t *testing.T, id string) rpcMessage {
	t.Helper()
	for {
		frame := p.next(t)
		if string(frame.ID) == id {
			return frame
		}
		if frame.Method != "session/update" {
			t.Fatalf("unexpected frame while waiting for %s: %+v", id, frame)
		}
	}
}

// initialize completes the handshake as a client with capabilities.
func (p *protocolPeer) initialize(t *testing.T, capabilities string) {
	t.Helper()
	p.send(t, `"init"`, "initialize", `{"protocolVersion":2,"info":{"name":"codex-acp-test","version":"1"},"capabilities":`+capabilities+`}`)
	if frame := p.response(t, `"init"`); frame.Error != nil {
		t.Fatalf("initialize: %+v", frame.Error)
	}
}

// newPresetPeer serves the adapter and its sessions, which the test created
// itself, to a peer that has completed the handshake with capabilities.
func newPresetPeer(t *testing.T, agent *Agent, capabilities string) *protocolPeer {
	t.Helper()
	peer := newProtocolPeer(t, presetAgent{agent})
	peer.initialize(t, capabilities)
	agent.mu.Lock()
	ids := slices.Collect(maps.Keys(agent.sessions))
	agent.mu.Unlock()
	for _, id := range ids {
		params, _ := json.Marshal(acp.ResumeSessionRequest{SessionId: id, Cwd: workCwd})
		peer.send(t, `"open"`, "session/resume", string(params))
		if frame := peer.response(t, `"open"`); frame.Error != nil {
			t.Fatalf("session/resume: %+v", frame.Error)
		}
	}
	return peer
}

// turnEnd returns the state update that ends a turn, or nil for any other
// frame.
func turnEnd(frame rpcMessage) *acp.StateUpdate {
	var n acp.SessionNotification
	if frame.Method != "session/update" || json.Unmarshal(frame.Params, &n) != nil {
		return nil
	}
	if state := n.Update.StateUpdate; state != nil && state.State == acp.SessionStateIdle {
		return state
	}
	return nil
}

// stopReason is the reason a turn ended with, or "" while it is running.
func stopReason(state *acp.StateUpdate) acp.StopReason {
	if state == nil || state.StopReason == nil {
		return ""
	}
	return *state.StopReason
}

// awaitTurnEnd reads frames until a turn ends.
func (p *protocolPeer) awaitTurnEnd(t *testing.T) *acp.StateUpdate {
	t.Helper()
	for {
		frame := p.next(t)
		if state := turnEnd(frame); state != nil {
			return state
		}
		if frame.Method != "session/update" && (frame.Method != "" || frame.Error != nil) {
			t.Fatalf("unexpected frame while waiting for the turn to end: %+v", frame)
		}
	}
}

func TestACPVersionNegotiationAndCancellation(t *testing.T) {
	t.Run("unsupported version", func(t *testing.T) {
		peer := newProtocolPeer(t, newContractAgent(t))
		peer.send(t, `"init"`, "initialize", `{"protocolVersion":1,"clientCapabilities":{}}`)
		refused := peer.response(t, `"init"`)
		if refused.Error == nil || refused.Error.Code != acp.CodeUnsupportedProtocolVersion || !strings.Contains(string(refused.Error.Data), `"supported":[2]`) {
			t.Fatalf("initialize with an earlier version = %+v", refused)
		}
	})
	t.Run("session/cancel", func(t *testing.T) {
		peer := newProtocolPeer(t, newContractAgent(t))
		peer.send(t, `"init"`, "initialize", `{"protocolVersion":2,"info":{"name":"review-client","version":"1"},"capabilities":{}}`)
		initialized := peer.response(t, `"init"`)
		var result map[string]json.RawMessage
		if err := json.Unmarshal(initialized.Result, &result); err != nil || initialized.Error != nil {
			t.Fatalf("initialize = %+v, %v", initialized, err)
		}
		if string(result["protocolVersion"]) != "2" || result["capabilities"] == nil || result["info"] == nil || result["agentCapabilities"] != nil {
			t.Fatalf("unexpected negotiation response: %s", initialized.Result)
		}
		peer.send(t, `"new"`, "session/new", `{"cwd":`+contractCwdJSON+`,"mcpServers":[]}`)
		created := peer.response(t, `"new"`)
		var session acp.NewSessionResponse
		if err := json.Unmarshal(created.Result, &session); err != nil || created.Error != nil || session.SessionId == "" {
			t.Fatalf("session/new = %+v, %v", created, err)
		}
		params, _ := json.Marshal(acp.PromptRequest{SessionId: session.SessionId, Prompt: []acp.ContentBlock{acp.TextBlock(acptest.CancelPrompt)}})
		peer.send(t, `"prompt"`, "session/prompt", string(params))
		// The request is answered once the backend took the prompt; the turn
		// goes on and ends with a state update.
		accepted := false
		for {
			frame := peer.next(t)
			if string(frame.ID) == `"prompt"` {
				var receipt acp.PromptResponse
				if err := json.Unmarshal(frame.Result, &receipt); err != nil || frame.Error != nil || receipt.MessageId == "" {
					t.Fatalf("prompt receipt = %+v, %v", frame, err)
				}
				accepted = true
				continue
			}
			if turnEnd(frame) != nil {
				t.Fatalf("turn ended before it was cancelled: %+v", frame)
			}
			if strings.Contains(string(frame.Params), acptest.CancelText) {
				break
			}
		}
		if !accepted {
			t.Fatal("output arrived before the prompt was acknowledged")
		}
		cancelParams, _ := json.Marshal(acp.CancelNotification{SessionId: session.SessionId})
		peer.send(t, "", "session/cancel", string(cancelParams))
		if end := peer.awaitTurnEnd(t); stopReason(end) != acp.StopReasonCancelled || end.Error != nil {
			t.Fatalf("cancellation must be a stop reason: %+v", end)
		}
		params, _ = json.Marshal(acp.PromptRequest{SessionId: session.SessionId, Prompt: []acp.ContentBlock{acp.TextBlock("hello")}})
		peer.send(t, `"next"`, "session/prompt", string(params))
		if end := peer.awaitTurnEnd(t); stopReason(end) != acp.StopReasonEndTurn || end.Error != nil {
			t.Fatalf("next prompt failed: %+v", end)
		}
	})
}

func TestMalformedCompletionSettlesThePrompt(t *testing.T) {
	for _, body := range []string{
		`{"id":"new-turn","status":42}`,
		`{"id":"new-turn","status":"failed","error":"invalid error shape"}`,
		`{"status":"completed"}`,
		`null`,
	} {
		t.Run(body, func(t *testing.T) {
			session, client := faultBackend(t, func(conn net.Conn, request rpcMessage) {
				replyTurnStarted(conn, request)
				writeRPCMessage(conn, rpcMessage{Method: "turn/completed", Params: json.RawMessage(`{"threadId":"thread-1","turn":` + body + `}`)})
			})
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			turn, err := session.runTurn(ctx, nil, client, acp.ClientCapabilities{}, nil, nil)
			if err == nil || ctx.Err() != nil || !strings.Contains(err.Error(), "turn/completed") {
				t.Fatalf("malformed completion left the prompt waiting: stop=%q err=%v", turn.StopReason, err)
			}
		})
	}
}

func TestElicitationUsesItsBackendTurnID(t *testing.T) {
	for _, turnID := range []string{"old-turn", "new-turn", ""} {
		t.Run(turnID, func(t *testing.T) {
			answered := make(chan elicitationResponse, 1)
			session, client := faultBackend(t, func(conn net.Conn, request rpcMessage) {
				replyTurnStarted(conn, request)
				params, _ := json.Marshal(map[string]any{
					"threadId": "thread-1", "turnId": turnID, "serverName": "test", "mode": "form",
					"requestedSchema": map[string]any{"type": "object", "properties": map[string]any{"name": map[string]any{"type": "string"}}},
				})
				writeRPCMessage(conn, rpcMessage{ID: json.RawMessage(`"elicitation"`), Method: "mcpServer/elicitation/request", Params: params})
				var reply rpcMessage
				_ = json.NewDecoder(conn).Decode(&reply)
				var response elicitationResponse
				_ = json.Unmarshal(reply.Result, &response)
				answered <- response
				writeRPCMessage(conn, rpcMessage{Method: "turn/completed", Params: json.RawMessage(`{"threadId":"thread-1","turn":{"id":"new-turn","status":"completed"}}`)})
			})
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			turn, err := session.runTurn(ctx, nil, client, acp.ClientCapabilities{}, nil, nil)
			if err != nil || turn.StopReason != acp.StopReasonEndTurn {
				t.Fatalf("turn = %q, %v", turn.StopReason, err)
			}
			want := "decline" // No form capability; gracefully decline a current request.
			if turnID == "old-turn" {
				want = "cancel"
			}
			if response := <-answered; response.Action != want {
				t.Fatalf("elicitation from %q = %+v, want %s", turnID, response, want)
			}
		})
	}
}

func TestURLConsentDoesNotCompleteExternalInteractions(t *testing.T) {
	session, client := faultBackend(t, func(conn net.Conn, request rpcMessage) {
		replyTurnStarted(conn, request)
		for _, requestID := range []string{`100`, `101`} {
			writeRPCMessage(conn, rpcMessage{ID: json.RawMessage(requestID), Method: "mcpServer/elicitation/request", Params: json.RawMessage(`{"threadId":"thread-1","turnId":"new-turn","serverName":"mcp","mode":"url","elicitationId":"server-local-id","message":"Connect account","url":"https://example.com/connect"}`)})
			var reply rpcMessage
			_ = json.NewDecoder(conn).Decode(&reply)
			var response elicitationResponse
			_ = json.Unmarshal(reply.Result, &response)
			if response.Action != "accept" || response.Content != nil {
				t.Errorf("URL consent forwarded unexpected content: %+v", response)
			}
			writeRPCMessage(conn, rpcMessage{Method: "serverRequest/resolved", Params: json.RawMessage(`{"threadId":"thread-1","requestId":` + requestID + `}`)})
		}
		writeRPCMessage(conn, rpcMessage{Method: "turn/completed", Params: json.RawMessage(`{"threadId":"thread-1","turn":{"id":"new-turn","status":"completed"}}`)})
	})
	agent := newAgent(client, "default", "")
	agent.sessions[session.id] = session
	peer := newPresetPeer(t, agent, `{"elicitation":{"url":{}}}`)
	peer.send(t, `"prompt"`, "session/prompt", `{"sessionId":"thread-1","prompt":[{"type":"text","text":"Connect"}]}`)
	ids := make(map[string]bool)
	for {
		frame := peer.next(t)
		end := turnEnd(frame)
		switch {
		case frame.Method == "elicitation/create":
			var params struct {
				ElicitationID string `json:"elicitationId"`
			}
			_ = json.Unmarshal(frame.Params, &params)
			if params.ElicitationID == "" || ids[params.ElicitationID] {
				t.Fatalf("outstanding URL interactions reused an ID: %s", frame.Params)
			}
			ids[params.ElicitationID] = true
			peer.reply(t, frame.ID, `{"action":"accept","content":{"unexpected":"do not forward"}}`)
		case end != nil:
			if stopReason(end) != acp.StopReasonEndTurn || end.Error != nil || len(ids) != 2 {
				t.Fatalf("turn end = %s, interactions=%d", frame.Params, len(ids))
			}
			return
		case frame.Method == "session/update":
		case frame.Method == "":
			if string(frame.ID) != `"prompt"` || frame.Error != nil {
				t.Fatalf("prompt receipt = %+v", frame)
			}
		default:
			t.Fatalf("URL acceptance must not imply completion: %+v", frame)
		}
	}
}

func TestBackendResolvedPermissionDismissesDialogAndContinues(t *testing.T) {
	resolve := make(chan struct{})
	session, client := faultBackend(t, func(conn net.Conn, request rpcMessage) {
		replyTurnStarted(conn, request)
		writeRPCMessage(conn, rpcMessage{Method: "item/started", Params: json.RawMessage(`{"threadId":"thread-1","turnId":"new-turn","item":{"id":"command","type":"commandExecution","command":"echo hi","status":"inProgress"}}`)})
		writeRPCMessage(conn, rpcMessage{ID: json.RawMessage(`100`), Method: "item/commandExecution/requestApproval", Params: json.RawMessage(`{"threadId":"thread-1","turnId":"new-turn","itemId":"command","command":"echo hi"}`)})
		<-resolve
		writeRPCMessage(conn, rpcMessage{Method: "serverRequest/resolved", Params: json.RawMessage(`{"threadId":"thread-1","requestId":100}`)})
		var reply rpcMessage
		_ = json.NewDecoder(conn).Decode(&reply)
		var response execApprovalResponse
		_ = json.Unmarshal(reply.Result, &response)
		if response.Decision != "cancel" {
			t.Errorf("resolved approval accepted a late answer: %+v", response)
		}
		writeRPCMessage(conn, rpcMessage{Method: "turn/completed", Params: json.RawMessage(`{"threadId":"thread-1","turn":{"id":"new-turn","status":"completed"}}`)})
	})
	agent := newAgent(client, "default", "")
	agent.sessions[session.id] = session
	peer := newPresetPeer(t, agent, `{}`)
	peer.send(t, `"prompt"`, "session/prompt", `{"sessionId":"thread-1","prompt":[{"type":"text","text":"Run"}]}`)
	var permissionID json.RawMessage
	for permissionID == nil {
		frame := peer.next(t)
		if frame.Method == "session/request_permission" {
			permissionID = frame.ID
		} else if frame.Method != "session/update" && (string(frame.ID) != `"prompt"` || frame.Error != nil) {
			t.Fatalf("expected permission request: %+v", frame)
		}
	}
	close(resolve)
	completed, dismissed := false, false
	for !completed || !dismissed {
		frame := peer.next(t)
		end := turnEnd(frame)
		switch {
		case frame.Method == "$/cancel_request":
			var params struct {
				RequestID json.RawMessage `json:"requestId"`
			}
			_ = json.Unmarshal(frame.Params, &params)
			if string(params.RequestID) != string(permissionID) {
				t.Fatalf("wrong dialog dismissed: %s", frame.Params)
			}
			dismissed = true
			// A late response must still be harmless to this connection.
			peer.reply(t, permissionID, `{"outcome":{"outcome":"selected","optionId":"allow-once"}}`)
		case end != nil:
			if stopReason(end) != acp.StopReasonEndTurn || end.Error != nil {
				t.Fatalf("resolving one approval cancelled the turn: %s", frame.Params)
			}
			completed = true
		case frame.Method == "session/update":
		default:
			t.Fatalf("unexpected frame: %+v", frame)
		}
	}
}
