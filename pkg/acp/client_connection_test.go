package acp_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

// testClient records what an agent sends and answers its requests from
// hooks.
type testClient struct {
	mu          sync.Mutex
	updates     []acp.SessionNotification
	permission  func(context.Context, acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error)
	elicitation func(context.Context, acp.CreateElicitationRequest) (acp.CreateElicitationResponse, error)
	extension   func(context.Context, string, json.RawMessage) (any, error)
}

func (c *testClient) SessionUpdate(_ context.Context, p acp.SessionNotification) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.updates = append(c.updates, p)
	return nil
}

func (c *testClient) RequestPermission(ctx context.Context, p acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	if c.permission == nil {
		return acp.RequestPermissionResponse{}, acp.NewMethodNotFound(acp.MethodSessionRequestPermission)
	}
	return c.permission(ctx, p)
}

func (c *testClient) CreateElicitation(ctx context.Context, p acp.CreateElicitationRequest) (acp.CreateElicitationResponse, error) {
	if c.elicitation == nil {
		return acp.CreateElicitationResponse{}, acp.NewMethodNotFound(acp.MethodElicitationCreate)
	}
	return c.elicitation(ctx, p)
}

func (c *testClient) HandleExtensionMethod(ctx context.Context, method string, params json.RawMessage) (any, error) {
	if c.extension == nil {
		return nil, acp.NewMethodNotFound(method)
	}
	return c.extension(ctx, method, params)
}

// kinds returns the kinds of the updates seen so far, with the state and
// stop reason of state updates.
func (c *testClient) kinds() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	kinds := make([]string, 0, len(c.updates))
	for _, n := range c.updates {
		kind := n.Update.Kind()
		if state := n.Update.StateUpdate; state != nil {
			kind += " " + string(state.State)
			if state.StopReason != nil {
				kind += " " + string(*state.StopReason)
			}
		}
		kinds = append(kinds, kind)
	}
	return kinds
}

func (c *testClient) snapshot() []acp.SessionNotification {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.updates)
}

// connectClient joins a client to an agent connection over a pair of pipes.
// hangUp ends the agent's side of the conversation.
func connectClient(t *testing.T, agent acp.Agent, client acp.Client) (conn *acp.ClientSideConnection, hangUp func()) {
	t.Helper()
	// The agent keeps a receipt for every keyed prompt, and every prompt of
	// this client carries a key.
	t.Setenv("WINGMAN_HOME", t.TempDir())
	agentIn, clientOut := io.Pipe()
	clientIn, agentOut := io.Pipe()
	hangUp = func() { _ = agentOut.Close(); _ = agentIn.Close() }
	t.Cleanup(func() { _ = clientOut.Close(); _ = clientIn.Close(); hangUp() })
	acp.NewAgentConnection(agent, agentOut, agentIn)
	return acp.NewClientSideConnection(client, clientOut, clientIn), hangUp
}

// openSession initializes the connection and returns a new session.
func openSession(t *testing.T, conn *acp.ClientSideConnection) acp.SessionId {
	t.Helper()
	if _, err := conn.Initialize(t.Context(), acp.InitializeRequest{Info: acp.Implementation{Name: "client", Version: "1"}}); err != nil {
		t.Fatal(err)
	}
	session, err := conn.NewSession(t.Context(), acp.NewSessionRequest{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	return session.SessionId
}

func deadline(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestClientInitializeChecksWhatTheAgentAnswers(t *testing.T) {
	valid := `{"protocolVersion":2,"info":{"name":"agent","version":"1"},"capabilities":{"session":{}},"authMethods":[]}`
	for _, tt := range []struct {
		name, result, want string
	}{
		{"valid", valid, ""},
		{"earlier version", strings.Replace(valid, `"protocolVersion":2`, `"protocolVersion":1`, 1), "ACP v2 is required, agent selected version 1"},
		{"later version", strings.Replace(valid, `"protocolVersion":2`, `"protocolVersion":3`, 1), "agent selected version 3"},
		{"no version", `{"info":{"name":"agent","version":"1"},"capabilities":{"session":{}},"authMethods":[]}`, "agent selected version 0"},
		{"no capabilities", `{"protocolVersion":2,"info":{"name":"agent","version":"1"},"authMethods":[]}`, "does not advertise sessions"},
		{"no sessions", `{"protocolVersion":2,"info":{"name":"agent","version":"1"},"capabilities":{},"authMethods":[]}`, "does not advertise sessions"},
		{"null sessions", `{"protocolVersion":2,"info":{"name":"agent","version":"1"},"capabilities":{"session":null},"authMethods":[]}`, "does not advertise sessions"},
		{"no info", `{"protocolVersion":2,"capabilities":{"session":{}},"authMethods":[]}`, "invalid ACP implementation information"},
		{"no name", `{"protocolVersion":2,"info":{"name":"","version":"1"},"capabilities":{"session":{}},"authMethods":[]}`, "invalid ACP implementation information"},
		{"no agent version", `{"protocolVersion":2,"info":{"name":"agent"},"capabilities":{"session":{}},"authMethods":[]}`, "invalid ACP implementation information"},
		{"malformed", `{"protocolVersion":"two"}`, "ACP initialization failed"},
		{"nothing", `null`, "agent selected version 0"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			agentIn, clientOut := io.Pipe()
			clientIn, agentOut := io.Pipe()
			t.Cleanup(func() { _ = clientOut.Close(); _ = clientIn.Close(); _ = agentOut.Close(); _ = agentIn.Close() })
			requests := make(chan json.RawMessage, 1)
			acp.NewConnection(func(_ context.Context, method string, params json.RawMessage) (any, error) {
				if method != acp.MethodInitialize {
					return nil, acp.NewMethodNotFound(method)
				}
				requests <- params
				return json.RawMessage(tt.result), nil
			}, agentOut, agentIn)
			conn := acp.NewClientSideConnection(&testClient{}, clientOut, clientIn)
			// The connection states the version it speaks, whatever it is given.
			response, err := conn.Initialize(deadline(t), acp.InitializeRequest{
				ProtocolVersion: 7,
				Info:            acp.Implementation{Name: "client", Version: "1"},
				Capabilities:    &acp.ClientCapabilities{Elicitation: &acp.ElicitationCapabilities{Form: &acp.Capability{}}},
			})
			var request map[string]any
			if err := json.Unmarshal(<-requests, &request); err != nil {
				t.Fatal(err)
			}
			if request["protocolVersion"] != 2.0 || request["info"].(map[string]any)["name"] != "client" || request["capabilities"].(map[string]any)["elicitation"].(map[string]any)["form"] == nil {
				t.Fatalf("initialize request = %v", request)
			}
			if tt.want == "" {
				if err != nil || response.Info.Name != "agent" || response.Capabilities.Session == nil || response.ProtocolVersion != acp.ProtocolVersionNumber {
					t.Fatalf("initialize = %+v, %v", response, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("initialize = %+v, %v; want an error with %q", response, err, tt.want)
			}
		})
	}
}

func TestClientInitializeReportsTheAgentsRefusal(t *testing.T) {
	agentIn, clientOut := io.Pipe()
	clientIn, agentOut := io.Pipe()
	t.Cleanup(func() { _ = clientOut.Close(); _ = clientIn.Close(); _ = agentOut.Close(); _ = agentIn.Close() })
	acp.NewConnection(func(context.Context, string, json.RawMessage) (any, error) {
		return nil, acp.NewRequestError(acp.CodeUnsupportedProtocolVersion, "Unsupported protocol version",
			acp.UnsupportedProtocolVersionErrorData{Requested: 2, Supported: []acp.ProtocolVersion{1}})
	}, agentOut, agentIn)
	conn := acp.NewClientSideConnection(&testClient{}, clientOut, clientIn)
	_, err := conn.Initialize(deadline(t), acp.InitializeRequest{Info: acp.Implementation{Name: "client", Version: "1"}})
	var failure *acp.RequestError
	if !errors.As(err, &failure) || failure.Code != acp.CodeUnsupportedProtocolVersion || !strings.Contains(err.Error(), "ACP initialization failed") {
		t.Fatalf("initialize = %v", err)
	}
	var data acp.UnsupportedProtocolVersionErrorData
	if err := json.Unmarshal(failure.Data, &data); err != nil || data.Requested != 2 || !slices.Equal(data.Supported, []acp.ProtocolVersion{1}) {
		t.Fatalf("error data = %s", failure.Data)
	}
}

func TestClientPromptRunsOneTurn(t *testing.T) {
	agent := &versionedAgent{model: "one"}
	var keys []string
	thought := int64(3)
	agent.prompt = func(ctx context.Context, p acp.PromptRequest) (acp.TurnResult, error) {
		if p.IdempotencyKey != nil {
			keys = append(keys, *p.IdempotencyKey)
		}
		for _, text := range []string{"Hello", " world"} {
			if err := agent.conn.SessionUpdate(ctx, acp.SessionNotification{SessionId: p.SessionId, Update: acp.UpdateAgentMessageText(text)}); err != nil {
				return acp.TurnResult{}, err
			}
		}
		return acp.TurnResult{StopReason: acp.StopReasonEndTurn, Usage: &acp.Usage{TotalTokens: 15, InputTokens: 5, OutputTokens: 7, ThoughtTokens: &thought}}, nil
	}
	client := &testClient{}
	conn, _ := connectClient(t, agent, client)
	session := openSession(t, conn)

	var accepted []acp.MessageId
	result, err := conn.Prompt(deadline(t), acp.PromptRequest{SessionId: session, Prompt: []acp.ContentBlock{acp.TextBlock("hi")}}, func(id acp.MessageId) {
		accepted = append(accepted, id)
	})
	if err != nil || result.StopReason != acp.StopReasonEndTurn {
		t.Fatalf("prompt = %+v, %v", result, err)
	}
	if result.Usage == nil || result.Usage.TotalTokens != 15 || result.Usage.InputTokens != 5 || result.Usage.OutputTokens != 7 || *result.Usage.ThoughtTokens != 3 {
		t.Fatalf("usage = %+v", result.Usage)
	}
	// When the call returns, the client has seen the whole turn.
	want := []string{"user_message", "state_update running", "agent_message", "agent_message_chunk", "agent_message_chunk", "token_usage", "usage_update", "state_update idle end_turn"}
	if got := client.kinds(); !slices.Equal(got, want) {
		t.Fatalf("updates when the prompt returned: %v", got)
	}
	updates := client.snapshot()
	user := updates[0].Update.UserMessage
	if content, _ := user.Content.Value(); len(accepted) != 1 || accepted[0] != user.MessageId || len(content) != 1 || content[0].Text.Text != "hi" || updates[0].SessionId != session {
		t.Fatalf("accepted %v, user message %+v", accepted, user)
	}
	if first, second := updates[3].Update.AgentMessageChunk, updates[4].Update.AgentMessageChunk; first.Content.Text.Text+second.Content.Text.Text != "Hello world" || first.MessageId != updates[2].Update.AgentMessage.MessageId {
		t.Fatalf("answer = %+v %+v", first, second)
	}

	// Every prompt carries an idempotency key: the caller's, or a fresh one.
	// A key the protocol would refuse for its length is replaced by a
	// shorter one.
	own, long := "my-key", strings.Repeat("é", 256)
	var taken []acp.MessageId
	for _, key := range []*string{&own, &long, new("")} {
		request := acp.PromptRequest{SessionId: session, Prompt: []acp.ContentBlock{acp.TextBlock("again")}, IdempotencyKey: key}
		if _, err := conn.Prompt(deadline(t), request, func(id acp.MessageId) { taken = append(taken, id) }); err != nil {
			t.Fatal(err)
		}
	}
	if len(keys) != 4 || uuid.Validate(keys[0]) != nil || keys[1] != "my-key" || uuid.Validate(keys[2]) != nil || uuid.Validate(keys[3]) != nil || keys[2] == keys[0] || keys[3] == keys[2] || keys[3] == keys[0] {
		t.Fatalf("idempotency keys = %q", keys)
	}
	if own != "my-key" || len(long) != 512 {
		t.Fatal("the connection changed the request it was given")
	}

	// The replacement is the same every time, so the agent recognises the
	// request when it is sent again: it names the message it already has and
	// starts no turn. Nothing ends the wait for that turn but the caller.
	ctx, cancel := context.WithCancel(deadline(t))
	var repeated acp.MessageId
	_, err = conn.Prompt(ctx, acp.PromptRequest{SessionId: session, Prompt: []acp.ContentBlock{acp.TextBlock("again")}, IdempotencyKey: &long}, func(id acp.MessageId) {
		repeated = id
		cancel()
	})
	if !errors.Is(err, context.Canceled) || repeated == "" || repeated != taken[1] || len(keys) != 4 {
		t.Fatalf("repeated prompt = %v, message %q after %q, keys %q", err, repeated, taken, keys)
	}
}

func TestClientPromptReportsHowTheTurnEnded(t *testing.T) {
	agent := &versionedAgent{model: "one"}
	agent.prompt = func(ctx context.Context, p acp.PromptRequest) (acp.TurnResult, error) {
		switch p.Prompt[0].Text.Text {
		case "refused":
			return acp.TurnResult{}, acp.NewAuthRequired(nil)
		case "typed":
			acp.PromptAccepted(ctx, "")
			return acp.TurnResult{}, &acp.RequestError{Code: 4711, Message: "quota", Data: json.RawMessage(`{"left":0}`)}
		case "plain":
			acp.PromptAccepted(ctx, "")
			return acp.TurnResult{}, errors.New("backend broke")
		case "unspecified":
			return acp.TurnResult{}, nil
		}
		return acp.TurnResult{StopReason: acp.StopReason(p.Prompt[0].Text.Text)}, nil
	}
	client := &testClient{}
	conn, _ := connectClient(t, agent, client)
	session := openSession(t, conn)
	prompt := func(text string) (acp.TurnResult, error, bool) {
		accepted := false
		result, err := conn.Prompt(deadline(t), acp.PromptRequest{SessionId: session, Prompt: []acp.ContentBlock{acp.TextBlock(text)}}, func(acp.MessageId) { accepted = true })
		return result, err, accepted
	}

	for _, reason := range []acp.StopReason{acp.StopReasonEndTurn, acp.StopReasonMaxTokens, acp.StopReasonMaxTurnRequests, acp.StopReasonRefusal, "_custom"} {
		if result, err, accepted := prompt(string(reason)); err != nil || result.StopReason != reason || !accepted {
			t.Fatalf("%s: %+v, %v, accepted %v", reason, result, err, accepted)
		}
	}
	// An agent that names no reason ended its turn.
	if result, err, _ := prompt("unspecified"); err != nil || result.StopReason != acp.StopReasonEndTurn {
		t.Fatalf("unspecified stop reason: %+v, %v", result, err)
	}

	// A turn that fails after the prompt was taken ends with the error stop
	// reason and the agent's error.
	var failure *acp.RequestError
	result, err, accepted := prompt("typed")
	if !errors.As(err, &failure) || failure.Code != 4711 || failure.Message != "quota" || string(failure.Data) != `{"left":0}` || result.StopReason != acp.StopReasonError || !accepted {
		t.Fatalf("typed error: %+v, %v, accepted %v", result, err, accepted)
	}
	result, err, accepted = prompt("plain")
	if !errors.As(err, &failure) || failure.Code != acp.CodeInternalError || failure.Message != "backend broke" || result.StopReason != acp.StopReasonError || !accepted {
		t.Fatalf("plain error: %+v, %v, accepted %v", result, err, accepted)
	}

	// A prompt the agent never took fails as a request: there was no turn.
	before := len(client.snapshot())
	result, err, accepted = prompt("refused")
	if !errors.As(err, &failure) || failure.Code != acp.CodeAuthRequired || result != (acp.TurnResult{}) || accepted || len(client.snapshot()) != before {
		t.Fatalf("refused prompt: %+v, %v, accepted %v", result, err, accepted)
	}
	if _, err := conn.Prompt(deadline(t), acp.PromptRequest{SessionId: "missing", Prompt: []acp.ContentBlock{acp.TextBlock("hi")}}, nil); !errors.As(err, &failure) || failure.Code != acp.CodeResourceNotFound {
		t.Fatalf("prompt for an unknown session = %v", err)
	}
	if _, err := conn.Prompt(deadline(t), acp.PromptRequest{SessionId: session}, nil); !errors.As(err, &failure) || failure.Code != acp.CodeInvalidParams {
		t.Fatalf("empty prompt = %v", err)
	}
}

func TestClientPromptCancellation(t *testing.T) {
	agent := &versionedAgent{model: "one"}
	started := make(chan string, 4)
	ended := make(chan string, 4)
	agent.prompt = func(ctx context.Context, p acp.PromptRequest) (acp.TurnResult, error) {
		text := p.Prompt[0].Text.Text
		if text != "unaccepted" {
			acp.PromptAccepted(ctx, "")
		}
		started <- text
		<-ctx.Done()
		ended <- text
		return acp.TurnResult{}, ctx.Err()
	}
	client := &testClient{}
	conn, _ := connectClient(t, agent, client)
	session := openSession(t, conn)
	type outcome struct {
		result acp.TurnResult
		err    error
	}
	run := func(ctx context.Context, text string) <-chan outcome {
		returned := make(chan outcome, 1)
		go func() {
			result, err := conn.Prompt(ctx, acp.PromptRequest{SessionId: session, Prompt: []acp.ContentBlock{acp.TextBlock(text)}}, nil)
			returned <- outcome{result, err}
		}()
		return returned
	}
	await := func(from <-chan outcome) outcome {
		t.Helper()
		select {
		case got := <-from:
			return got
		case <-time.After(5 * time.Second):
			t.Fatalf("the prompt did not return; updates: %v", client.kinds())
			panic("unreachable")
		}
	}
	receive := func(from <-chan string) string {
		t.Helper()
		select {
		case got := <-from:
			return got
		case <-time.After(5 * time.Second):
			t.Fatal("timed out")
			panic("unreachable")
		}
	}

	// session/cancel ends the turn; the prompt returns how it ended.
	turn := run(deadline(t), "cancelled by notification")
	receive(started)
	// Only one prompt waits for a session's turn at a time.
	if _, err := conn.Prompt(deadline(t), acp.PromptRequest{SessionId: session, Prompt: []acp.ContentBlock{acp.TextBlock("second")}}, nil); err == nil || !strings.Contains(err.Error(), "already pending") {
		t.Fatalf("second prompt on the session = %v", err)
	}
	if err := conn.Cancel(t.Context(), acp.CancelNotification{SessionId: session}); err != nil {
		t.Fatal(err)
	}
	if got := await(turn); got.err != nil || got.result.StopReason != acp.StopReasonCancelled {
		t.Fatalf("cancelled turn = %+v", got)
	}
	receive(ended)
	if kinds := client.kinds(); kinds[len(kinds)-1] != "state_update idle cancelled" {
		t.Fatalf("updates = %v", kinds)
	}

	// Ending the caller's context before the agent took the prompt withdraws
	// the request, and with it the turn.
	ctx, cancel := context.WithCancel(t.Context())
	turn = run(ctx, "unaccepted")
	receive(started)
	cancel()
	if got := await(turn); !errors.Is(got.err, context.Canceled) || got.result != (acp.TurnResult{}) {
		t.Fatalf("withdrawn prompt = %+v", got)
	}
	if got := receive(ended); got != "unaccepted" {
		t.Fatalf("turn %q ended", got)
	}

	// Once the prompt is taken, the context only ends the wait. The turn runs
	// on until it is cancelled.
	before := len(client.kinds())
	ctx, cancel = context.WithCancel(t.Context())
	turn = run(ctx, "abandoned")
	receive(started)
	cancel()
	if got := await(turn); !errors.Is(got.err, context.Canceled) {
		t.Fatalf("abandoned prompt = %+v", got)
	}
	select {
	case got := <-ended:
		t.Fatalf("turn %q ended with its caller's context", got)
	case <-time.After(20 * time.Millisecond):
	}
	if err := conn.Cancel(t.Context(), acp.CancelNotification{SessionId: session}); err != nil {
		t.Fatal(err)
	}
	receive(ended)
	// A request and its answer put the turn's last update behind us.
	if _, err := conn.ListSessions(deadline(t), acp.ListSessionsRequest{}); err != nil {
		t.Fatal(err)
	}
	for len(client.kinds()) < before+3 {
		time.Sleep(time.Millisecond)
	}
	if got, want := client.kinds()[before:], []string{"user_message", "state_update running", "state_update idle cancelled"}; !slices.Equal(got, want) {
		t.Fatalf("abandoned turn = %v", got)
	}
}

func TestClientPromptFailsWhenTheAgentDisconnects(t *testing.T) {
	agent := &versionedAgent{model: "one"}
	started := make(chan struct{})
	agent.prompt = func(ctx context.Context, p acp.PromptRequest) (acp.TurnResult, error) {
		acp.PromptAccepted(ctx, "")
		close(started)
		<-ctx.Done()
		return acp.TurnResult{}, ctx.Err()
	}
	conn, hangUp := connectClient(t, agent, &testClient{})
	session := openSession(t, conn)
	returned := make(chan error, 1)
	go func() {
		_, err := conn.Prompt(t.Context(), acp.PromptRequest{SessionId: session, Prompt: []acp.ContentBlock{acp.TextBlock("hi")}}, nil)
		returned <- err
	}()
	<-started
	hangUp()
	select {
	case err := <-returned:
		if !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("prompt after the disconnect = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the prompt outlived the connection")
	}
	select {
	case <-conn.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the connection did not end")
	}
	if conn.Err() == nil {
		t.Fatal("a closed connection reports no error")
	}
	if _, err := conn.SendPrompt(t.Context(), acp.PromptRequest{SessionId: session, Prompt: []acp.ContentBlock{acp.TextBlock("hi")}}); err == nil {
		t.Fatal("a prompt on a closed connection succeeded")
	}
}

// slowClient handles an update only once the agent's end of the stream was seen.
type slowClient struct {
	testClient
	gone <-chan struct{}
}

func (c *slowClient) SessionUpdate(ctx context.Context, p acp.SessionNotification) error {
	<-c.gone
	time.Sleep(20 * time.Millisecond)
	return c.testClient.SessionUpdate(ctx, p)
}

func TestClientPromptEndsWithAnUpdateReadBeforeTheDisconnect(t *testing.T) {
	agentIn, clientOut := io.Pipe()
	clientIn, agentOut := io.Pipe()
	defer clientOut.Close()
	go func() {
		defer agentOut.Close()
		var request struct {
			ID json.RawMessage `json:"id"`
		}
		if json.NewDecoder(agentIn).Decode(&request) != nil {
			return
		}
		fmt.Fprintf(agentOut, `{"jsonrpc":"2.0","id":%s,"result":{"messageId":"m"}}`+"\n", request.ID)
		fmt.Fprintln(agentOut, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"state_update","state":"idle","stopReason":"end_turn"}}}`)
	}()
	gone := make(chan struct{})
	conn := acp.NewClientSideConnection(&slowClient{gone: gone}, clientOut, clientIn)
	go func() { <-conn.Done(); close(gone) }()
	result, err := conn.Prompt(deadline(t), acp.PromptRequest{SessionId: "s", Prompt: []acp.ContentBlock{acp.TextBlock("hi")}}, nil)
	if err != nil || result.StopReason != acp.StopReasonEndTurn {
		t.Fatalf("turn = %+v, %v", result, err)
	}
}

func TestClientAnswersTheAgentsRequests(t *testing.T) {
	agent := &versionedAgent{model: "one"}
	agent.extension = func(_ context.Context, method string, params json.RawMessage) (any, error) {
		return map[string]any{"method": method, "params": params}, nil
	}
	client := &testClient{}
	client.permission = func(_ context.Context, p acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
		if p.Title != "Write a.txt" || p.Subject == nil || p.Subject.ToolCall == nil || p.Subject.ToolCall.ToolCall.ToolCallId != "write" || len(p.Options) != 2 || p.Options[1].Kind != acp.PermissionOptionKindRejectOnce {
			t.Errorf("permission request = %+v", p)
		}
		return acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeSelected(p.Options[0].OptionId)}, nil
	}
	client.elicitation = func(_ context.Context, p acp.CreateElicitationRequest) (acp.CreateElicitationResponse, error) {
		switch {
		case p.Form != nil:
			name := p.Form.RequestedSchema.Properties["name"].String
			if p.SessionId() != "s" || p.Form.Message != "Name?" || name == nil || *name.Title != "Name" || !slices.Equal(p.Form.RequestedSchema.Required, []string{"name"}) {
				t.Errorf("form = %+v", p.Form)
			}
			return acp.CreateElicitationResponse{Accept: &acp.CreateElicitationAccept{Content: map[string]acp.ElicitationContentValue{
				"name": acp.NewElicitationContentValueString("Ada"), "age": acp.NewElicitationContentValueInteger(36),
				"score": acp.NewElicitationContentValueNumber(0.5), "admin": acp.NewElicitationContentValueBoolean(true),
				"tags": acp.NewElicitationContentValueStringArray("a", "b"),
			}}}, nil
		case p.Url != nil:
			if p.Url.Url != "https://example.org/login" || p.Url.ElicitationId != "login-1" || p.Url.Request == nil || string(p.Url.Request.RequestId) != "17" {
				t.Errorf("url elicitation = %+v", p.Url)
			}
			return acp.CreateElicitationResponse{Decline: &acp.CreateElicitationDecline{}}, nil
		}
		return acp.CreateElicitationResponse{Cancel: &acp.CreateElicitationCancel{}}, nil
	}
	client.extension = func(_ context.Context, method string, params json.RawMessage) (any, error) {
		return method + string(params), nil
	}
	conn, _ := connectClient(t, agent, client)
	openSession(t, conn)
	ctx := deadline(t)

	call := acp.ToolCallUpdate{ToolCallId: "write", Title: acp.PatchSet("Write a.txt")}
	permission, err := agent.conn.RequestPermission(ctx, acp.RequestPermissionRequest{SessionId: "s", Subject: acp.ToolCallSubject(call), Options: []acp.PermissionOption{
		{OptionId: "yes", Name: "Allow", Kind: acp.PermissionOptionKindAllowOnce}, {OptionId: "no", Name: "Reject", Kind: acp.PermissionOptionKindRejectOnce},
	}})
	if err != nil || permission.Outcome.Selected == nil || permission.Outcome.Selected.OptionId != "yes" {
		t.Fatalf("permission = %+v, %v", permission, err)
	}

	form := acp.CreateElicitationRequest{Form: &acp.CreateElicitationForm{Message: "Name?", Session: &acp.ElicitationSessionScope{SessionId: "s"}, RequestedSchema: acp.ElicitationSchema{
		Properties: map[string]acp.ElicitationPropertySchema{"name": {String: &acp.ElicitationPropertySchemaString{Title: new("Name")}}},
		Required:   []string{"name"},
	}}}
	answer, err := agent.conn.CreateElicitation(ctx, form)
	if err != nil || answer.Accept == nil {
		t.Fatalf("form answer = %+v, %v", answer, err)
	}
	content := answer.Accept.Content
	if *content["name"].String != "Ada" || *content["age"].Integer != 36 || *content["score"].Number != 0.5 || !bool(*content["admin"].Boolean) || !slices.Equal(*content["tags"].StringArray, []string{"a", "b"}) {
		t.Fatalf("form content = %+v", content)
	}
	link := acp.CreateElicitationRequest{Url: &acp.CreateElicitationUrl{Message: "Log in", ElicitationId: "login-1", Url: "https://example.org/login", Request: &acp.ElicitationRequestScope{RequestId: json.RawMessage("17")}}}
	if answer, err := agent.conn.CreateElicitation(ctx, link); err != nil || answer.Decline == nil {
		t.Fatalf("url answer = %+v, %v", answer, err)
	}

	// Extension methods travel both ways over the same connection.
	echo, err := acp.SendRequest[map[string]json.RawMessage](conn.Connection(), ctx, "_example.org/echo", map[string]int{"n": 1})
	if err != nil || string(echo["method"]) != `"_example.org/echo"` || string(echo["params"]) != `{"n":1}` {
		t.Fatalf("extension call = %s, %v", echo, err)
	}
	_, err = acp.SendRequest[any](conn.Connection(), ctx, "example.org/unprefixed", nil)
	var failure *acp.RequestError
	if !errors.As(err, &failure) || failure.Code != acp.CodeMethodNotFound {
		t.Fatalf("unknown method = %v", err)
	}
}

func TestClientSessionRequests(t *testing.T) {
	deleted := 0
	base := &versionedAgent{model: "one", logins: []acp.AuthMethod{{Agent: &acp.AuthMethodAgent{MethodId: "agent", Name: "Agent"}}}, fork: func(_ context.Context, p acp.ForkSessionRequest) (acp.ForkSessionResponse, error) {
		return acp.ForkSessionResponse{SessionId: p.SessionId + "-fork"}, nil
	}}
	agent := &deletingAgent{versionedAgent: base, advertise: true, deleted: &deleted}
	client := &testClient{}
	conn, _ := connectClient(t, agent, client)
	ctx := deadline(t)
	initialized, err := conn.Initialize(ctx, acp.InitializeRequest{Info: acp.Implementation{Name: "client", Version: "1"}})
	if err != nil {
		t.Fatal(err)
	}
	session := initialized.Capabilities.Session
	if session.Fork == nil || session.Delete == nil || session.Mcp == nil || session.Mcp.Stdio == nil || session.Mcp.Http != nil || session.Prompt == nil || initialized.AuthMethods == nil {
		t.Fatalf("initialize = %+v", initialized)
	}
	if _, err := conn.Login(ctx, acp.LoginRequest{MethodId: "agent"}); err != nil {
		t.Fatal(err)
	}
	var refused *acp.RequestError
	if _, err := conn.Login(ctx, acp.LoginRequest{MethodId: "other"}); !errors.As(err, &refused) || refused.Code != acp.CodeInvalidParams {
		t.Fatalf("login with an unknown method = %v", err)
	}
	if _, err := conn.Logout(ctx, acp.LogoutRequest{}); err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	created, err := conn.NewSession(ctx, acp.NewSessionRequest{Cwd: cwd, McpServers: []acp.McpServer{{Stdio: &acp.McpServerStdio{Name: "tools", Command: filepath.Join(cwd, "tools"), Args: []string{"serve"}}}}})
	if err != nil || created.SessionId != "s" || len(created.ConfigOptions) != 2 || created.ConfigOptions[1].ID() != acp.ModeConfigID {
		t.Fatalf("session/new = %+v, %v", created, err)
	}
	changed, err := conn.SetSessionConfigOption(ctx, acp.SetSessionConfigOptionRequest{ValueId: &acp.SetSessionConfigOptionValueId{SessionId: "s", ConfigId: acp.ModeConfigID, Value: "plan"}})
	if err != nil || len(changed.ConfigOptions) != 2 || changed.ConfigOptions[1].Select.CurrentValue != "plan" {
		t.Fatalf("session/set_config_option = %+v, %v", changed, err)
	}
	if kinds := client.kinds(); !slices.Equal(kinds, []string{"config_option_update"}) {
		t.Fatalf("updates = %v", kinds)
	}
	listed, err := conn.ListSessions(ctx, acp.ListSessionsRequest{Cwd: &cwd})
	if err != nil || listed.Sessions == nil {
		t.Fatalf("session/list = %+v, %v", listed, err)
	}
	forked, err := conn.ForkSession(ctx, acp.ForkSessionRequest{SessionId: "s", Cwd: cwd})
	if err != nil || forked.SessionId != "s-fork" {
		t.Fatalf("session/fork = %+v, %v", forked, err)
	}
	resumed, err := conn.ResumeSession(ctx, acp.ResumeSessionRequest{SessionId: "s", Cwd: cwd, ReplayFrom: &acp.ReplayFrom{Start: &acp.ReplayFromStart{}}})
	if err != nil || len(resumed.ConfigOptions) != 2 {
		t.Fatalf("session/resume = %+v, %v", resumed, err)
	}
	// The replay is complete, and the session's state known, when the
	// request returns.
	want := []string{"config_option_update", "agent_message", "agent_message_chunk", "agent_message_chunk", "cursor_update", "replay_complete", "session_info_update", "state_update idle"}
	if kinds := client.kinds(); !slices.Equal(kinds, want) {
		t.Fatalf("updates after the replay = %v", kinds)
	}
	if _, err := conn.CloseSession(ctx, acp.CloseSessionRequest{SessionId: "s-fork"}); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.DeleteSession(ctx, acp.DeleteSessionRequest{SessionId: "s"}); err != nil || deleted != 1 {
		t.Fatalf("session/delete = %v, deleted %d", err, deleted)
	}
	var failure *acp.RequestError
	if _, err := conn.SendPrompt(ctx, acp.PromptRequest{SessionId: "s", Prompt: []acp.ContentBlock{acp.TextBlock("hi")}}); !errors.As(err, &failure) || failure.Code != acp.CodeResourceNotFound {
		t.Fatalf("prompt for a deleted session = %v", err)
	}
	var data acp.SessionNotFoundErrorData
	if err := json.Unmarshal(failure.Data, &data); err != nil || data.SessionId != "s" {
		t.Fatalf("error data = %s", failure.Data)
	}
}
