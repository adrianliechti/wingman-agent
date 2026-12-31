package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/acp/internal/acptest"
	"github.com/adrianliechti/wingman-agent/pkg/code"
)

func TestACPSteeringRequiresAnActiveSessionAndTurn(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client := acptest.Connect(t, newContractAgent(t), &liveClient{})
	init, err := client.Initialize(ctx, acp.InitializeRequest{Info: liveClientInfo})
	if err != nil {
		t.Fatal(err)
	}
	if caps, _ := init.Meta[acp.SteeringMetaKey].(acp.Meta); caps["supported"] != true {
		t.Fatalf("steering capability missing: %+v", init.Meta)
	}
	session, err := client.NewSession(ctx, acp.NewSessionRequest{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	id := session.SessionId
	content := []acp.ContentBlock{acp.TextBlock("correction")}
	send := func(p acp.PromptRequest) (acp.SteeringResponse, error) {
		return acp.SendRequest[acp.SteeringResponse](client.Connection(), ctx, acp.MethodSessionSteering, p)
	}
	req := acp.PromptRequest{SessionId: id, Prompt: content}
	if reply, err := send(req); err != nil || reply.Outcome != "promptRequired" || reply.Reason != "noRunningTurn" {
		t.Fatalf("idle steer = %+v, %v", reply, err)
	}
	checkError := func(p acp.PromptRequest, want int) {
		t.Helper()
		_, err := send(p)
		if rpc, ok := errors.AsType[*acp.RequestError](err); !ok || rpc.Code != want {
			t.Fatalf("steering %+v: got %v, want RPC error %d", p, err, want)
		}
	}
	checkError(acp.PromptRequest{SessionId: "unknown", Prompt: content}, acp.CodeResourceNotFound)
	checkError(acp.PromptRequest{SessionId: id}, acp.CodeInvalidParams)
	checkError(acp.PromptRequest{Prompt: content}, acp.CodeInvalidParams)
	checkError(acp.PromptRequest{SessionId: id, Prompt: content,
		Meta: acp.Meta{acp.SteeringMetaKey: acp.Meta{"idleBehavior": "start"}}}, acp.CodeInvalidParams)
	if _, err := client.CloseSession(ctx, acp.CloseSessionRequest{SessionId: id}); err != nil {
		t.Fatal(err)
	}
	checkError(req, acp.CodeResourceNotFound)
}

func TestSessionSteerCorrelatesWithActiveCodexTurn(t *testing.T) {
	agentIO, serverIO := net.Pipe()
	t.Cleanup(func() {
		_ = agentIO.Close()
		_ = serverIO.Close()
	})

	rpc := newRPCClient(agentIO, agentIO)
	client := newCodexClient(rpc)
	rpc.start()
	s := newSession("thread-1", "", "", nil)
	s.currentTurnID = "turn-7"

	params := make(chan turnSteerParams, 1)
	go func() {
		scanner := bufio.NewScanner(serverIO)
		if !scanner.Scan() {
			return
		}
		var request rpcMessage
		if json.Unmarshal(scanner.Bytes(), &request) != nil {
			return
		}
		var p turnSteerParams
		if request.Method != "turn/steer" || json.Unmarshal(request.Params, &p) != nil {
			return
		}
		params <- p
		result, _ := json.Marshal(turnSteerResponse{TurnID: "turn-7"})
		response, _ := json.Marshal(rpcMessage{Jsonrpc: "2.0", ID: request.ID, Result: result})
		_, _ = serverIO.Write(append(response, '\n'))
	}()

	err := s.steer(context.Background(), client, []acp.ContentBlock{acp.TextBlock("guide")}, "message-9")
	if err != nil {
		t.Fatal(err)
	}
	got := <-params
	if got.ThreadID != "thread-1" || got.ExpectedTurnID != "turn-7" || got.ClientUserMessageID != "message-9" {
		t.Fatalf("steer params = %#v", got)
	}
	if len(got.Input) != 1 {
		t.Fatalf("steer input = %#v", got.Input)
	}
	b, _ := json.Marshal(got.Input[0])
	var input struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(b, &input) != nil || input.Type != "text" || input.Text != "guide" {
		t.Fatalf("steer input = %s", b)
	}
}

func TestSessionSteerRequiresActiveTurn(t *testing.T) {
	s := newSession("thread-1", "", "", nil)
	if err := s.steer(context.Background(), nil, []acp.ContentBlock{acp.TextBlock("guide")}, "message-9"); !errors.Is(err, code.ErrNoActiveTurn) {
		t.Fatalf("steer error = %v", err)
	}
}

func TestClassifySteerError(t *testing.T) {
	for _, message := range []string{
		"no active turn to steer",
		"expected active turn id `old` but found `new`",
		"cannot steer a review turn",
		"cannot steer a compact turn",
	} {
		err := classifySteerError(&rpcError{Code: -32600, Message: message})
		if !errors.Is(err, code.ErrTurnNotSteerable) {
			t.Fatalf("%q should become a follow-up, got %v", message, err)
		}
	}
	original := &rpcError{Code: -32603, Message: "internal error"}
	if err := classifySteerError(original); err != original {
		t.Fatalf("unexpected error should not retry the message, got %v", err)
	}
}
