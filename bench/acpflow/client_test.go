package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

func TestModelMetadataWarningDoesNotCountAsAResponse(t *testing.T) {
	const warning = "Warning: Model metadata for `custom` not found. Defaulting to fallback metadata.\n\n"
	c := &benchClient{start: time.Now(), messages: make(map[acp.MessageId]*strings.Builder)}
	c.addMessage("a", warning, false)
	c.addMessage("a", " ", false)
	c.addMessage("a", "Warning: this operation deletes files.", false)
	if len(c.events) != 2 || c.events[0].Kind != "client_warning" || c.events[1].Kind != "first_message" {
		t.Fatalf("events = %+v", c.events)
	}
	if !strings.HasPrefix(c.messages["a"].String(), warning) {
		t.Error("diagnostic lost from transcript")
	}
	old := benchResult{Events: []timedEvent{
		{Kind: "first_message", AtMS: 13, Preview: warning},
		{Kind: "tool_start", AtMS: 950},
	}}
	if ms, ok := old.firstAction(); !ok || ms != 950 {
		t.Errorf("legacy first action = %d, %t", ms, ok)
	}
}

func TestBenchmarkTracksACompleteV2Turn(t *testing.T) {
	server, peer := net.Pipe()
	defer server.Close()
	defer peer.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	client := newBenchClient(peer, peer)
	configured := make(chan json.RawMessage, 1)
	// The agent answers with wire messages, so the client is held to the
	// protocol as any agent writes it.
	var agent *acp.Connection
	agent = acp.NewConnection(func(ctx context.Context, method string, raw json.RawMessage) (any, error) {
		switch method {
		case acp.MethodInitialize:
			var params acp.InitializeRequest
			if json.Unmarshal(raw, &params) != nil || params.ProtocolVersion != 2 {
				return nil, acp.NewInvalidParams("v2 required")
			}
			return json.RawMessage(`{"protocolVersion":2,"info":{"name":"fixture","version":"1"},"capabilities":{"session":{}}}`), nil
		case acp.MethodSessionNew:
			return json.RawMessage(`{"sessionId":"s","configOptions":[{"type":"select","configId":"workflow","name":"Workflow","category":"mode","currentValue":"agent","options":[{"groupId":"modes","name":"Modes","options":[{"value":"agent","name":"Agent"},{"value":"plan","name":"Plan"}]}]}]}`), nil
		case acp.MethodSessionSetConfigOption:
			configured <- raw
			return json.RawMessage(`{"configOptions":[]}`), nil
		case acp.MethodSessionPrompt:
			for _, update := range []string{
				`{"sessionUpdate":"agent_thought_chunk","messageId":"thought","content":{"type":"text","text":"thinking"}}`,
				`{"sessionUpdate":"tool_call_update","toolCallId":"read","title":"Read a.go","status":"in_progress","rawInput":{"path":"a.go"}}`,
				`{"sessionUpdate":"tool_call_update","toolCallId":"read","status":"completed","rawOutput":{"lines":3}}`,
				`{"sessionUpdate":"tool_call_update","toolCallId":"list","name":null,"title":"List","kind":null,"status":"pending","content":null,"locations":null,"rawInput":null,"rawOutput":null,"_meta":null}`,
				`{"sessionUpdate":"agent_message","messageId":"a","content":[{"type":"text","text":"old"}]}`,
				`{"sessionUpdate":"agent_message","messageId":"a","content":[{"type":"text","text":"new"}]}`,
				`{"sessionUpdate":"agent_message_chunk","messageId":"a","content":{"type":"text","text":" text"}}`,
				`{"sessionUpdate":"agent_message","messageId":"a"}`,
				`{"sessionUpdate":"agent_message","messageId":"b","content":[{"type":"text","text":"dropped"}]}`,
				`{"sessionUpdate":"agent_message","messageId":"b","content":null}`,
				`{"sessionUpdate":"state_update","state":"idle","stopReason":"end_turn","usage":{"totalTokens":3,"inputTokens":2,"outputTokens":1}}`,
			} {
				if err := agent.SendNotification(ctx, acp.MethodSessionUpdate, json.RawMessage(`{"sessionId":"s","update":`+update+`}`)); err != nil {
					return nil, err
				}
			}
			return json.RawMessage(`{"messageId":"input"}`), nil
		}
		return nil, acp.NewMethodNotFound(method)
	}, server, server)
	if _, err := client.Initialize(ctx, acp.InitializeRequest{Info: acp.Implementation{Name: "bench", Version: "1"}, Capabilities: &acp.ClientCapabilities{}}); err != nil {
		t.Fatal(err)
	}
	session, err := client.NewSession(ctx, acp.NewSessionRequest{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := client.setMode(ctx, session, "plan"); err != nil {
		t.Fatal(err)
	}
	var setting acp.SetSessionConfigOptionRequest
	if err := json.Unmarshal(<-configured, &setting); err != nil || setting.ValueId == nil || setting.ValueId.SessionId != "s" || setting.ValueId.ConfigId != "workflow" || setting.ValueId.Value != "plan" {
		t.Fatalf("mode request = %+v, err = %v", setting.ValueId, err)
	}
	turn := client.runTurn(ctx, session.SessionId, "sample", "go")
	if turn.Error != "" || turn.StopReason != "end_turn" || turn.Usage == nil || turn.Usage.TotalTokens != 3 || turn.FinalText != "new text" {
		t.Fatalf("turn = %+v", turn)
	}
	for i := range turn.Events {
		turn.Events[i].AtMS = 0
	}
	if want := []timedEvent{
		{Kind: "first_thought", Preview: "thinking"},
		{Kind: "tool_start", ID: "read", Title: "Read a.go", Status: "in_progress", Preview: `{"path":"a.go"}`},
		{Kind: "tool_update", ID: "read", Status: "completed", Preview: `{"lines":3}`},
		{Kind: "tool_start", ID: "list", Title: "List", Status: "pending", Preview: "null"},
		{Kind: "first_message", Preview: "old"},
	}; !slices.Equal(turn.Events, want) {
		t.Fatalf("events = %+v", turn.Events)
	}
}

func TestBenchmarkAnswersTheAgentWithoutAPerson(t *testing.T) {
	server, peer := net.Pipe()
	defer server.Close()
	defer peer.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	newBenchClient(peer, peer)
	agent := acp.NewConnection(nil, server, server)

	permission := func(options string) acp.RequestPermissionOutcome {
		t.Helper()
		response, err := acp.SendRequest[acp.RequestPermissionResponse](agent, ctx, acp.MethodSessionRequestPermission, json.RawMessage(`{"sessionId":"s","title":"Run the tests","options":`+options+`}`))
		if err != nil {
			t.Fatal(err)
		}
		return response.Outcome
	}
	if outcome := permission(`[{"optionId":"allow","name":"Allow","kind":"allow_once"},{"optionId":"reject","name":"Reject","kind":"reject_once"}]`); outcome.Selected == nil || outcome.Selected.OptionId != "allow" {
		t.Fatalf("outcome with options = %+v", outcome)
	}
	if outcome := permission(`[]`); outcome.Cancelled == nil {
		t.Fatalf("outcome without options = %+v", outcome)
	}

	_, err := acp.SendRequest[acp.CreateElicitationResponse](agent, ctx, acp.MethodElicitationCreate, json.RawMessage(`{"mode":"form","sessionId":"s","message":"Which one?","requestedSchema":{"type":"object","properties":{}}}`))
	var refused *acp.RequestError
	if !errors.As(err, &refused) || refused.Code != acp.CodeMethodNotFound {
		t.Fatalf("elicitation error = %v", err)
	}
}
