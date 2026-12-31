package acp_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/acp/internal/acptest"
)

// versionedAgent is a scripted agent. Each hook stands in for a backend; a
// hook that is left out gets the simplest answer that keeps a session alive.
type versionedAgent struct {
	conn   acp.ClientConnection
	create func(context.Context, acp.NewSessionRequest) (acp.NewSessionResponse, error)
	prompt func(context.Context, acp.PromptRequest) (acp.TurnResult, error)
	resume func(context.Context, acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error)
	// replay answers a resume that asks for the session's history.
	replay    func(context.Context, acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error)
	fork      func(context.Context, acp.ForkSessionRequest) (acp.ForkSessionResponse, error)
	extension func(context.Context, string, json.RawMessage) (any, error)
	// capabilities is what the agent advertises besides fork.
	capabilities acp.SessionCapabilities
	logins       []acp.AuthMethod
	model        string
	mode         string
}

func (a *versionedAgent) SetClientConnection(conn acp.ClientConnection) { a.conn = conn }

func (a *versionedAgent) Initialize(context.Context, acp.InitializeRequest) (acp.InitializeResponse, error) {
	session := a.capabilities
	if a.fork != nil {
		session.Fork = &acp.Capability{}
	}
	return acp.InitializeResponse{
		Info:         acp.Implementation{Name: "test", Version: "1"},
		Capabilities: &acp.AgentCapabilities{Session: &session},
		AuthMethods:  a.logins,
	}, nil
}

func (a *versionedAgent) Login(context.Context, acp.LoginRequest) (acp.LoginResponse, error) {
	return acp.LoginResponse{}, nil
}

func (a *versionedAgent) Logout(context.Context, acp.LogoutRequest) (acp.LogoutResponse, error) {
	return acp.LogoutResponse{}, nil
}

func (a *versionedAgent) options() []acp.SessionConfigOption {
	model := acp.SelectConfigOption("model", "Model", a.model, acp.SessionConfigSelectOptionsUngrouped{{Value: "one", Name: "One"}, {Value: "two", Name: "Two"}})
	mode := acp.ModeConfigOption([]acp.ModeInfo{{ID: "agent", Name: "Agent"}, {ID: "plan", Name: "Plan"}}, a.mode, "agent")
	return []acp.SessionConfigOption{model, mode}
}

func (a *versionedAgent) NewSession(ctx context.Context, p acp.NewSessionRequest) (acp.NewSessionResponse, error) {
	if a.create != nil {
		return a.create(ctx, p)
	}
	return acp.NewSessionResponse{SessionId: "s", ConfigOptions: a.options()}, nil
}

func (a *versionedAgent) ResumeSession(ctx context.Context, p acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
	if p.ReplayFrom == nil {
		if a.resume != nil {
			return a.resume(ctx, p)
		}
		return acp.ResumeSessionResponse{ConfigOptions: a.options()}, nil
	}
	if a.replay != nil {
		return a.replay(ctx, p)
	}
	for _, text := range []string{"saved ", "answer"} {
		u := acp.UpdateAgentMessageText(text)
		u.AgentMessageChunk.MessageId = "saved"
		if err := a.conn.SessionUpdate(ctx, acp.SessionNotification{SessionId: p.SessionId, Update: u}); err != nil {
			return acp.ResumeSessionResponse{}, err
		}
	}
	return acp.ResumeSessionResponse{ConfigOptions: a.options()}, nil
}

func (a *versionedAgent) ForkSession(ctx context.Context, p acp.ForkSessionRequest) (acp.ForkSessionResponse, error) {
	return a.fork(ctx, p)
}

func (a *versionedAgent) CloseSession(context.Context, acp.CloseSessionRequest) (acp.CloseSessionResponse, error) {
	return acp.CloseSessionResponse{}, nil
}

func (a *versionedAgent) ListSessions(context.Context, acp.ListSessionsRequest) (acp.ListSessionsResponse, error) {
	return acp.ListSessionsResponse{}, nil
}

func (a *versionedAgent) SetSessionConfigOption(ctx context.Context, p acp.SetSessionConfigOptionRequest) (acp.SetSessionConfigOptionResponse, error) {
	before := a.options()
	if p.ValueId.ConfigId == acp.ModeConfigID {
		a.mode = string(p.ValueId.Value)
	} else {
		a.model = string(p.ValueId.Value)
	}
	after := a.options()
	return acp.SetSessionConfigOptionResponse{ConfigOptions: after}, acp.NotifyConfig(ctx, a.conn, "s", before, after)
}

func (a *versionedAgent) Prompt(ctx context.Context, p acp.PromptRequest) (acp.TurnResult, error) {
	return a.prompt(ctx, p)
}

func (a *versionedAgent) HandleExtensionMethod(ctx context.Context, method string, params json.RawMessage) (any, error) {
	if a.extension == nil {
		return nil, acp.NewMethodNotFound(method)
	}
	return a.extension(ctx, method, params)
}

// v2Peer is a client that speaks the protocol in plain JSON, so a test sees
// what is on the wire. Everything the agent sends is checked against the
// protocol schema.
type v2Peer struct {
	rpc         *acp.Connection
	mu          sync.Mutex
	updates     []map[string]any
	interaction func(context.Context, string, map[string]any) (any, error)
}

var (
	v2ClientParams = map[string]string{
		acp.MethodSessionUpdate:            "UpdateSessionNotification",
		acp.MethodSessionRequestPermission: "RequestPermissionRequest",
		acp.MethodElicitationCreate:        "CreateElicitationRequest",
	}
	v2AgentResults = map[string]string{
		acp.MethodInitialize:             "InitializeResponse",
		acp.MethodSessionNew:             "NewSessionResponse",
		acp.MethodSessionResume:          "ResumeSessionResponse",
		acp.MethodSessionFork:            "ForkSessionResponse",
		acp.MethodSessionClose:           "CloseSessionResponse",
		acp.MethodSessionList:            "ListSessionsResponse",
		acp.MethodSessionPrompt:          "PromptResponse",
		acp.MethodSessionSetConfigOption: "SetSessionConfigOptionResponse",
	}
)

func newV2Peer(t *testing.T, agent acp.Agent) *v2Peer {
	t.Helper()
	server, client := net.Pipe()
	t.Cleanup(func() { _ = client.Close(); _ = server.Close() })
	acp.NewAgentConnection(agent, server, server)
	p := &v2Peer{}
	p.rpc = acp.NewConnection(func(ctx context.Context, method string, raw json.RawMessage) (any, error) {
		var params map[string]any
		_ = json.Unmarshal(raw, &params)
		if name := v2ClientParams[method]; name != "" {
			if err := acptest.CheckV2Strict(name, params); err != nil {
				t.Error(err)
			}
		}
		if method == acp.MethodSessionUpdate {
			update, _ := params["update"].(map[string]any)
			p.mu.Lock()
			p.updates = append(p.updates, update)
			p.mu.Unlock()
			return nil, nil
		}
		if p.interaction != nil {
			return p.interaction(ctx, method, params)
		}
		return nil, acp.NewMethodNotFound(method)
	}, client, client)
	return p
}

func (p *v2Peer) request(ctx context.Context, method string, params any) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return acp.SendRequest[map[string]any](p.rpc, ctx, method, params)
}

func (p *v2Peer) call(t *testing.T, method string, params any) map[string]any {
	t.Helper()
	result, err := p.request(t.Context(), method, params)
	if err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	if name := v2AgentResults[method]; name != "" {
		acptest.ValidateV2Strict(t, name, result)
	}
	return result
}

// code returns the error code the agent answers a request with, or zero for
// a request that succeeds.
func (p *v2Peer) code(t *testing.T, method string, params any) int {
	t.Helper()
	_, err := p.request(t.Context(), method, params)
	if err == nil {
		return 0
	}
	var failure *acp.RequestError
	if !errors.As(err, &failure) {
		t.Fatalf("%s: %v", method, err)
	}
	return failure.Code
}

func (p *v2Peer) snapshot() []map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]map[string]any(nil), p.updates...)
}

// awaitIdle waits until count turns have ended and returns the updates up to
// the end of the last one.
func (p *v2Peer) awaitIdle(t *testing.T, count int) []map[string]any {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		updates := p.snapshot()
		ended := 0
		for i, update := range updates {
			if _, ok := update["stopReason"]; ok && update["state"] == "idle" {
				if ended++; ended == count {
					return updates[:i+1]
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d of %d turns ended: %v", ended, count, updates)
		}
		time.Sleep(time.Millisecond)
	}
}

func (p *v2Peer) initialize(t *testing.T) {
	t.Helper()
	p.call(t, "initialize", map[string]any{"protocolVersion": 2, "info": map[string]any{"name": "test", "version": "1"}, "capabilities": map[string]any{"auth": map[string]any{"terminal": map[string]any{}}, "elicitation": map[string]any{"form": map[string]any{}}}})
	p.call(t, "session/new", map[string]any{"cwd": t.TempDir()})
}

func textPrompt(text string) map[string]any {
	return map[string]any{"sessionId": "s", "prompt": []any{map[string]any{"type": "text", "text": text}}}
}

func emptyForm(message string) acp.CreateElicitationRequest {
	return acp.CreateElicitationRequest{Form: &acp.CreateElicitationForm{Message: message, Session: &acp.ElicitationSessionScope{SessionId: "s"}}}
}

func TestV2PromptAcknowledgesAcceptanceBeforeCompletion(t *testing.T) {
	a := &versionedAgent{model: "one"}
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	a.prompt = func(ctx context.Context, p acp.PromptRequest) (acp.TurnResult, error) {
		acp.PromptAccepted(ctx, "")
		select {
		case <-release:
		case <-ctx.Done():
			return acp.TurnResult{}, ctx.Err()
		}
		return acp.TurnResult{StopReason: acp.StopReasonEndTurn}, nil
	}
	p := newV2Peer(t, a)
	p.initialize(t)
	response := p.call(t, "session/prompt", textPrompt("hello"))
	if response["messageId"] == nil {
		t.Fatal("missing accepted message id")
	}
	updates := p.snapshot()
	if len(updates) != 2 || updates[0]["sessionUpdate"] != "user_message" || updates[0]["messageId"] != response["messageId"] || updates[1]["state"] != "running" {
		t.Fatalf("updates at acceptance: %v", updates)
	}
	p.call(t, "session/close", map[string]any{"sessionId": "s"})
	closed := p.snapshot()
	if len(closed) != len(updates)+1 || closed[len(closed)-1]["state"] != "idle" || closed[len(closed)-1]["stopReason"] != "cancelled" {
		t.Fatalf("close must settle the turn before responding: %v", closed)
	}
}

func TestV2ConfigNotificationsAndReplayReplaceState(t *testing.T) {
	a := &versionedAgent{model: "one"}
	p := newV2Peer(t, a)
	p.initialize(t)
	p.call(t, "session/set_config_option", map[string]any{"sessionId": "s", "configId": "model", "type": "id", "value": "two"})
	updates := p.snapshot()
	if len(updates) != 1 || updates[0]["sessionUpdate"] != "config_option_update" {
		t.Fatalf("configuration notifications: %v", updates)
	}
	p.call(t, "session/set_config_option", map[string]any{"sessionId": "s", "configId": "mode", "type": "id", "value": "plan"})
	updates = p.snapshot()
	if len(updates) != 2 {
		t.Fatalf("configuration notifications: %v", updates)
	}
	options := updates[len(updates)-1]["configOptions"].([]any)
	if len(options) != 2 || options[1].(map[string]any)["currentValue"] != "plan" || options[1].(map[string]any)["category"] != "mode" {
		t.Fatalf("mode options: %v", options)
	}
	for range 2 {
		before := len(p.snapshot())
		p.call(t, "session/resume", map[string]any{"sessionId": "s", "cwd": t.TempDir(), "replayFrom": map[string]any{"type": "start"}})
		u := p.snapshot()[before:]
		if len(u) != 6 || u[0]["sessionUpdate"] != "agent_message" || len(u[0]["content"].([]any)) != 0 || u[0]["_meta"] != nil || u[3]["sessionUpdate"] != "replay_complete" || u[4]["sessionUpdate"] != "session_info_update" || u[5]["state"] != "idle" {
			t.Fatalf("replay didn't replace then snapshot: %v", u)
		}
		if _, reset := u[0]["_meta"]; !reset || u[0]["messageId"] != "saved" || u[1]["messageId"] != "saved" || u[2]["messageId"] != "saved" {
			t.Fatalf("replayed message: %v", u[:3])
		}
		if _, stopped := u[5]["stopReason"]; stopped {
			t.Fatalf("a resumed session reported a turn end: %v", u[5])
		}
	}
}

func TestV2ResumePreservesMetadataAndAcceptsGroupedConfig(t *testing.T) {
	const generation = "9007199254740993"
	a := &versionedAgent{model: "one"}
	a.resume = func(context.Context, acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
		groups := acp.SessionConfigSelectOptionsGrouped{
			{GroupId: "local", Name: "Local", Options: []acp.SessionConfigSelectOption{{Value: "one", Name: "One"}}},
			{GroupId: "remote", Name: "Remote", Options: []acp.SessionConfigSelectOption{{Value: "two", Name: "Two"}}},
		}
		options := a.options()
		options[0].Select.Options = acp.SessionConfigSelectOptions{Grouped: &groups}
		return acp.ResumeSessionResponse{
			Meta:          acp.Meta{"example.org/generation": json.RawMessage(generation)},
			ConfigOptions: options,
		}, nil
	}
	p := newV2Peer(t, a)
	p.initialize(t)
	result, err := acp.SendRequest[json.RawMessage](p.rpc, t.Context(), "session/resume", map[string]any{"sessionId": "s", "cwd": t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	var resumed struct {
		Meta          map[string]json.RawMessage `json:"_meta"`
		ConfigOptions []struct {
			ConfigId string
			Options  []struct{ GroupId string }
		}
	}
	if err := json.Unmarshal(result, &resumed); err != nil {
		t.Fatal(err)
	}
	if string(resumed.Meta["example.org/generation"]) != generation || len(resumed.ConfigOptions) == 0 {
		t.Fatalf("resume response: %s", result)
	}
	model := resumed.ConfigOptions[0]
	if model.ConfigId != "model" || len(model.Options) != 2 || model.Options[1].GroupId != "remote" {
		t.Fatalf("grouped model options: %s", result)
	}
	params := map[string]any{"sessionId": "s", "configId": "model", "type": "id", "value": "remote"}
	if code := p.code(t, "session/set_config_option", params); code != acp.CodeInvalidParams {
		t.Fatalf("selecting a group id: %d", code)
	}
	params["value"] = "two"
	selected := p.call(t, "session/set_config_option", params)
	if model := selected["configOptions"].([]any)[0].(map[string]any); model["currentValue"] != "two" {
		t.Fatalf("selected model: %v", model)
	}
}

func TestV2CloseCancelsPendingElicitation(t *testing.T) {
	a := &versionedAgent{model: "one"}
	asked := make(chan struct{})
	finished := make(chan struct{})
	a.prompt = func(ctx context.Context, _ acp.PromptRequest) (acp.TurnResult, error) {
		acp.PromptAccepted(ctx, "")
		_, err := a.conn.CreateElicitation(ctx, emptyForm("Answer?"))
		close(finished)
		return acp.TurnResult{}, err
	}
	p := newV2Peer(t, a)
	p.interaction = func(ctx context.Context, method string, _ map[string]any) (any, error) {
		if method != "elicitation/create" {
			t.Errorf("unexpected request %s", method)
		}
		close(asked)
		<-ctx.Done()
		return nil, &acp.RequestError{Code: acp.CodeRequestCancelled, Message: "cancelled"}
	}
	p.initialize(t)
	p.call(t, "session/prompt", textPrompt("ask"))
	select {
	case <-asked:
	case <-time.After(3 * time.Second):
		t.Fatal("no elicitation")
	}
	if updates := p.snapshot(); updates[len(updates)-1]["state"] != "requires_action" {
		t.Fatalf("a foreground question must put the session into requires_action: %v", updates)
	}
	p.call(t, "session/close", map[string]any{"sessionId": "s"})
	select {
	case <-finished:
	default:
		t.Fatal("close returned before the interaction settled")
	}
}

func TestV2ForkRejectsUnknownCursorWithoutForking(t *testing.T) {
	var forks atomic.Int32
	a := &versionedAgent{model: "one", fork: func(_ context.Context, p acp.ForkSessionRequest) (acp.ForkSessionResponse, error) {
		forks.Add(1)
		return acp.ForkSessionResponse{SessionId: "child"}, nil
	}}
	peer := newV2Peer(t, a)
	peer.initialize(t)
	params := map[string]any{"sessionId": "s", "cwd": t.TempDir()}
	for _, cursor := range []any{"other-session-cursor", "", 17} {
		params["cursorId"] = cursor
		if code := peer.code(t, "session/fork", params); code != acp.CodeInvalidParams || forks.Load() != 0 {
			t.Fatalf("cursor %v: code %d, forks %d", cursor, code, forks.Load())
		}
	}
	params["cursorId"] = nil
	if res := peer.call(t, "session/fork", params); res["sessionId"] != "child" || forks.Load() != 1 {
		t.Fatalf("whole-session fork = %v", res)
	}
}

func TestV2ReplaySeparatesConcurrentLiveUpdatesAndResetsMetadata(t *testing.T) {
	a := &versionedAgent{model: "one"}
	historyStarted, liveSent := make(chan struct{}), make(chan struct{})
	a.replay = func(ctx context.Context, req acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
		close(historyStarted)
		select {
		case <-liveSent:
		case <-ctx.Done():
			return acp.ResumeSessionResponse{}, ctx.Err()
		}
		tool := acp.StartToolCall("job", "Old job", acp.WithStartStatus(acp.ToolCallStatusCompleted))
		tool.ToolCall.Meta = acp.Meta{"example.org/label": "retained"}
		err := a.conn.SessionUpdate(ctx, acp.SessionNotification{SessionId: req.SessionId, Update: tool})
		return acp.ResumeSessionResponse{}, err
	}
	p := newV2Peer(t, a)
	p.initialize(t)
	ctx := t.Context()
	go func() {
		defer close(liveSent)
		select {
		case <-historyStarted:
		case <-ctx.Done():
			return
		}
		for _, u := range []acp.SessionUpdate{
			{Notice: &acp.Notice{Title: "Live advisory", Severity: acp.NoticeSeverityInfo}},
			acp.UpdateAgentMessageText("new output"),
			acp.UpdateToolCall("job", acp.WithUpdateStatus(acp.ToolCallStatusInProgress), acp.WithUpdateTitle("late job output")),
		} {
			if err := a.conn.SessionUpdate(ctx, acp.SessionNotification{SessionId: "s", Update: u}); err != nil {
				t.Errorf("live update: %v", err)
				return
			}
		}
	}()
	p.call(t, "session/resume", map[string]any{"sessionId": "s", "cwd": t.TempDir(), "replayFrom": map[string]any{"type": "start"}})
	updates := p.snapshot()
	want := []string{"tool_call_update", "tool_call_update", "replay_complete", "notice", "agent_message", "agent_message_chunk", "tool_call_update", "session_info_update", "state_update"}
	if len(updates) != len(want) {
		t.Fatalf("updates = %v", updates)
	}
	for i, kind := range want {
		if updates[i]["sessionUpdate"] != kind {
			t.Fatalf("update %d = %v, want %s", i, updates[i], kind)
		}
	}
	if meta, ok := updates[0]["_meta"]; !ok || meta != nil || updates[1]["_meta"].(map[string]any)["example.org/label"] != "retained" {
		t.Fatalf("replayed metadata patches = %v", updates[:2])
	}
	if updates[1]["status"] != "completed" || updates[1]["title"] != "Old job" {
		t.Fatalf("replayed job = %v", updates[1])
	}
	if _, ok := updates[6]["status"]; ok || updates[6]["title"] != "late job output" {
		t.Fatalf("live patch reopened replayed job: %v", updates[6])
	}
}

func TestV2ElicitationFormReachesTheClientUnchanged(t *testing.T) {
	a := &versionedAgent{model: "one"}
	peer := newV2Peer(t, a)
	peer.interaction = func(_ context.Context, _ string, params map[string]any) (any, error) {
		properties := params["requestedSchema"].(map[string]any)["properties"].(map[string]any)
		field := properties["code"].(map[string]any)
		if _, ok := field["pattern"]; ok || field["type"] != "string" || field["minLength"] != 2.0 || field["title"] != "Code" {
			t.Errorf("field = %v", field)
		}
		if params["mode"] != "form" || params["sessionId"] != "s" || params["message"] != "Code?" {
			t.Errorf("request = %v", params)
		}
		return map[string]any{"action": "accept", "content": map[string]any{"code": "abc"}}, nil
	}
	peer.initialize(t)
	field := &acp.ElicitationPropertySchemaString{MinLength: new(int64(2)), Title: new("Code")}
	form := &acp.CreateElicitationForm{Message: "Code?", Session: &acp.ElicitationSessionScope{SessionId: "s"},
		RequestedSchema: acp.ElicitationSchema{Properties: map[string]acp.ElicitationPropertySchema{"code": {String: field}}}}
	answer, err := a.conn.CreateElicitation(t.Context(), acp.CreateElicitationRequest{Form: form})
	if err != nil || answer.Accept == nil {
		t.Fatalf("answer = %+v, err = %v", answer, err)
	}
	if code := answer.Accept.Content["code"].String; code == nil || *code != "abc" {
		t.Fatalf("answer content = %+v", answer.Accept.Content)
	}
	if len(peer.snapshot()) != 0 {
		t.Fatalf("a question outside a turn changed the session state: %v", peer.snapshot())
	}
}

func TestV2LateToolReportsKeepFinalStatusAndOutput(t *testing.T) {
	a := &versionedAgent{model: "one"}
	peer := newV2Peer(t, a)
	peer.initialize(t)
	clearStatus := acp.UpdateToolCall("job")
	clearStatus.ToolCallUpdate.Status = acp.PatchNull[acp.ToolCallStatus]()
	for _, u := range []acp.SessionUpdate{
		acp.StartToolCall("job", "Job", acp.WithStartStatus(acp.ToolCallStatusInProgress)),
		clearStatus,
		acp.UpdateToolCall("job", acp.WithUpdateStatus(acp.ToolCallStatusPaused)),
		acp.UpdateToolCall("job", acp.WithUpdateStatus(acp.ToolCallStatusInProgress)),
		acp.UpdateToolCall("job", acp.WithUpdateStatus(acp.ToolCallStatusCompleted)),
		acp.StartToolCall("job", "Late output", acp.WithStartStatus(acp.ToolCallStatusPending), acp.WithStartRawOutput("finished")),
		acp.UpdateToolCall("job", acp.WithUpdateStatus(acp.ToolCallStatusFailed)),
	} {
		if err := a.conn.SessionUpdate(t.Context(), acp.SessionNotification{SessionId: "s", Update: u}); err != nil {
			t.Fatal(err)
		}
	}
	// A request/response on this pipe drains prior notifications.
	peer.call(t, "session/resume", map[string]any{"sessionId": "s", "cwd": t.TempDir()})
	updates := peer.snapshot()
	for i, want := range []string{"in_progress", "", "paused", "in_progress", "completed", "", ""} {
		status, present := updates[i]["status"]
		if want == "" && present || want != "" && status != want {
			t.Fatalf("update %d = %v", i, updates[i])
		}
	}
	// The first report of a call states every field, so nothing of an earlier
	// call with the same ID survives.
	for _, field := range []string{"name", "kind", "content", "locations", "rawInput", "rawOutput", "_meta"} {
		if value, present := updates[0][field]; !present || value != nil {
			t.Fatalf("first report leaves %s as it was: %v", field, updates[0])
		}
	}
	if u := updates[5]; u["rawOutput"] != "finished" || u["title"] != "Late output" {
		t.Fatalf("lost late fields: %v", u)
	} else if _, cleared := u["rawInput"]; cleared {
		t.Fatalf("duplicate start cleared existing fields: %v", u)
	}
}

func TestV2DiffPathsAndMissingSides(t *testing.T) {
	a := &versionedAgent{model: "one"}
	peer := newV2Peer(t, a)
	cwd := t.TempDir()
	peer.initialize(t)
	peer.call(t, "session/resume", map[string]any{"sessionId": "s", "cwd": cwd})
	file := "space é.txt"
	add := acp.ToolDiffContent(file, "new")
	del := acp.ToolDiffContent(file, "", "old\n")
	del.Replacement.Delete = true
	for _, part := range []acp.ToolCallContent{add, del} {
		err := a.conn.SessionUpdate(t.Context(), acp.SessionNotification{SessionId: "s", Update: acp.UpdateToolCall("t", acp.WithUpdateContent([]acp.ToolCallContent{part}))})
		if err != nil {
			t.Fatal(err)
		}
	}
	if add.Replacement == nil || add.Replacement.Path != file {
		t.Fatalf("the update changed what the agent passed: %+v", add)
	}
	peer.call(t, "session/resume", map[string]any{"sessionId": "s", "cwd": cwd})
	var count int
	for _, update := range peer.snapshot() {
		if update["sessionUpdate"] != "tool_call_update" {
			continue
		}
		diff := update["content"].([]any)[0].(map[string]any)
		change := diff["changes"].([]any)[0].(map[string]any)
		patch := diff["patch"].(map[string]any)
		text := patch["text"].(string)
		operation := []string{"add", "delete"}[count]
		missing := []string{"--- /dev/null\n", "+++ /dev/null\n"}[count]
		line := []string{"\n+new\n", "\n-old\n"}[count]
		if diff["type"] != "diff" || patch["format"] != "git_patch" || change["operation"] != operation || change["path"] != filepath.Join(cwd, file) ||
			!strings.HasPrefix(text, "diff --git ") || !strings.Contains(text, missing) || !strings.Contains(text, line) ||
			!strings.Contains(text, `space \303\251.txt"`) || strings.Contains(text, `"a/`) || strings.Contains(text, `"b/`) {
			t.Fatalf("invalid %s diff: %v", operation, diff)
		}
		count++
	}
	if count != 2 {
		t.Fatalf("got %d diffs", count)
	}
}

func TestV2RejectsUnsupportedInputBeforeStartingWork(t *testing.T) {
	a := &versionedAgent{model: "one", prompt: func(context.Context, acp.PromptRequest) (acp.TurnResult, error) {
		t.Error("invalid prompt reached backend")
		return acp.TurnResult{}, nil
	}}
	p := newV2Peer(t, a)
	p.initialize(t)
	text := map[string]any{"type": "text", "text": "hi"}
	for _, tt := range []struct {
		method string
		params map[string]any
	}{
		{"session/prompt", map[string]any{"sessionId": "s", "prompt": []any{}}},
		{"session/prompt", map[string]any{"sessionId": "s"}},
		{"session/prompt", map[string]any{"sessionId": "s", "prompt": []any{map[string]any{"type": "audio", "data": "AA==", "mimeType": "audio/wav"}}}},
		{"session/prompt", map[string]any{"sessionId": "s", "prompt": []any{map[string]any{"type": "image", "data": "AA==", "mimeType": "image/png"}}}},
		{"session/prompt", map[string]any{"sessionId": "s", "prompt": []any{map[string]any{"type": "resource", "resource": map[string]any{"uri": "file:///a", "text": "a"}}}}},
		{"session/prompt", map[string]any{"sessionId": "s", "prompt": []any{map[string]any{"type": "hologram"}}}},
		{"session/prompt", map[string]any{"sessionId": "s", "prompt": []any{text}, "idempotencyKey": ""}},
		{"session/prompt", map[string]any{"sessionId": "s", "prompt": []any{text}, "idempotencyKey": strings.Repeat("k", 256)}},
		{"session/prompt", map[string]any{"sessionId": "missing", "prompt": []any{text}}},
		{"session/new", map[string]any{"cwd": t.TempDir(), "mcpServers": []any{map[string]any{"type": "sse", "name": "unsupported", "url": "https://example.invalid"}}}},
		{"session/new", map[string]any{"cwd": t.TempDir(), "mcpServers": []any{map[string]any{"type": "http", "name": "unadvertised", "url": "https://example.invalid", "headers": []any{}}}}},
		{"session/new", map[string]any{"cwd": t.TempDir(), "systemPrompt": map[string]any{"mode": "append", "content": []any{text}}}},
		{"session/resume", map[string]any{"sessionId": "s", "cwd": t.TempDir(), "replayFrom": map[string]any{"type": "cursor", "cursorId": "c"}}},
		{"session/set_config_option", map[string]any{"sessionId": "s", "configId": "model", "type": "id", "value": "unknown"}},
		{"session/set_config_option", map[string]any{"sessionId": "s", "configId": "model", "type": "id", "value": []string{"two"}}},
		{"session/set_config_option", map[string]any{"sessionId": "s", "configId": "model", "type": "boolean", "value": true}},
		{"session/set_config_option", map[string]any{"sessionId": "s", "configId": "model", "value": "two"}},
		{"session/set_config_option", map[string]any{"sessionId": "s", "configId": "unknown", "type": "id", "value": "two"}},
		{"session/set_config_option", map[string]any{"sessionId": "missing", "configId": "model", "type": "id", "value": "two"}},
	} {
		want := acp.CodeInvalidParams
		if tt.params["sessionId"] == "missing" {
			want = acp.CodeResourceNotFound
		}
		if code := p.code(t, tt.method, tt.params); code != want {
			t.Fatalf("%s %v: code %d, want %d", tt.method, tt.params, code, want)
		}
	}
	if len(p.snapshot()) != 0 {
		t.Fatalf("rejected inputs changed session state: %v", p.snapshot())
	}
}

func TestACPVersionsNegotiateOnIndependentConnections(t *testing.T) {
	for _, tt := range []struct {
		name    string
		version any
		want    float64
		code    int
	}{
		{"v1", 1, 0, -32022},
		{"v2", 2, 2, 0},
		{"future", 65535, 2, 0},
		{"unsupported", 0, 0, -32022},
		{"missing", nil, 0, -32602},
		{"negative", -1, 0, -32602},
		{"fraction", 1.5, 0, -32602},
		{"overflow", 65536, 0, -32602},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			peer := newV2Peer(t, &versionedAgent{})
			params := map[string]any{"info": map[string]any{"name": "test", "version": "1"}}
			if tt.version != nil {
				params["protocolVersion"] = tt.version
			}
			result, err := peer.request(t.Context(), "initialize", params)
			if tt.code != 0 {
				var rpc *acp.RequestError
				if !errors.As(err, &rpc) || rpc.Code != tt.code {
					t.Fatalf("initialize = %v, %v", result, err)
				}
				if tt.code == -32022 {
					var data struct {
						Requested int
						Supported []int
					}
					if err := json.Unmarshal(rpc.Data, &data); err != nil || data.Requested != tt.version || !slices.Equal(data.Supported, []int{2}) {
						t.Fatalf("unsupported version data = %s", rpc.Data)
					}
					var decoded any
					if err := json.Unmarshal(rpc.Data, &decoded); err != nil {
						t.Fatal(err)
					}
					acptest.ValidateV2Strict(t, "UnsupportedProtocolVersionErrorData", decoded)
					// A refused offer leaves the connection open for another.
					peer.initialize(t)
				}
				return
			}
			if err != nil || result["protocolVersion"] != tt.want {
				t.Fatalf("initialize = %v, %v", result, err)
			}
			acptest.ValidateV2Strict(t, "InitializeResponse", result)
		})
	}
}

func TestV2CloseCancelsBackgroundElicitation(t *testing.T) {
	a := &versionedAgent{model: "one"}
	p := newV2Peer(t, a)
	asked := make(chan struct{})
	p.interaction = func(ctx context.Context, _ string, _ map[string]any) (any, error) {
		close(asked)
		<-ctx.Done()
		return nil, &acp.RequestError{Code: acp.CodeRequestCancelled, Message: "cancelled"}
	}
	p.initialize(t)
	finished := make(chan error, 1)
	go func() {
		_, err := a.conn.CreateElicitation(acp.WithBackgroundInteraction(t.Context()), emptyForm("Background question"))
		finished <- err
	}()
	select {
	case <-asked:
	case <-time.After(3 * time.Second):
		t.Fatal("background form did not open")
	}
	p.call(t, "session/close", map[string]any{"sessionId": "s"})
	select {
	case err := <-finished:
		var rpc *acp.RequestError
		if !errors.Is(err, context.Canceled) && !(errors.As(err, &rpc) && rpc.Code == acp.CodeRequestCancelled) {
			t.Fatalf("closed interaction = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("background form outlived its session")
	}
	if len(p.snapshot()) != 0 {
		t.Fatal("asynchronous form changed the foreground state")
	}
}

func TestV2CloseDuringResumeDoesNotReopenSession(t *testing.T) {
	started := make(chan struct{})
	agent := &versionedAgent{model: "one", resume: func(ctx context.Context, _ acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
		close(started)
		<-ctx.Done()
		// Even a backend that finishes successfully after cancellation must not
		// resurrect the closed session at the wire boundary.
		return acp.ResumeSessionResponse{}, nil
	}}
	p := newV2Peer(t, agent)
	p.initialize(t)
	p.call(t, "session/new", map[string]any{"cwd": t.TempDir()})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	finished := make(chan error, 1)
	cwd := t.TempDir()
	go func() {
		_, err := p.request(ctx, "session/resume", map[string]any{"sessionId": "s", "cwd": cwd})
		finished <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	p.call(t, "session/close", map[string]any{"sessionId": "s"})
	var rpcErr *acp.RequestError
	if err := <-finished; !errors.As(err, &rpcErr) || rpcErr.Code != acp.CodeRequestCancelled {
		t.Fatalf("resume during close = %v", err)
	}
	if code := p.code(t, "session/prompt", textPrompt("hello")); code != acp.CodeResourceNotFound {
		t.Fatalf("prompt after close = %d", code)
	}
}

func TestV2RejectsInvalidFramesWithoutDispatch(t *testing.T) {
	server, client := net.Pipe()
	t.Cleanup(func() { client.Close(); server.Close() })
	client.SetDeadline(time.Now().Add(5 * time.Second))
	a := &versionedAgent{model: "one", prompt: func(context.Context, acp.PromptRequest) (acp.TurnResult, error) {
		t.Error("invalid frame reached backend")
		return acp.TurnResult{}, nil
	}}
	acp.NewAgentConnection(a, server, server)
	dec := json.NewDecoder(client)
	exchange := func(line string) map[string]any {
		t.Helper()
		if _, err := io.WriteString(client, line+"\n"); err != nil {
			t.Fatal(err)
		}
		var frame map[string]any
		if err := dec.Decode(&frame); err != nil {
			t.Fatal(err)
		}
		return frame
	}
	exchange(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":2,"info":{"name":"test","version":"1"}}}`)
	for _, tt := range []struct {
		line string
		code float64
	}{
		{`[]`, -32600},
		{`[{"jsonrpc":"2.0","id":3,"method":"session/new","params":{"cwd":"/"}}]`, -32600},
		{`{"jsonrpc":"2.0","id":null,"method":"session/new","params":{"cwd":"/"}}`, -32600},
		{`{"jsonrpc":"2.0","id":1.25,"method":"session/new","params":{"cwd":"/"}}`, -32600},
		{`{"jsonrpc":"2.0","id":true,"method":"session/new","params":{"cwd":"/"}}`, -32600},
		{`{"jsonrpc":"2.0","id":4,"method":7}`, -32600},
		{`{"jsonrpc":"1.0","id":5,"method":"session/new","params":{"cwd":"/"}}`, -32600},
		{`{"id":6,"method":"session/new","params":{"cwd":"/"}}`, -32600},
		{`"session/new"`, -32600},
		{`{"jsonrpc":"2.0","id":7,"method":"session/new","params":{"cwd":"/"}`, -32700},
		{`session/new`, -32700},
	} {
		frame := exchange(tt.line)
		e, _ := frame["error"].(map[string]any)
		if id, present := frame["id"]; !present || id != nil || e["code"] != tt.code || frame["jsonrpc"] != "2.0" {
			t.Fatalf("%s: %v", tt.line, frame)
		}
	}
	cwd, _ := json.Marshal(t.TempDir())
	if frame := exchange(`{"jsonrpc":"2.0","id":"ok","method":"session/new","params":{"cwd":` + string(cwd) + `}}`); frame["result"] == nil || frame["id"] != "ok" {
		t.Fatal(frame)
	}
}

// A retry before insertion joins the pending submission. A retry after
// insertion, including on a fresh connection, returns only the recorded ID.
func TestV2KeyedPromptAcrossConcurrentRequestsAndReconnect(t *testing.T) {
	t.Setenv("WINGMAN_HOME", t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	begun := make(chan struct{})
	insert := make(chan struct{})
	finish := make(chan struct{})
	var executions atomic.Int32
	a := &versionedAgent{model: "one", prompt: func(ctx context.Context, _ acp.PromptRequest) (acp.TurnResult, error) {
		if executions.Add(1) != 1 {
			return acp.TurnResult{}, errors.New("duplicate execution")
		}
		close(begun)
		select {
		case <-insert:
		case <-ctx.Done():
			return acp.TurnResult{}, ctx.Err()
		}
		acp.PromptAccepted(ctx, "recorded")
		select {
		case <-finish:
		case <-ctx.Done():
		}
		return acp.TurnResult{StopReason: acp.StopReasonEndTurn}, nil
	}}
	p := newV2Peer(t, a)
	p.initialize(t)
	params := map[string]any{"sessionId": "s", "idempotencyKey": "private-key", "prompt": []any{map[string]any{"type": "text", "text": "run"}}}
	results := make(chan string, 2)
	call := func() {
		r, err := p.request(ctx, "session/prompt", params)
		if err != nil {
			results <- err.Error()
		} else {
			results <- fmt.Sprint(r["messageId"])
		}
	}
	go call()
	select {
	case <-begun:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	go call()
	close(insert)
	for range 2 {
		select {
		case id := <-results:
			if id != "recorded" {
				t.Fatal(id)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	// A retry while the turn still runs is answered from the record too.
	if r := p.call(t, "session/prompt", params); r["messageId"] != "recorded" {
		t.Fatalf("retry during the turn = %v", r)
	}
	close(finish)
	p.call(t, "session/close", map[string]any{"sessionId": "s"})
	var accepted int
	for _, update := range p.snapshot() {
		if update["sessionUpdate"] == "user_message" {
			accepted++
		}
	}
	if accepted != 1 || executions.Load() != 1 {
		t.Fatalf("one prompt became %d user messages and %d turns", accepted, executions.Load())
	}
	cold := newV2Peer(t, &versionedAgent{model: "one", prompt: func(context.Context, acp.PromptRequest) (acp.TurnResult, error) {
		return acp.TurnResult{}, errors.New("re-executed stored key")
	}})
	cold.call(t, "initialize", map[string]any{"protocolVersion": 2, "info": map[string]any{"name": "test", "version": "1"}})
	cold.call(t, "session/resume", map[string]any{"sessionId": "s", "cwd": t.TempDir()})
	before := len(cold.snapshot())
	r := cold.call(t, "session/prompt", params)
	if r["messageId"] != "recorded" || len(cold.snapshot()) != before {
		t.Fatalf("retry = %v, updates = %v", r, cold.snapshot()[before:])
	}
}

func TestV2RejectedSubmissionReleasesKey(t *testing.T) {
	t.Setenv("WINGMAN_HOME", t.TempDir())
	var calls atomic.Int32
	a := &versionedAgent{model: "one", prompt: func(ctx context.Context, _ acp.PromptRequest) (acp.TurnResult, error) {
		if calls.Add(1) == 1 {
			return acp.TurnResult{}, acp.NewInvalidParams("rejected before insertion")
		}
		acp.PromptAccepted(ctx, "retried")
		return acp.TurnResult{StopReason: acp.StopReasonEndTurn}, nil
	}}
	p := newV2Peer(t, a)
	p.initialize(t)
	params := map[string]any{"sessionId": "s", "idempotencyKey": "same", "prompt": []any{map[string]any{"type": "text", "text": "run"}}}
	if code := p.code(t, "session/prompt", params); code != acp.CodeInvalidParams {
		t.Fatalf("first submission = %d", code)
	}
	if updates := p.snapshot(); len(updates) != 0 {
		t.Fatalf("a rejected prompt changed the session: %v", updates)
	}
	if got := p.call(t, "session/prompt", params)["messageId"]; got != "retried" {
		t.Fatalf("retry = %v", got)
	}
	p.call(t, "session/close", map[string]any{"sessionId": "s"})
}

func TestV2CancelWithdrawsHeldPromptsAndTheirRetries(t *testing.T) {
	t.Setenv("WINGMAN_HOME", t.TempDir())
	server, client := net.Pipe()
	t.Cleanup(func() { client.Close(); server.Close() })
	_ = client.SetDeadline(time.Now().Add(6 * time.Second))
	var calls atomic.Int32
	agent := &versionedAgent{model: "one", prompt: func(ctx context.Context, p acp.PromptRequest) (acp.TurnResult, error) {
		calls.Add(1)
		text := p.Prompt[0].Text.Text
		acp.PromptAccepted(ctx, text)
		if text == "active" {
			<-ctx.Done()
			return acp.TurnResult{StopReason: acp.StopReasonCancelled}, nil
		}
		return acp.TurnResult{StopReason: acp.StopReasonEndTurn}, nil
	}}
	acp.NewAgentConnection(agent, server, server)
	enc, dec := json.NewEncoder(client), json.NewDecoder(client)
	send := func(id, method string, params any) {
		t.Helper()
		frame := map[string]any{"jsonrpc": "2.0", "method": method, "params": params}
		if id != "" {
			frame["id"] = id
		}
		if err := enc.Encode(frame); err != nil {
			t.Fatal(err)
		}
	}
	var states []string
	response := func() (string, map[string]any) {
		t.Helper()
		for {
			var frame map[string]any
			if err := dec.Decode(&frame); err != nil {
				t.Fatal(err)
			}
			if id, ok := frame["id"].(string); ok {
				return id, frame
			}
			params, _ := frame["params"].(map[string]any)
			if update, _ := params["update"].(map[string]any); update["sessionUpdate"] == "state_update" {
				states = append(states, fmt.Sprint(update["state"], " ", update["stopReason"]))
			}
		}
	}
	send("init", "initialize", map[string]any{"protocolVersion": 2, "info": map[string]any{"name": "test", "version": "1"}})
	response()
	send("new", "session/new", map[string]any{"cwd": t.TempDir()})
	response()
	prompt := func(id, key, text string) {
		params := map[string]any{"sessionId": "s", "prompt": []any{acp.TextBlock(text)}}
		if key != "" {
			params["idempotencyKey"] = key
		}
		send(id, "session/prompt", params)
	}
	prompt("one", "", "active")
	response()
	prompt("two", "retry-me", "held")
	prompt("three", "retry-me", "held")
	send("", "session/cancel", map[string]any{"sessionId": "s"})
	seen := map[string]bool{}
	for range 2 {
		id, frame := response()
		failure, _ := frame["error"].(map[string]any)
		if failure["code"] != -32800.0 {
			t.Fatalf("held prompt %s = %v", id, frame)
		}
		seen[id] = true
	}
	if !seen["two"] || !seen["three"] || calls.Load() != 1 {
		t.Fatalf("cancelled requests %v, backend calls %d", seen, calls.Load())
	}
	prompt("four", "retry-me", "held")
	_, reply := response()
	result, _ := reply["result"].(map[string]any)
	if result["messageId"] != "held" || calls.Load() != 2 {
		t.Fatalf("retry = %v, backend calls %d", reply, calls.Load())
	}
	// The cancelled turn ends before the prompt that arrived after the cancel
	// starts.
	if want := []string{"running <nil>", "idle cancelled", "running <nil>"}; !slices.Equal(states, want) {
		t.Fatalf("states = %v, want %v", states, want)
	}
}

func TestV2OpaqueToolDataKeepsLargeIntegers(t *testing.T) {
	server, client := net.Pipe()
	t.Cleanup(func() { client.Close(); server.Close() })
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))
	agent := &versionedAgent{model: "one"}
	agent.prompt = func(ctx context.Context, p acp.PromptRequest) (acp.TurnResult, error) {
		acp.PromptAccepted(ctx, "inserted")
		update := acp.StartToolCall("tool", "Lookup", acp.WithStartRawInput(json.RawMessage(`{"id":9007199254740993,"_meta":{"literal":true}}`)))
		update.ToolCall.Meta = acp.Meta{"example.org/count": json.Number("9007199254740993"), "reserved": true}
		return acp.TurnResult{StopReason: acp.StopReasonEndTurn}, agent.conn.SessionUpdate(ctx, acp.SessionNotification{SessionId: p.SessionId, Update: update})
	}
	acp.NewAgentConnection(agent, server, server)
	enc, dec := json.NewEncoder(client), json.NewDecoder(client)
	dec.UseNumber()
	call := func(id, method string, params any) {
		if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
			t.Fatal(err)
		}
	}
	next := func() map[string]any {
		var f map[string]any
		if err := dec.Decode(&f); err != nil {
			t.Fatal(err)
		}
		return f
	}
	call("init", "initialize", map[string]any{"protocolVersion": 2, "info": map[string]string{"name": "test", "version": "1"}})
	next()
	call("new", "session/new", map[string]any{"cwd": t.TempDir()})
	next()
	call("prompt", "session/prompt", map[string]any{"sessionId": "s", "prompt": []any{acp.TextBlock("test")}})
	for {
		f := next()
		params, _ := f["params"].(map[string]any)
		u, _ := params["update"].(map[string]any)
		if u["sessionUpdate"] == "tool_call_update" {
			got, _ := u["rawInput"].(map[string]any)
			meta, _ := got["_meta"].(map[string]any)
			if got["id"] != json.Number("9007199254740993") || meta["literal"] != true {
				t.Fatalf("raw input = %#v", got)
			}
			// The call's own metadata keeps its namespaced keys, digit for
			// digit, and loses the ones the protocol reserves.
			own, _ := u["_meta"].(map[string]any)
			if len(own) != 1 || own["example.org/count"] != json.Number("9007199254740993") {
				t.Fatalf("tool call metadata = %#v", u["_meta"])
			}
			return
		}
	}
}
