package main

import (
	"context"
	"encoding/json"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/coder/acp-go-sdk"
)

func TestBenchmarkTracksACompleteV2Turn(t *testing.T) {
	server, peer := net.Pipe()
	defer server.Close()
	defer peer.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	client := newBenchClient(peer, peer)
	configured := make(chan json.RawMessage, 1)
	var agent *acp.Connection
	agent = acp.NewConnection(func(ctx context.Context, method string, raw json.RawMessage) (any, *acp.RequestError) {
		switch method {
		case "initialize":
			var params struct{ ProtocolVersion int }
			if json.Unmarshal(raw, &params) != nil || params.ProtocolVersion != 2 {
				return nil, acp.NewInvalidParams("v2 required")
			}
			return map[string]any{"protocolVersion": 2, "info": map[string]string{"name": "fixture", "version": "1"}, "capabilities": map[string]any{"session": map[string]any{}}}, nil
		case "session/new":
			return json.RawMessage(`{"sessionId":"s","configOptions":[{"type":"select","configId":"workflow","category":"mode","options":[{"groupId":"modes","options":[{"value":"plan"}]}]}]}`), nil
		case "session/set_config_option":
			configured <- raw
			return struct{}{}, nil
		case "session/prompt":
			for _, update := range []string{
				`{"sessionUpdate":"agent_thought_chunk","messageId":"thought","content":{"type":"text","text":"thinking"}}`,
				`{"sessionUpdate":"tool_call_update","toolCallId":"read","status":"in_progress"}`,
				`{"sessionUpdate":"tool_call_update","toolCallId":"read","status":"completed"}`,
				`{"sessionUpdate":"agent_message","messageId":"a","content":[{"type":"text","text":"old"}]}`,
				`{"sessionUpdate":"agent_message","messageId":"a","content":[{"type":"text","text":"new"}]}`,
				`{"sessionUpdate":"agent_message_chunk","messageId":"a","content":{"type":"text","text":" text"}}`,
				`{"sessionUpdate":"state_update","state":"idle","stopReason":"end_turn","usage":{"totalTokens":3,"inputTokens":2,"outputTokens":1}}`,
			} {
				if err := agent.SendNotification(ctx, "session/update", map[string]any{"sessionId": "s", "update": json.RawMessage(update)}); err != nil {
					return nil, acp.NewInternalError(err.Error())
				}
			}
			return map[string]string{"messageId": "input"}, nil
		}
		return nil, acp.NewMethodNotFound(method)
	}, server, server)
	if _, err := client.Initialize(ctx, &acp.Implementation{Name: "bench", Version: "1"}, map[string]any{}); err != nil {
		t.Fatal(err)
	}
	session, err := acp.SendRequest[benchSession](client.Connection, ctx, "session/new", map[string]any{"cwd": t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := client.setMode(ctx, session, "plan"); err != nil {
		t.Fatal(err)
	}
	var setting struct{ Type, ConfigId, Value string }
	if err := json.Unmarshal(<-configured, &setting); err != nil || setting.Type != "id" || setting.ConfigId != "workflow" || setting.Value != "plan" {
		t.Fatalf("mode request = %+v, err = %v", setting, err)
	}
	turn := client.runTurn(ctx, session.SessionId, "sample", "go")
	if turn.Error != "" || turn.StopReason != "end_turn" || turn.Usage == nil || turn.Usage.TotalTokens != 3 || turn.FinalText != "new text" {
		t.Fatalf("turn = %+v", turn)
	}
	var events []string
	for _, event := range turn.Events {
		events = append(events, event.Kind)
	}
	if !slices.Equal(events, []string{"first_thought", "tool_start", "tool_update", "first_message"}) {
		t.Fatalf("events = %v", events)
	}
}
