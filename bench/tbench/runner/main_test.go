package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

func TestHarborReceivesUpdatesAndUsageFromIdle(t *testing.T) {
	server, peer := net.Pipe()
	defer server.Close()
	defer peer.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var events bytes.Buffer
	conn := acp.NewClientSideConnection(&client{events: json.NewEncoder(&events)}, peer, peer)
	var agent *acp.Connection
	agent = acp.NewConnection(func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		switch method {
		case acp.MethodInitialize:
			var req acp.InitializeRequest
			if json.Unmarshal(params, &req) != nil || req.ProtocolVersion != 2 {
				return nil, acp.NewInvalidParams("expected ACP v2")
			}
			return json.RawMessage(`{"protocolVersion":2,"info":{"name":"test","version":"1"},"capabilities":{"session":{}}}`), nil
		case acp.MethodSessionNew:
			return json.RawMessage(`{"sessionId":"s"}`), nil
		case acp.MethodSessionSetConfigOption:
			var option acp.SetSessionConfigOptionRequest
			if err := json.Unmarshal(params, &option); err != nil || option.ValueId == nil ||
				option.ValueId.SessionId != "s" || option.ValueId.ConfigId != "unattended" || option.ValueId.Value != "on" {
				return nil, acp.NewInvalidParams("expected unattended on for session s")
			}
			return json.RawMessage(`{"configOptions":[]}`), nil
		case acp.MethodSessionPrompt:
			for _, update := range []string{
				`{"sessionUpdate":"agent_message_chunk","messageId":"a","content":{"type":"text","text":"Done"}}`,
				`{"sessionUpdate":"state_update","state":"idle","stopReason":"end_turn","usage":{"totalTokens":15,"inputTokens":1,"outputTokens":2,"cachedReadTokens":8,"cachedWriteTokens":3,"thoughtTokens":1}}`,
			} {
				raw := json.RawMessage(`{"sessionId":"s","update":` + update + `}`)
				if err := agent.SendNotification(ctx, acp.MethodSessionUpdate, raw); err != nil {
					return nil, err
				}
			}
			return json.RawMessage(`{"messageId":"input"}`), nil
		}
		return nil, acp.NewMethodNotFound(method)
	}, server, server)

	dir := t.TempDir()
	if err := runTurn(ctx, conn, "/app", dir, "test task"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "acp-summary.json"))
	if err != nil {
		t.Fatal(err)
	}
	var summary struct {
		Instruction string
		Response    struct {
			Usage acp.Usage
		} `json:"prompt_response"`
	}
	if err := json.Unmarshal(raw, &summary); err != nil {
		t.Fatal(err)
	}
	u := summary.Response.Usage
	if summary.Instruction != "test task" || u.InputTokens != 12 || u.OutputTokens != 3 || u.CachedReadTokens == nil || *u.CachedReadTokens != 8 {
		t.Fatalf("unexpected summary %s", raw)
	}
	var event struct {
		Type    string `json:"event_type"`
		Payload acp.SessionNotification
	}
	if err := json.NewDecoder(&events).Decode(&event); err != nil || event.Type != "session_update" || event.Payload.Update.AgentMessageChunk == nil {
		t.Fatalf("first event = %+v, err = %v", event, err)
	}
}

func TestDisposableRunnerOnlyAllowsOneTimePermissions(t *testing.T) {
	c := &client{}
	r := acp.RequestPermissionRequest{Options: []acp.PermissionOption{
		{Kind: acp.PermissionOptionKindAllowAlways, OptionId: "always"},
		{Kind: acp.PermissionOptionKindAllowOnce, OptionId: "once"},
	}}
	p, err := c.RequestPermission(t.Context(), r)
	if err != nil || p.Outcome.Selected == nil || p.Outcome.Selected.OptionId != "once" {
		t.Fatalf("permission = %+v, err = %v", p, err)
	}
	r.Options = r.Options[:1]
	if p, err := c.RequestPermission(t.Context(), r); err != nil || p.Outcome.Cancelled == nil {
		t.Fatalf("without one-time option = %+v, err = %v", p, err)
	}
}
