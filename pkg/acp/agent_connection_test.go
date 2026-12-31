package acp_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/acp/internal/acptest"
)

// wireClient writes the frames a test spells out and reads the agent's
// frames one by one, for tests about the order of frames on the wire.
type wireClient struct {
	t    *testing.T
	conn net.Conn
	enc  *json.Encoder
	dec  *json.Decoder
	// log names what was read so far: the ID of a response, the method of a
	// request, or the kind of a session update with its state and stop reason.
	log     []string
	updates []map[string]any
}

func newWireClient(t *testing.T, agent acp.Agent) *wireClient {
	t.Helper()
	server, client := net.Pipe()
	t.Cleanup(func() { _ = client.Close(); _ = server.Close() })
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))
	acp.NewAgentConnection(agent, server, server)
	return &wireClient{t: t, conn: client, enc: json.NewEncoder(client), dec: json.NewDecoder(client)}
}

// send writes a request, or a notification when id is empty.
func (w *wireClient) send(id, method string, params any) {
	w.t.Helper()
	frame := map[string]any{"jsonrpc": "2.0", "method": method}
	if id != "" {
		frame["id"] = id
	}
	if params != nil {
		frame["params"] = params
	}
	if err := w.enc.Encode(frame); err != nil {
		w.t.Fatal(err)
	}
}

// reply answers a request of the agent.
func (w *wireClient) reply(id, result any) {
	w.t.Helper()
	if err := w.enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": result}); err != nil {
		w.t.Fatal(err)
	}
}

func (w *wireClient) next() map[string]any {
	w.t.Helper()
	var frame map[string]any
	if err := w.dec.Decode(&frame); err != nil {
		w.t.Fatalf("after %v: %v", w.log, err)
	}
	method, _ := frame["method"].(string)
	switch {
	case method == acp.MethodSessionUpdate:
		acptest.ValidateV2Strict(w.t, "UpdateSessionNotification", frame["params"])
		update := frame["params"].(map[string]any)["update"].(map[string]any)
		entry := update["sessionUpdate"].(string)
		for _, field := range []string{"state", "stopReason"} {
			if value, ok := update[field].(string); ok {
				entry += " " + value
			}
		}
		w.log = append(w.log, entry)
		w.updates = append(w.updates, update)
	case method != "":
		w.log = append(w.log, method)
	default:
		id, _ := frame["id"].(string)
		w.log = append(w.log, id)
	}
	return frame
}

// response reads up to the response to the request id.
func (w *wireClient) response(id string) map[string]any {
	w.t.Helper()
	for {
		if frame := w.next(); frame["method"] == nil && frame["id"] == id {
			return frame
		}
	}
}

// request reads up to the agent's next request or notification of method.
func (w *wireClient) request(method string) map[string]any {
	w.t.Helper()
	for {
		if frame := w.next(); frame["method"] == method {
			return frame
		}
	}
}

// idle reads up to the end of a turn.
func (w *wireClient) idle() map[string]any {
	w.t.Helper()
	for {
		w.next()
		if update := w.updates; len(update) > 0 && strings.HasPrefix(w.log[len(w.log)-1], "state_update idle") {
			return update[len(update)-1]
		}
	}
}

func (w *wireClient) initialize() {
	w.t.Helper()
	w.send("init", "initialize", map[string]any{"protocolVersion": 2, "info": map[string]any{"name": "test", "version": "1"}})
	w.response("init")
	w.send("new", "session/new", map[string]any{"cwd": w.t.TempDir()})
	w.response("new")
	w.log, w.updates = nil, nil
}

func (w *wireClient) expectLog(want ...string) {
	w.t.Helper()
	if !slices.Equal(w.log, want) {
		w.t.Fatalf("frames:\n got %q\nwant %q", w.log, want)
	}
}

// expectLogBeside is expectLog for a turn that asks the client something
// right after its prompt was accepted: the response to the prompt, id, has no
// fixed place among such requests. It returns the place it had.
func (w *wireClient) expectLogBeside(id string, want ...string) int {
	w.t.Helper()
	place := slices.Index(w.log, id)
	if place < 0 {
		w.t.Fatalf("no response to %s in %q", id, w.log)
	}
	if got := slices.Delete(slices.Clone(w.log), place, place+1); !slices.Equal(got, want) {
		w.t.Fatalf("frames beside the response to %s:\n got %q\nwant %q", id, got, want)
	}
	return place
}

func errorCode(frame map[string]any) int {
	failure, _ := frame["error"].(map[string]any)
	code, _ := failure["code"].(float64)
	return int(code)
}

func messageID(t *testing.T, update map[string]any) string {
	t.Helper()
	id, _ := update["messageId"].(string)
	if id == "" {
		t.Fatalf("update without a message ID: %v", update)
	}
	return id
}

func endTurn(context.Context, acp.PromptRequest) (acp.TurnResult, error) {
	return acp.TurnResult{StopReason: acp.StopReasonEndTurn}, nil
}

func TestV2InitializeComesFirstAndNotAfterOtherRequests(t *testing.T) {
	w := newWireClient(t, &versionedAgent{model: "one"})
	info := map[string]any{"name": "test", "version": "1"}
	w.send("early", "session/new", map[string]any{"cwd": t.TempDir()})
	if code := errorCode(w.response("early")); code != acp.CodeInvalidRequest {
		t.Fatalf("request before initialize: code %d", code)
	}
	for _, tt := range []struct {
		id     string
		params any
	}{
		{"no-info", map[string]any{"protocolVersion": 2}},
		{"no-name", map[string]any{"protocolVersion": 2, "info": map[string]any{"name": "", "version": "1"}}},
		{"no-version", map[string]any{"protocolVersion": 2, "info": map[string]any{"name": "test"}}},
		{"bad-info", map[string]any{"protocolVersion": 2, "info": "test"}},
		{"no-params", nil},
	} {
		w.send(tt.id, "initialize", tt.params)
		if code := errorCode(w.response(tt.id)); code != acp.CodeInvalidParams {
			t.Fatalf("initialize %s: code %d", tt.id, code)
		}
	}
	// A notification cannot be answered, so one named initialize is dropped.
	w.send("", "initialize", map[string]any{"protocolVersion": 2, "info": info})
	// A later version is answered with this one, whatever else the request holds.
	w.send("future", "initialize", map[string]any{"protocolVersion": 3, "info": 7, "capabilities": "all"})
	future := w.response("future")
	if result, _ := future["result"].(map[string]any); result["protocolVersion"] != 2.0 {
		t.Fatalf("initialize with a later version: %v", future)
	}
	w.send("init", "initialize", map[string]any{"protocolVersion": 2, "info": info})
	result, _ := w.response("init")["result"].(map[string]any)
	acptest.ValidateV2Strict(t, "InitializeResponse", result)
	capabilities, _ := result["capabilities"].(map[string]any)
	session, _ := capabilities["session"].(map[string]any)
	mcp, _ := session["mcp"].(map[string]any)
	if result["protocolVersion"] != 2.0 || mcp["stdio"] == nil || session["prompt"] == nil || session["fork"] != nil || session["delete"] != nil {
		t.Fatalf("initialize result: %v", result)
	}
	if methods, ok := result["authMethods"].([]any); !ok || len(methods) != 0 {
		t.Fatalf("authMethods = %v", result["authMethods"])
	}
	w.send("new", "session/new", map[string]any{"cwd": t.TempDir()})
	if w.response("new")["result"] == nil {
		t.Fatal("session/new after initialize failed")
	}
	w.send("late", "initialize", map[string]any{"protocolVersion": 2, "info": info})
	if code := errorCode(w.response("late")); code != acp.CodeInvalidRequest {
		t.Fatalf("initialize after another request: code %d", code)
	}
	w.expectLog("early", "no-info", "no-name", "no-version", "bad-info", "no-params", "future", "init", "new", "late")
}

func TestV2UnknownAndUnadvertisedMethods(t *testing.T) {
	deleted := 0
	agent := &deletingAgent{versionedAgent: &versionedAgent{model: "one"}, deleted: &deleted}
	p := newV2Peer(t, agent)
	p.initialize(t)
	for _, tt := range []struct {
		method string
		params map[string]any
	}{
		{"session/load", map[string]any{"sessionId": "s", "cwd": t.TempDir()}},
		{"session/set_mode", map[string]any{"sessionId": "s", "modeId": "plan"}},
		{"session/fork", map[string]any{"sessionId": "s", "cwd": t.TempDir()}},
		{"session/delete", map[string]any{"sessionId": "s"}},
		{"session/options", map[string]any{"cwd": t.TempDir()}},
		{"session/set_title", map[string]any{"sessionId": "s", "title": "Example"}},
		{"_example.org/unknown", nil},
	} {
		_, err := p.request(t.Context(), tt.method, tt.params)
		var failure *acp.RequestError
		if !errors.As(err, &failure) || failure.Code != acp.CodeMethodNotFound {
			t.Fatalf("%s: %v", tt.method, err)
		}
	}
	if deleted != 0 {
		t.Fatal("an unadvertised delete reached the agent")
	}
	if code := p.code(t, "session/fork", map[string]any{"sessionId": "missing", "cwd": t.TempDir()}); code != acp.CodeMethodNotFound {
		t.Fatalf("unadvertised fork: code %d", code)
	}
	// Closing is idempotent, also for a session this connection never had.
	for _, id := range []string{"s", "s", "never-opened"} {
		p.call(t, "session/close", map[string]any{"sessionId": id})
	}
	for _, method := range []string{"session/prompt", "session/set_config_option"} {
		params := textPrompt("hello")
		if method == "session/set_config_option" {
			params = map[string]any{"sessionId": "s", "configId": "model", "type": "id", "value": "two"}
		}
		if code := p.code(t, method, params); code != acp.CodeResourceNotFound {
			t.Fatalf("%s on a closed session: code %d", method, code)
		}
	}
	if len(p.snapshot()) != 0 {
		t.Fatalf("updates: %v", p.snapshot())
	}
}

// deletingAgent advertises and implements session deletion when asked to.
type deletingAgent struct {
	*versionedAgent
	advertise bool
	deleted   *int
	closed    atomic.Int32
}

func (a *deletingAgent) Initialize(ctx context.Context, p acp.InitializeRequest) (acp.InitializeResponse, error) {
	response, err := a.versionedAgent.Initialize(ctx, p)
	if a.advertise {
		response.Capabilities.Session.Delete = &acp.Capability{}
	}
	return response, err
}

func (a *deletingAgent) DeleteSession(context.Context, acp.DeleteSessionRequest) (acp.DeleteSessionResponse, error) {
	*a.deleted++
	return acp.DeleteSessionResponse{}, nil
}

func (a *deletingAgent) CloseSession(context.Context, acp.CloseSessionRequest) (acp.CloseSessionResponse, error) {
	a.closed.Add(1)
	return acp.CloseSessionResponse{}, nil
}

func TestV2DeleteEndsTheTurnAndTheSession(t *testing.T) {
	deleted := 0
	agent := &deletingAgent{versionedAgent: &versionedAgent{model: "one"}, advertise: true, deleted: &deleted}
	agent.prompt = func(ctx context.Context, _ acp.PromptRequest) (acp.TurnResult, error) {
		acp.PromptAccepted(ctx, "")
		<-ctx.Done()
		return acp.TurnResult{}, ctx.Err()
	}
	p := newV2Peer(t, agent)
	p.initialize(t)
	p.call(t, "session/prompt", textPrompt("work"))
	acptest.ValidateV2Strict(t, "DeleteSessionResponse", p.call(t, "session/delete", map[string]any{"sessionId": "s"}))
	updates := p.snapshot()
	if last := updates[len(updates)-1]; last["state"] != "idle" || last["stopReason"] != "cancelled" {
		t.Fatalf("delete must end the turn before it is answered: %v", updates)
	}
	if deleted != 1 || agent.closed.Load() != 0 {
		t.Fatalf("deleted %d times, closed %d times", deleted, agent.closed.Load())
	}
	if code := p.code(t, "session/prompt", textPrompt("more")); code != acp.CodeResourceNotFound {
		t.Fatalf("prompt after delete: code %d", code)
	}
}

// A prompt request that is cancelled while it still waits for an earlier
// notification never reaches the session's queue. The prompts after it must
// not wait for it.
func TestV2PromptCancelledBeforeItStartsDoesNotHoldLaterPrompts(t *testing.T) {
	held, gate := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	agent := &versionedAgent{model: "one", prompt: endTurn}
	agent.extension = func(context.Context, string, json.RawMessage) (any, error) {
		close(held)
		<-gate
		return nil, nil
	}
	w := newWireClient(t, agent)
	w.initialize()
	w.send("", "_example.org/hold", nil)
	<-held
	w.send("withdrawn", "session/prompt", textPrompt("never runs"))
	w.send("", "$/cancel_request", map[string]any{"requestId": "withdrawn"})
	if code := errorCode(w.response("withdrawn")); code != acp.CodeRequestCancelled {
		t.Fatalf("cancelled prompt: code %v", code)
	}
	release()
	w.send("next", "session/prompt", textPrompt("runs"))
	result, _ := w.response("next")["result"].(map[string]any)
	if result["messageId"] == nil {
		t.Fatalf("the prompt after a cancelled one was not accepted: %v", w.log)
	}
	w.idle()
	w.expectLog("withdrawn", "user_message", "state_update running", "next", "state_update idle end_turn")
}

func TestV2HeldPromptsRunInArrivalOrder(t *testing.T) {
	gates := map[string]chan struct{}{"a": make(chan struct{}), "b": make(chan struct{}), "c": make(chan struct{})}
	agent := &versionedAgent{model: "one"}
	agent.prompt = func(ctx context.Context, p acp.PromptRequest) (acp.TurnResult, error) {
		text := p.Prompt[0].Text.Text
		acp.PromptAccepted(ctx, text)
		select {
		case <-gates[text]:
		case <-ctx.Done():
			return acp.TurnResult{}, ctx.Err()
		}
		return acp.TurnResult{StopReason: acp.StopReasonEndTurn}, nil
	}
	w := newWireClient(t, agent)
	w.initialize()
	w.send("a", "session/prompt", textPrompt("a"))
	w.response("a")
	// Both are held: neither is answered before its own turn starts.
	w.send("b", "session/prompt", textPrompt("b"))
	w.send("c", "session/prompt", textPrompt("c"))
	for _, id := range []string{"a", "b", "c"} {
		close(gates[id])
		w.idle()
	}
	w.expectLog(
		"user_message", "state_update running", "a", "state_update idle end_turn",
		"user_message", "state_update running", "b", "state_update idle end_turn",
		"user_message", "state_update running", "c", "state_update idle end_turn",
	)
	var accepted []string
	for _, update := range w.updates {
		if update["sessionUpdate"] == "user_message" {
			accepted = append(accepted, messageID(t, update))
			content, _ := update["content"].([]any)
			if block, _ := content[0].(map[string]any); len(content) != 1 || block["text"] != accepted[len(accepted)-1] {
				t.Fatalf("user message does not carry its prompt: %v", update)
			}
		}
	}
	if !slices.Equal(accepted, []string{"a", "b", "c"}) {
		t.Fatalf("accepted prompts: %v", accepted)
	}
}

type steeringAgent struct {
	*versionedAgent
	entered chan string
	release chan struct{}
}

func (a *steeringAgent) SteerSession(ctx context.Context, p acp.PromptRequest) (bool, error) {
	text := p.Prompt[0].Text.Text
	a.entered <- string(p.SessionId) + "/" + text
	if text == "held" {
		select {
		case <-a.release:
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
	return true, nil
}

func TestV2SteeringOrderAndSessionIsolation(t *testing.T) {
	agent := &steeringAgent{versionedAgent: &versionedAgent{model: "one"}, entered: make(chan string, 8), release: make(chan struct{})}
	agent.prompt = func(ctx context.Context, _ acp.PromptRequest) (acp.TurnResult, error) {
		acp.PromptAccepted(ctx, "")
		<-ctx.Done()
		return acp.TurnResult{}, ctx.Err()
	}
	release := sync.OnceFunc(func() { close(agent.release) })
	t.Cleanup(release)
	w := newWireClient(t, agent)
	w.initialize()
	w.send("resume", "session/resume", acp.ResumeSessionRequest{SessionId: "other", Cwd: t.TempDir()})
	w.response("resume")
	w.send("start", "session/prompt", textPrompt("start"))
	w.response("start")
	w.send("other", "session/prompt", acp.PromptRequest{SessionId: "other", Prompt: []acp.ContentBlock{acp.TextBlock("other")}})
	w.response("other")
	// A notification cannot deliver input. Hold the first real request
	// until another session has steered and one queued request is withdrawn.
	w.send("", acp.MethodSessionSteering, textPrompt("notification"))
	w.send("held", acp.MethodSessionSteering, textPrompt("held"))
	select {
	case got := <-agent.entered:
		if got != "s/held" {
			t.Fatalf("unexpected first steer %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("first steer did not start")
	}
	for _, id := range []string{"a", "withdrawn", "b"} {
		w.send(id, acp.MethodSessionSteering, textPrompt(id))
	}
	w.send("independent", acp.MethodSessionSteering, acp.PromptRequest{SessionId: "other", Prompt: []acp.ContentBlock{acp.TextBlock("c")}})
	result, _ := w.response("independent")["result"].(map[string]any)
	if result["outcome"] != "injected" || len(agent.entered) != 1 || <-agent.entered != "other/c" {
		t.Fatalf("steering leaked across sessions or overtook the held request: %v", w.log)
	}
	w.send("", "$/cancel_request", map[string]any{"requestId": "withdrawn"})
	if code := errorCode(w.response("withdrawn")); code != acp.CodeRequestCancelled {
		t.Fatalf("cancelled steer: code %d", code)
	}
	release()
	for range 3 {
		if frame := w.next(); frame["result"] == nil {
			t.Fatalf("unexpected steering response: %v", frame)
		}
	}
	if len(agent.entered) != 2 || <-agent.entered != "s/a" || <-agent.entered != "s/b" {
		t.Fatalf("corrections delivered out of order: %v", w.log)
	}
	for _, id := range []acp.SessionId{"s", "other"} {
		w.send("", "session/cancel", acp.CancelNotification{SessionId: id})
		w.idle()
	}
}

// A backend that does not say when it took the prompt has it accepted by its
// first output: the prompt is answered before that output is sent.
func TestV2FirstOutputAcceptsThePrompt(t *testing.T) {
	agent := &versionedAgent{model: "one"}
	agent.prompt = func(ctx context.Context, p acp.PromptRequest) (acp.TurnResult, error) {
		err := agent.conn.SessionUpdate(ctx, acp.SessionNotification{SessionId: p.SessionId, Update: acp.UpdateAgentMessageText("answer")})
		return acp.TurnResult{StopReason: acp.StopReasonEndTurn}, err
	}
	w := newWireClient(t, agent)
	w.initialize()
	w.send("p", "session/prompt", textPrompt("question"))
	result, _ := w.response("p")["result"].(map[string]any)
	acptest.ValidateV2Strict(t, "PromptResponse", result)
	w.idle()
	w.expectLog("user_message", "state_update running", "p", "agent_message", "agent_message_chunk", "state_update idle end_turn")
	if id := messageID(t, w.updates[0]); id != result["messageId"] || uuid.Validate(id) != nil {
		t.Fatalf("prompt answered with %v, user message is %q", result, id)
	}
}

func TestV2TurnEndCarriesStopReasonAndUsage(t *testing.T) {
	agent := &versionedAgent{model: "one"}
	cached := int64(4)
	agent.prompt = func(context.Context, acp.PromptRequest) (acp.TurnResult, error) {
		return acp.TurnResult{StopReason: acp.StopReasonMaxTokens, Usage: &acp.Usage{TotalTokens: 34, InputTokens: 10, OutputTokens: 20, CachedReadTokens: &cached}}, nil
	}
	w := newWireClient(t, agent)
	w.initialize()
	w.send("p", "session/prompt", textPrompt("question"))
	idle := w.idle()
	// A turn without output is accepted when it ends.
	w.expectLog("user_message", "state_update running", "p", "token_usage", "usage_update", "state_update idle max_tokens")
	for _, usage := range []any{w.updates[2]["usage"], w.updates[3]["cumulativeUsage"]} {
		counts := usage.(map[string]any)
		if counts["totalTokens"] != 34.0 || counts["inputTokens"] != 14.0 || counts["outputTokens"] != 20.0 || counts["cachedReadTokens"] != 4.0 {
			t.Fatalf("usage = %v", counts)
		}
	}
	if _, legacy := idle["usage"]; legacy {
		t.Fatalf("obsolete turn usage on idle = %v", idle)
	}
	if _, failed := idle["error"]; failed {
		t.Fatalf("idle = %v", idle)
	}
}

func TestV2TurnErrorBeforeAndAfterAcceptance(t *testing.T) {
	agent := &versionedAgent{model: "one"}
	agent.prompt = func(ctx context.Context, p acp.PromptRequest) (acp.TurnResult, error) {
		switch p.Prompt[0].Text.Text {
		case "refused":
			return acp.TurnResult{}, acp.NewAuthRequired(map[string]any{"hint": "log in"})
		case "broken":
			acp.PromptAccepted(ctx, "")
			return acp.TurnResult{}, errors.New("backend broke")
		default:
			acp.PromptAccepted(ctx, "")
			return acp.TurnResult{StopReason: acp.StopReasonRefusal}, &acp.RequestError{Code: 4711, Message: "quota", Data: json.RawMessage(`{"left":0}`)}
		}
	}
	w := newWireClient(t, agent)
	w.initialize()

	// A prompt the backend never took fails its request and leaves no trace.
	w.send("refused", "session/prompt", textPrompt("refused"))
	refused := w.response("refused")
	if failure, _ := refused["error"].(map[string]any); errorCode(refused) != acp.CodeAuthRequired || failure["data"].(map[string]any)["hint"] != "log in" {
		t.Fatalf("refused prompt: %v", refused)
	}
	w.expectLog("refused")

	// One it took succeeds, and the turn ends with the error.
	w.send("broken", "session/prompt", textPrompt("broken"))
	idle := w.idle()
	if failure, _ := idle["error"].(map[string]any); failure["code"] != float64(acp.CodeInternalError) || failure["message"] != "backend broke" {
		t.Fatalf("idle = %v", idle)
	}
	w.send("quota", "session/prompt", textPrompt("quota"))
	idle = w.idle()
	if failure, _ := idle["error"].(map[string]any); failure["code"] != 4711.0 || failure["message"] != "quota" || failure["data"].(map[string]any)["left"] != 0.0 {
		t.Fatalf("idle = %v", idle)
	}
	w.expectLog("refused",
		"user_message", "state_update running", "broken", "state_update idle error",
		"user_message", "state_update running", "quota", "state_update idle error")
}

func TestV2CloseBeforeAcceptanceReportsCancellationOnBackendExit(t *testing.T) {
	entered := make(chan struct{})
	agent := &versionedAgent{model: "one"}
	agent.prompt = func(ctx context.Context, _ acp.PromptRequest) (acp.TurnResult, error) {
		close(entered)
		<-ctx.Done()
		return acp.TurnResult{}, errors.New("process exited unexpectedly")
	}
	w := newWireClient(t, agent)
	w.initialize()
	w.send("p", "session/prompt", textPrompt("work"))
	select {
	case <-entered:
	case <-deadline(t).Done():
		t.Fatal("prompt never reached the backend")
	}
	w.send("close", "session/close", map[string]string{"sessionId": "s"})
	for range 2 {
		frame := w.next()
		switch frame["id"] {
		case "p":
			if e, _ := frame["error"].(map[string]any); e["code"] != -32800.0 {
				t.Fatalf("prompt response = %v", frame)
			}
		case "close":
			if frame["error"] != nil {
				t.Fatal(frame)
			}
		default:
			t.Fatal(frame)
		}
	}
}

// A cancelled turn ends as cancelled, whatever its backend reports.
func TestV2CancelledTurnEndsAsCancelled(t *testing.T) {
	for name, result := range map[string]func(context.Context) (acp.TurnResult, error){
		"context error": func(ctx context.Context) (acp.TurnResult, error) { return acp.TurnResult{}, ctx.Err() },
		"other error":   func(context.Context) (acp.TurnResult, error) { return acp.TurnResult{}, errors.New("killed") },
		"end of turn": func(context.Context) (acp.TurnResult, error) {
			return acp.TurnResult{StopReason: acp.StopReasonEndTurn}, nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			agent := &versionedAgent{model: "one"}
			agent.prompt = func(ctx context.Context, _ acp.PromptRequest) (acp.TurnResult, error) {
				acp.PromptAccepted(ctx, "")
				<-ctx.Done()
				return result(ctx)
			}
			w := newWireClient(t, agent)
			w.initialize()
			// Nothing runs yet, so this cancels nothing, now or later.
			w.send("", "session/cancel", map[string]any{"sessionId": "s"})
			w.send("p", "session/prompt", textPrompt("work"))
			w.response("p")
			w.send("", "session/cancel", map[string]any{"sessionId": "s"})
			if idle := w.idle(); idle["error"] != nil {
				t.Fatalf("idle = %v", idle)
			}
			w.expectLog("user_message", "state_update running", "p", "state_update idle cancelled")
		})
	}
}

func TestV2MessageIDs(t *testing.T) {
	agent := &versionedAgent{model: "one"}
	agent.prompt = func(ctx context.Context, p acp.PromptRequest) (acp.TurnResult, error) {
		fixed := acp.UpdateAgentMessageText("with an ID")
		fixed.AgentMessageChunk.MessageId = "fixed"
		for _, update := range []acp.SessionUpdate{
			acp.UpdateAgentThoughtText("thinking"),
			acp.UpdateAgentThoughtText(" more"),
			acp.UpdateAgentMessageText("before"),
			acp.StartToolCall("tool", "Tool"),
			acp.UpdateAgentMessageText("after"),
			fixed,
			fixed,
			acp.UpdateAgentMessageText(" continues"),
		} {
			if err := agent.conn.SessionUpdate(ctx, acp.SessionNotification{SessionId: p.SessionId, Update: update}); err != nil {
				return acp.TurnResult{}, err
			}
		}
		if fixed.AgentMessageChunk.MessageId != "fixed" {
			t.Error("the connection changed the update it was given")
		}
		return acp.TurnResult{StopReason: acp.StopReasonEndTurn}, nil
	}
	w := newWireClient(t, agent)
	w.initialize()
	w.send("one", "session/prompt", textPrompt("first"))
	w.idle()
	w.expectLog("user_message", "state_update running", "one",
		"agent_thought", "agent_thought_chunk", "agent_thought_chunk",
		"agent_message", "agent_message_chunk",
		"tool_call_update",
		"agent_message", "agent_message_chunk",
		"agent_message", "agent_message_chunk", "agent_message_chunk", "agent_message_chunk",
		"state_update idle end_turn")
	u := w.updates
	thought, before, after := messageID(t, u[2]), messageID(t, u[5]), messageID(t, u[8])
	for _, id := range []string{thought, before, after} {
		if uuid.Validate(id) != nil {
			t.Fatalf("generated message ID %q is not a UUID", id)
		}
	}
	if thought == before || before == after || thought == after {
		t.Fatalf("messages share an ID: %q %q %q", thought, before, after)
	}
	for i, want := range map[int]string{3: thought, 4: thought, 6: before, 9: after, 10: "fixed", 11: "fixed", 12: "fixed", 13: "fixed"} {
		if got := messageID(t, u[i]); got != want {
			t.Fatalf("update %d (%v) has message ID %q, want %q", i, u[i]["sessionUpdate"], got, want)
		}
	}
	// A message is created empty, with no metadata, before its first chunk.
	for _, i := range []int{2, 5, 8, 10} {
		content, _ := u[i]["content"].([]any)
		if meta, reset := u[i]["_meta"]; content == nil || len(content) != 0 || !reset || meta != nil {
			t.Fatalf("message %d = %v", i, u[i])
		}
	}

	// The next turn starts new messages.
	first := len(w.updates)
	w.send("two", "session/prompt", textPrompt("second"))
	w.idle()
	next := w.updates[first:]
	if id := messageID(t, next[2]); slices.Contains([]string{thought, before, after, "fixed"}, id) || next[2]["sessionUpdate"] != "agent_thought" {
		t.Fatalf("second turn continues a message of the first: %v", next[2])
	}
	if next[10]["sessionUpdate"] != "agent_message_chunk" || messageID(t, next[10]) != "fixed" || next[9]["sessionUpdate"] != "agent_message_chunk" {
		t.Fatalf("a message that exists was created again: %v", next[8:])
	}
}

// Replayed messages keep their IDs from one resume to the next, so a client
// that still holds them replaces them instead of adding copies.
func TestV2ReplayedMessagesKeepTheirIDs(t *testing.T) {
	a := &versionedAgent{model: "one"}
	a.replay = func(ctx context.Context, p acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
		for _, update := range []acp.SessionUpdate{
			acp.UpdateUserMessageText("question"),
			acp.UpdateAgentThoughtText("hm"),
			acp.UpdateAgentMessageText("ans"),
			acp.UpdateAgentMessageText("wer"),
			acp.UpdateUserMessageText("thanks"),
		} {
			if err := a.conn.SessionUpdate(ctx, acp.SessionNotification{SessionId: p.SessionId, Update: update}); err != nil {
				return acp.ResumeSessionResponse{}, err
			}
		}
		return acp.ResumeSessionResponse{}, nil
	}
	p := newV2Peer(t, a)
	p.initialize(t)
	var runs [][]string
	for range 2 {
		before := len(p.snapshot())
		p.call(t, "session/resume", map[string]any{"sessionId": "s", "cwd": t.TempDir(), "replayFrom": map[string]any{"type": "start"}})
		var kinds, ids []string
		for _, update := range p.snapshot()[before:] {
			kinds = append(kinds, update["sessionUpdate"].(string))
			if id, ok := update["messageId"].(string); ok {
				ids = append(ids, id)
			}
		}
		want := []string{"user_message", "user_message_chunk", "agent_thought", "agent_thought_chunk", "agent_message", "agent_message_chunk", "agent_message_chunk",
			"user_message", "user_message_chunk", "replay_complete", "session_info_update", "state_update"}
		if !slices.Equal(kinds, want) {
			t.Fatalf("replay = %v", kinds)
		}
		if ids[0] != ids[1] || ids[2] != ids[3] || ids[4] != ids[5] || ids[4] != ids[6] || ids[7] != ids[8] || len(slices.Compact(slices.Sorted(slices.Values(ids)))) != 4 {
			t.Fatalf("message IDs = %v", ids)
		}
		runs = append(runs, ids)
	}
	if !slices.Equal(runs[0], runs[1]) {
		t.Fatalf("message IDs changed between replays:\n%v\n%v", runs[0], runs[1])
	}
}

func TestV2PermissionRequestsFollowTheToolCallAndTheSessionState(t *testing.T) {
	a := &versionedAgent{model: "one"}
	options := []acp.PermissionOption{
		{OptionId: "allow", Name: "Allow", Kind: acp.PermissionOptionKindAllowOnce},
		{OptionId: "reject", Name: "Reject", Kind: acp.PermissionOptionKindRejectOnce},
	}
	call := acp.ToolCallUpdate{
		ToolCallId: "write",
		Title:      acp.PatchSet("Write notes.txt"),
		Status:     acp.PatchSet(acp.ToolCallStatusPending),
		Locations:  acp.PatchSet([]acp.ToolCallLocation{{Path: "notes.txt"}}),
		Content:    acp.PatchSet([]acp.ToolCallContent{acp.ToolDiffContent("notes.txt", "new")}),
	}
	outcomes := make(chan acp.RequestPermissionOutcome, 3)
	a.prompt = func(ctx context.Context, _ acp.PromptRequest) (acp.TurnResult, error) {
		acp.PromptAccepted(ctx, "")
		for _, request := range []acp.RequestPermissionRequest{
			{SessionId: "s", Subject: acp.ToolCallSubject(call), Options: options, Meta: acp.Meta{"example.org/origin": "test", "reserved": true}},
			{SessionId: "s", Options: options},
			{SessionId: "s", Title: "Run it?", Options: options[:1]},
		} {
			response, err := a.conn.RequestPermission(ctx, request)
			if err != nil {
				return acp.TurnResult{}, err
			}
			outcomes <- response.Outcome
		}
		return acp.TurnResult{StopReason: acp.StopReasonEndTurn}, nil
	}
	p := newV2Peer(t, a)
	var mu sync.Mutex
	var requests []map[string]any
	p.interaction = func(_ context.Context, method string, params map[string]any) (any, error) {
		if method != acp.MethodSessionRequestPermission {
			t.Errorf("unexpected request %s", method)
		}
		mu.Lock()
		defer mu.Unlock()
		requests = append(requests, params)
		if len(requests) == 1 {
			return map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": "allow"}}, nil
		}
		// The user closed the dialog without choosing.
		return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, nil
	}
	p.initialize(t)
	cwd := t.TempDir()
	p.call(t, "session/resume", map[string]any{"sessionId": "s", "cwd": cwd})
	before := len(p.snapshot())
	p.call(t, "session/prompt", textPrompt("write"))
	updates := p.awaitIdle(t, 1)[before:]

	var states []string
	for _, update := range updates[1:] {
		states = append(states, update["state"].(string))
	}
	if want := []string{"running", "requires_action", "running", "requires_action", "running", "requires_action", "running", "idle"}; !slices.Equal(states, want) {
		t.Fatalf("states = %v", states)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 3 {
		t.Fatalf("requests = %v", requests)
	}
	first := requests[0]
	subject, _ := first["subject"].(map[string]any)
	tool, _ := subject["toolCall"].(map[string]any)
	location := tool["locations"].([]any)[0].(map[string]any)
	change := tool["content"].([]any)[0].(map[string]any)["changes"].([]any)[0].(map[string]any)
	path := filepath.Join(cwd, "notes.txt")
	// The request takes the tool call's title, and does not set its status:
	// asking does not change what the tool call is doing.
	if _, status := tool["status"]; status || first["title"] != "Write notes.txt" || subject["type"] != "tool_call" || tool["toolCallId"] != "write" || location["path"] != path || change["path"] != path {
		t.Fatalf("tool call permission = %v", first)
	}
	if meta, _ := first["_meta"].(map[string]any); len(meta) != 1 || meta["example.org/origin"] != "test" {
		t.Fatalf("permission metadata = %v", first["_meta"])
	}
	if status, _ := call.Status.Value(); status != acp.ToolCallStatusPending {
		t.Fatal("the connection changed the request it was given")
	}
	if _, subject := requests[1]["subject"]; subject || requests[1]["title"] != "Allow this action?" || requests[2]["title"] != "Run it?" {
		t.Fatalf("plain permissions = %v", requests[1:])
	}

	if outcome := <-outcomes; outcome.Selected == nil || outcome.Selected.OptionId != "allow" {
		t.Fatalf("selected outcome = %+v", outcome)
	}
	// A dismissed dialog refuses the action, when the agent offered a refusal.
	if outcome := <-outcomes; outcome.Selected == nil || outcome.Selected.OptionId != "reject" {
		t.Fatalf("dismissed outcome = %+v", outcome)
	}
	if outcome := <-outcomes; outcome.Cancelled == nil {
		t.Fatalf("dismissed outcome without a refusal = %+v", outcome)
	}
}

func TestV2CancelWithdrawsThePendingPermissionRequest(t *testing.T) {
	agent := &versionedAgent{model: "one"}
	failed := make(chan error, 1)
	agent.prompt = func(ctx context.Context, _ acp.PromptRequest) (acp.TurnResult, error) {
		acp.PromptAccepted(ctx, "")
		_, err := agent.conn.RequestPermission(ctx, acp.RequestPermissionRequest{SessionId: "s", Title: "Proceed?",
			Options: []acp.PermissionOption{{OptionId: "reject", Name: "Reject", Kind: acp.PermissionOptionKindRejectOnce}}})
		failed <- err
		return acp.TurnResult{}, err
	}
	w := newWireClient(t, agent)
	w.initialize()
	w.send("p", "session/prompt", textPrompt("ask"))
	request := w.request(acp.MethodSessionRequestPermission)
	acptest.ValidateV2Strict(t, "RequestPermissionRequest", request["params"])
	w.send("", "session/cancel", map[string]any{"sessionId": "s"})

	// The agent withdraws the request before reporting idle.
	var cancelled any
	var idle map[string]any
	for cancelled == nil || idle == nil {
		frame := w.next()
		params, _ := frame["params"].(map[string]any)
		switch frame["method"] {
		case "$/cancel_request":
			cancelled = params["requestId"]
		case acp.MethodSessionUpdate:
			idle, _ = params["update"].(map[string]any)
		}
	}
	if cancelled != request["id"] || idle["state"] != "idle" || idle["stopReason"] != "cancelled" {
		t.Fatalf("cancelled request %v of %v, then %v", cancelled, request["id"], idle)
	}
	if !slices.Contains(w.log, "p") {
		w.response("p")
	}
	answered := slices.Index(w.log, "p")
	w.log = slices.Delete(w.log, answered, answered+1)
	w.expectLog("user_message", "state_update running", "state_update requires_action", "session/request_permission", "$/cancel_request", "state_update idle cancelled")
	if err := <-failed; !errors.Is(err, context.Canceled) {
		t.Fatalf("permission after cancel = %v", err)
	}
}

func TestFailedReplayReleasesLiveTrafficAfterErrorOnlyIfActive(t *testing.T) {
	for _, active := range []bool{true, false} {
		name := "inactive"
		if active {
			name = "active"
		}
		t.Run(name, func(t *testing.T) {
			a := &versionedAgent{model: "one"}
			a.replay = func(ctx context.Context, r acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
				// Replay got as far as a terminal tool state before failing.
				err := acp.Notify(ctx, a.conn, r.SessionId, acp.StartToolCall("job", "Old job", acp.WithStartStatus(acp.ToolCallStatusCompleted)))
				if err != nil {
					return acp.ResumeSessionResponse{}, err
				}
				for _, u := range []acp.SessionUpdate{
					acp.UpdateNotice(acp.NoticeSeverityInfo, "Live notice", ""),
					acp.StartToolCall("job", "Live job", acp.WithStartStatus(acp.ToolCallStatusInProgress)),
					acp.UpdateAgentMessageText("one"), acp.UpdateAgentMessageText("two"),
				} {
					if err := acp.Notify(t.Context(), a.conn, r.SessionId, u); err != nil {
						return acp.ResumeSessionResponse{}, err
					}
				}
				return acp.ResumeSessionResponse{}, errors.New("truncated transcript")
			}
			w := newWireClient(t, a)
			w.initialize()
			id := "s"
			if !active {
				id = "other"
			}
			w.send("resume", acp.MethodSessionResume, map[string]any{"sessionId": id, "cwd": t.TempDir(), "replayFrom": map[string]any{"type": "start"}})
			if code := errorCode(w.response("resume")); code != acp.CodeInternalError {
				t.Fatalf("resume returned %d", code)
			}
			w.expectLog("tool_call_update", "resume")
			if active {
				for range 5 {
					w.next()
				}
				w.expectLog("tool_call_update", "resume", "notice", "tool_call_update", "agent_message", "agent_message_chunk", "agent_message_chunk")
				if w.updates[2]["status"] != "in_progress" || w.updates[4]["messageId"] != w.updates[5]["messageId"] {
					t.Fatalf("live state changed by failed replay: %v", w.updates)
				}
			} else {
				prompt := textPrompt("not active")
				prompt["sessionId"] = id
				w.send("prompt", acp.MethodSessionPrompt, prompt)
				if code := errorCode(w.response("prompt")); code != acp.CodeResourceNotFound {
					t.Fatalf("prompt returned %d", code)
				}
				w.expectLog("tool_call_update", "resume", "prompt")
			}
		})
	}
}

func TestV2ElicitationInATurnWaitsInRequiresAction(t *testing.T) {
	agent := &versionedAgent{model: "one"}
	answers := make(chan acp.CreateElicitationResponse, 2)
	agent.prompt = func(ctx context.Context, _ acp.PromptRequest) (acp.TurnResult, error) {
		acp.PromptAccepted(ctx, "")
		for _, ctx := range []context.Context{ctx, acp.WithBackgroundInteraction(ctx)} {
			answer, err := agent.conn.CreateElicitation(ctx, emptyForm("Name?"))
			if err != nil {
				return acp.TurnResult{}, err
			}
			answers <- answer
		}
		return acp.TurnResult{StopReason: acp.StopReasonEndTurn}, nil
	}
	w := newWireClient(t, agent)
	w.initialize()
	w.send("p", "session/prompt", textPrompt("ask"))
	request := w.request(acp.MethodElicitationCreate)
	acptest.ValidateV2Strict(t, "CreateElicitationRequest", request["params"])
	w.reply(request["id"], map[string]any{"action": "accept", "content": map[string]any{"name": "Ada", "age": 36, "tags": []string{"a"}}})
	// A background question leaves the turn running.
	request = w.request(acp.MethodElicitationCreate)
	w.reply(request["id"], map[string]any{"action": "decline"})
	w.idle()
	w.expectLogBeside("p", "user_message", "state_update running",
		"state_update requires_action", "elicitation/create", "state_update running",
		"elicitation/create", "state_update idle end_turn")
	first, second := <-answers, <-answers
	if first.Accept == nil || *first.Accept.Content["name"].String != "Ada" || *first.Accept.Content["age"].Integer != 36 || len(*first.Accept.Content["tags"].StringArray) != 1 {
		t.Fatalf("accepted answer = %+v", first)
	}
	if second.Decline == nil {
		t.Fatalf("declined answer = %+v", second)
	}
}

func TestV2MetaKeepsOnlyNamespacedKeys(t *testing.T) {
	a := &versionedAgent{model: "one"}
	p := newV2Peer(t, a)
	p.initialize(t)
	chunk := acp.UpdateAgentMessageText("text")
	chunk.AgentMessageChunk.Meta = acp.Meta{"plain": true, "nodot/name": 1, "example.org/": 2, "example.org": 3, "example.org/trace": "kept"}
	chunk.AgentMessageChunk.Content.Text.Meta = acp.Meta{"plain": true}
	description := "details"
	for _, update := range []acp.SessionUpdate{
		chunk,
		{Notice: &acp.Notice{Severity: acp.NoticeSeverityWarning, Title: "Careful", Description: &description, Meta: acp.Meta{"reserved": 1}}},
		{SessionInfoUpdate: &acp.SessionInfoUpdate{Title: acp.PatchSet("Title"), Meta: acp.PatchSet(acp.Meta{"example.org/stale": nil, "reserved": 1})}},
		acp.UpdatePlan(acp.PlanEntry{Content: "step", Priority: acp.PlanEntryPriorityHigh, Status: acp.PlanEntryStatusPending, Meta: acp.Meta{"com.example/step": 1.5, "step": 2}}),
	} {
		if err := a.conn.SessionUpdate(t.Context(), acp.SessionNotification{SessionId: "s", Update: update}); err != nil {
			t.Fatal(err)
		}
	}
	if len(chunk.AgentMessageChunk.Meta) != 5 || len(chunk.AgentMessageChunk.Content.Text.Meta) != 1 {
		t.Fatal("the connection changed the update it was given")
	}
	p.call(t, "session/list", map[string]any{})
	updates := p.snapshot()
	if len(updates) != 5 {
		t.Fatalf("updates = %v", updates)
	}
	text, notice, info, plan := updates[1], updates[2], updates[3], updates[4]
	if meta, _ := text["_meta"].(map[string]any); len(meta) != 1 || meta["example.org/trace"] != "kept" {
		t.Fatalf("chunk metadata = %v", text["_meta"])
	}
	if _, kept := text["content"].(map[string]any)["_meta"]; kept {
		t.Fatalf("content metadata = %v", text["content"])
	}
	if _, kept := notice["_meta"]; kept || notice["title"] != "Careful" || notice["description"] != "details" {
		t.Fatalf("notice = %v", notice)
	}
	// In a patch, a namespaced key set to null removes the stored value.
	if meta, _ := info["_meta"].(map[string]any); len(meta) != 1 || info["title"] != "Title" {
		t.Fatalf("session info = %v", info)
	} else if value, removal := meta["example.org/stale"]; !removal || value != nil {
		t.Fatalf("session info metadata = %v", meta)
	}
	entry := plan["plan"].(map[string]any)["entries"].([]any)[0].(map[string]any)
	if meta, _ := entry["_meta"].(map[string]any); len(meta) != 1 || meta["com.example/step"] != 1.5 {
		t.Fatalf("plan entry = %v", entry)
	}
}

// Updates an agent sends while it sets a session up reach the client after
// the response that tells it the session exists.
func TestV2UpdatesDuringSetupFollowTheResponse(t *testing.T) {
	agent := &versionedAgent{model: "one"}
	agent.create = func(ctx context.Context, _ acp.NewSessionRequest) (acp.NewSessionResponse, error) {
		for _, update := range []acp.SessionUpdate{
			acp.UpdateAvailableCommands([]acp.AvailableCommand{{Name: "review", Description: "Review the changes"}}),
			{Notice: &acp.Notice{Severity: acp.NoticeSeverityInfo, Title: "Indexing"}},
			{SessionInfoUpdate: &acp.SessionInfoUpdate{Title: acp.PatchSet("Fresh")}},
		} {
			if err := agent.conn.SessionUpdate(ctx, acp.SessionNotification{SessionId: "s", Update: update}); err != nil {
				return acp.NewSessionResponse{}, err
			}
		}
		return acp.NewSessionResponse{SessionId: "s"}, nil
	}
	w := newWireClient(t, agent)
	w.send("init", "initialize", map[string]any{"protocolVersion": 2, "info": map[string]any{"name": "test", "version": "1"}})
	w.response("init")
	cwd := t.TempDir()
	w.send("new", "session/new", map[string]any{"cwd": cwd})
	result, _ := w.response("new")["result"].(map[string]any)
	acptest.ValidateV2Strict(t, "NewSessionResponse", result)
	// The commands the agent reported are part of the response.
	commands, _ := result["availableCommands"].([]any)
	if options, ok := result["configOptions"].([]any); !ok || len(options) != 0 || len(commands) != 1 || commands[0].(map[string]any)["name"] != "review" || commands[0].(map[string]any)["type"] != "command" {
		t.Fatalf("session/new = %v", result)
	}
	w.request(acp.MethodSessionUpdate)
	w.request(acp.MethodSessionUpdate)
	w.expectLog("init", "new", "notice", "session_info_update")

	// Resuming the idle session with the same workspace reports its state.
	w.log, w.updates = nil, nil
	w.send("resume", "session/resume", map[string]any{"sessionId": "s", "cwd": cwd})
	resumed, _ := w.response("resume")["result"].(map[string]any)
	acptest.ValidateV2Strict(t, "ResumeSessionResponse", resumed)
	w.expectLog("session_info_update", "state_update idle", "resume")
	if w.updates[0]["title"] != "Fresh" {
		t.Fatalf("session info = %v", w.updates[0])
	}
	if _, ended := w.updates[1]["stopReason"]; ended {
		t.Fatalf("state = %v", w.updates[1])
	}
}

func TestV2ResumeDuringATurnReportsItsState(t *testing.T) {
	var resumes atomic.Int32
	a := &versionedAgent{model: "one"}
	a.resume = func(context.Context, acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
		resumes.Add(1)
		return acp.ResumeSessionResponse{}, nil
	}
	asked, answer := make(chan struct{}), make(chan struct{})
	a.prompt = func(ctx context.Context, _ acp.PromptRequest) (acp.TurnResult, error) {
		acp.PromptAccepted(ctx, "")
		_, err := a.conn.CreateElicitation(ctx, emptyForm("Continue?"))
		return acp.TurnResult{StopReason: acp.StopReasonEndTurn}, err
	}
	p := newV2Peer(t, a)
	p.interaction = func(ctx context.Context, _ string, _ map[string]any) (any, error) {
		close(asked)
		select {
		case <-answer:
		case <-ctx.Done():
		}
		return map[string]any{"action": "cancel"}, nil
	}
	p.call(t, "initialize", map[string]any{"protocolVersion": 2, "info": map[string]any{"name": "test", "version": "1"}})
	cwd := t.TempDir()
	p.call(t, "session/new", map[string]any{"cwd": cwd})
	p.call(t, "session/prompt", textPrompt("work"))
	<-asked
	before := len(p.snapshot())
	p.call(t, "session/resume", map[string]any{"sessionId": "s", "cwd": cwd})
	snapshot := p.snapshot()[before:]
	if len(snapshot) != 2 || snapshot[0]["sessionUpdate"] != "session_info_update" || snapshot[1]["state"] != "requires_action" {
		t.Fatalf("snapshot of a waiting turn = %v", snapshot)
	}
	close(answer)
	p.awaitIdle(t, 1)
	if resumes.Load() != 0 {
		t.Fatal("resuming an active session with the same workspace reloaded it")
	}
}

// Lenient decoding of requests: a _meta that is not an object counts as left
// out, and an embedded resource has to carry its content.
func TestV2PromptRequestDecoding(t *testing.T) {
	agent := &versionedAgent{model: "one", capabilities: acp.SessionCapabilities{Prompt: &acp.PromptCapabilities{EmbeddedContext: &acp.Capability{}}}}
	var metas []acp.Meta
	agent.prompt = func(_ context.Context, p acp.PromptRequest) (acp.TurnResult, error) {
		metas = append(metas, p.Meta)
		return acp.TurnResult{StopReason: acp.StopReasonEndTurn}, nil
	}
	w := newWireClient(t, agent)
	w.initialize()
	text := map[string]any{"type": "text", "text": "hi"}
	resource := func(content map[string]any) map[string]any {
		return map[string]any{"sessionId": "s", "prompt": []any{map[string]any{"type": "resource", "resource": content}}}
	}
	for id, params := range map[string]map[string]any{
		"no-content": resource(map[string]any{"uri": "file:///a.txt"}),
		"no-uri-map": {"sessionId": "s", "prompt": []any{map[string]any{"type": "resource", "resource": "file:///a.txt"}}},
		"bad-text":   resource(map[string]any{"uri": "file:///a.txt", "text": 7}),
		"bad-prompt": {"sessionId": "s", "prompt": "hi", "_meta": "not an object"},
	} {
		w.send(id, "session/prompt", params)
		if code := errorCode(w.response(id)); code != acp.CodeInvalidParams {
			t.Fatalf("%s: code %d", id, code)
		}
	}
	if len(w.updates) != 0 || len(metas) != 0 {
		t.Fatalf("a malformed prompt was accepted: %v", w.log)
	}
	accepted := []struct {
		id     string
		params map[string]any
	}{
		{"text-resource", resource(map[string]any{"uri": "file:///a.txt", "text": "content"})},
		{"blob-resource", resource(map[string]any{"uri": "file:///a.bin", "blob": "AA=="})},
		{"meta-string", map[string]any{"sessionId": "s", "prompt": []any{text}, "_meta": "not an object"}},
		{"meta-array", map[string]any{"sessionId": "s", "prompt": []any{text}, "_meta": []any{1}}},
		{"meta-number", map[string]any{"sessionId": "s", "prompt": []any{text}, "_meta": 7}},
		{"meta-null", map[string]any{"sessionId": "s", "prompt": []any{text}, "_meta": nil}},
		{"meta-object", map[string]any{"sessionId": "s", "prompt": []any{text}, "_meta": map[string]any{"example.org/id": "kept"}}},
	}
	for _, tt := range accepted {
		w.send(tt.id, "session/prompt", tt.params)
		if result, _ := w.response(tt.id)["result"].(map[string]any); result["messageId"] == nil {
			t.Fatalf("%s was not accepted: %v", tt.id, w.log)
		}
		w.idle()
	}
	if len(metas) != len(accepted) {
		t.Fatalf("%d of %d prompts reached the agent", len(metas), len(accepted))
	}
	for i, meta := range metas[:len(metas)-1] {
		if len(meta) != 0 {
			t.Fatalf("%s: metadata = %v", accepted[i].id, meta)
		}
	}
	if meta := metas[len(metas)-1]; meta["example.org/id"] != "kept" {
		t.Fatalf("object metadata = %v", meta)
	}
}

// A session's first updates must not wait behind the response that created
// it once that response is written: a prompt sent right after session/new
// is answered after its own user message and state, not before.
func TestV2UpdatesRightAfterSetupKeepTheirPlace(t *testing.T) {
	for range 100 {
		agent := &versionedAgent{model: "one"}
		agent.prompt = func(ctx context.Context, p acp.PromptRequest) (acp.TurnResult, error) {
			acp.PromptAccepted(ctx, "")
			_, err := agent.conn.CreateElicitation(ctx, emptyForm("Continue?"))
			return acp.TurnResult{StopReason: acp.StopReasonEndTurn}, err
		}
		w := newWireClient(t, agent)
		w.initialize()
		w.send("p", "session/prompt", textPrompt("go"))
		request := w.request(acp.MethodElicitationCreate)
		if !slices.Contains(w.log, "p") {
			w.response("p")
		}
		w.reply(request["id"], map[string]any{"action": "cancel"})
		w.idle()
		answered := w.expectLogBeside("p", "user_message", "state_update running", "state_update requires_action", "elicitation/create", "state_update running", "state_update idle end_turn")
		if answered < 2 {
			t.Fatalf("the prompt was answered before its user message and state: place %d", answered)
		}
		_ = w.conn.Close()
	}
}

// Metadata is an object. A request that carries anything else there is
// handled as if it carried none, whatever the request.
func TestV2MetadataThatIsNoObjectCountsAsLeftOut(t *testing.T) {
	agent := &versionedAgent{model: "one", prompt: endTurn}
	var created, resumed, forked []acp.Meta
	agent.create = func(_ context.Context, p acp.NewSessionRequest) (acp.NewSessionResponse, error) {
		created = append(created, p.Meta)
		return acp.NewSessionResponse{SessionId: "s", ConfigOptions: agent.options()}, nil
	}
	agent.replay = func(_ context.Context, p acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
		resumed = append(resumed, p.Meta)
		return acp.ResumeSessionResponse{ConfigOptions: agent.options()}, nil
	}
	agent.fork = func(_ context.Context, p acp.ForkSessionRequest) (acp.ForkSessionResponse, error) {
		forked = append(forked, p.Meta)
		return acp.ForkSessionResponse{SessionId: "fork"}, nil
	}
	p := newV2Peer(t, agent)
	cwd := t.TempDir()
	info := map[string]any{"name": "client", "version": "1"}

	// A request that is malformed besides stays malformed.
	if code := p.code(t, "initialize", map[string]any{"protocolVersion": 2, "info": "client", "_meta": "text"}); code != acp.CodeInvalidParams {
		t.Fatalf("malformed initialize: code %d", code)
	}
	p.call(t, "initialize", map[string]any{"protocolVersion": 2, "info": info, "_meta": "text"})
	if code := p.code(t, "session/new", map[string]any{"cwd": 7, "_meta": "text"}); code != acp.CodeInvalidParams {
		t.Fatalf("malformed session/new: code %d", code)
	}

	values := []any{"text", []any{1}, 7, true}
	for _, meta := range values {
		p.call(t, "session/new", map[string]any{"cwd": cwd, "_meta": meta})
		p.call(t, "session/resume", map[string]any{"sessionId": "s", "cwd": cwd, "replayFrom": map[string]any{"type": "start"}, "_meta": meta})
		p.call(t, "session/fork", map[string]any{"sessionId": "s", "cwd": cwd, "_meta": meta})
		p.call(t, "session/set_config_option", map[string]any{"type": "id", "sessionId": "s", "configId": "model", "value": "two", "_meta": meta})
		p.call(t, "session/list", map[string]any{"_meta": meta})
		p.call(t, "session/close", map[string]any{"sessionId": "fork", "_meta": meta})
	}
	for name, metas := range map[string][]acp.Meta{"session/new": created, "session/resume": resumed, "session/fork": forked} {
		if len(metas) != len(values) {
			t.Fatalf("%d of %d %s requests reached the agent", len(metas), len(values), name)
		}
		for i, meta := range metas {
			if len(meta) != 0 {
				t.Fatalf("%s with _meta %v: the agent got %v", name, values[i], meta)
			}
		}
	}

	// Metadata that is an object reaches the agent.
	kept := map[string]any{"example.org/id": "kept"}
	p.call(t, "session/new", map[string]any{"cwd": cwd, "_meta": kept})
	p.call(t, "session/resume", map[string]any{"sessionId": "s", "cwd": cwd, "replayFrom": map[string]any{"type": "start"}, "_meta": kept})
	p.call(t, "session/fork", map[string]any{"sessionId": "s", "cwd": cwd, "_meta": kept})
	for name, metas := range map[string][]acp.Meta{"session/new": created, "session/resume": resumed, "session/fork": forked} {
		if meta := metas[len(metas)-1]; meta["example.org/id"] != "kept" {
			t.Fatalf("%s: the agent got %v", name, meta)
		}
	}
}
