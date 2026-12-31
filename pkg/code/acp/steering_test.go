package acp

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
)

// Hold back session/prompt acceptance, then give the model no output at
// all. Only the acknowledgement can wake the queued corrections.
func TestSteeringBeforeFirstOutput(t *testing.T) {
	t.Run("open", func(t *testing.T) { testEarlySteering(t, false) })
	t.Run("finished_silently", func(t *testing.T) { testEarlySteering(t, true) })
}

func testEarlySteering(t *testing.T, finished bool) {
	testenv.WingmanHome(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	starting, accept := make(chan struct{}), make(chan struct{})
	delivered := make(chan string, 3)
	peer := &adapterProtocolAgent{}
	peer.promptFn = func(ctx context.Context, p acp.PromptRequest) (acp.TurnResult, error) {
		if p.Prompt[0].Text.Text != "initial" {
			// Only a turn that finished before the corrections could be
			// inserted can be followed by separate prompts.
			delivered <- p.Prompt[0].Text.Text
			return acp.TurnResult{StopReason: acp.StopReasonEndTurn}, nil
		}
		close(starting)
		select {
		case <-ctx.Done():
			return acp.TurnResult{}, ctx.Err()
		case <-accept:
		}
		acp.PromptAccepted(ctx, "")
		if finished {
			return acp.TurnResult{StopReason: acp.StopReasonEndTurn}, nil
		}
		var got []string
		for len(got) < 2 {
			select {
			case <-ctx.Done():
				return acp.TurnResult{}, ctx.Err()
			case text := <-delivered:
				got = append(got, text)
			}
		}
		if !slices.Equal(got, []string{"one", "two"}) {
			return acp.TurnResult{}, errors.New("corrections out of order")
		}
		return acp.TurnResult{StopReason: acp.StopReasonEndTurn}, nil
	}
	a := newAdapterForTest(t, peer)
	a.steer = func(_ context.Context, _ acp.SessionId, blocks []acp.ContentBlock, _ string) error {
		if finished {
			return code.ErrNoActiveTurn
		}
		delivered <- blocks[0].Text.Text
		return nil
	}
	id, err := a.NewSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan code.TurnEvent, 3)
	turns := code.NewTurnManager(ctx, a, func(e code.TurnEvent) {
		if e.Executed {
			done <- e
		}
	})
	defer turns.Close()
	if _, err := turns.Submit(ctx, id, code.TurnInput{ID: "start", Content: []harness.Content{{Text: "initial"}}}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-starting:
	case <-ctx.Done():
		t.Fatal("prompt did not start")
	}
	for _, text := range []string{"one", "two"} {
		got, err := turns.Submit(ctx, id, code.TurnInput{
			ID: text, Content: []harness.Content{{Text: text}}, Intent: code.TurnInputSteer, Wait: true,
		})
		if err != nil || got.State != code.TurnInputQueued || got.Intent != code.TurnInputSteer {
			t.Fatalf("early steer %q = %+v, %v", text, got, err)
		}
	}
	close(accept)
	want := []string{"start"}
	if finished {
		want = append(want, "one", "two")
	}
	for _, inputID := range want {
		select {
		case ev := <-done:
			if ev.State != code.TurnInputCompleted || ev.InputID != inputID {
				t.Fatalf("expected completed %s, got %+v", inputID, ev)
			}
		case <-ctx.Done():
			t.Fatalf("waiting for %s, queue = %+v", inputID, turns.Snapshot(id))
		}
	}
	if finished && (len(delivered) != 2 || <-delivered != "one" || <-delivered != "two") {
		t.Fatal("expected two separate prompts in order")
	}
	if snap := turns.Snapshot(id); len(snap.Inputs) != 0 {
		t.Fatalf("corrections left in the queue: %+v", snap)
	}
}

func TestSteeringCapability(t *testing.T) {
	for _, tc := range []struct {
		version   string
		supported any
		want      bool
	}{
		{"2.18.0", true, true},
		{"2.4.0", true, true},
		{"2.3.0", true, false},
		{"unknown", true, false},
		{"2.18.0", false, false},
		{"2.18.0", "true", false},
		{"2.18.0", nil, false},
	} {
		resp := acp.InitializeResponse{
			Info: acp.Implementation{Name: "@agentclientprotocol/codex-acp", Version: tc.version},
			Meta: acp.Meta{"steering": acp.Meta{"supported": tc.supported}},
		}
		if (steeringKey(resp) != "") != tc.want {
			t.Errorf("version %s supported=%#v, want %v", tc.version, tc.supported, tc.want)
		}
	}
}

// A peer without the in-process Steer method, like an agents.json process.
type steeringPeer struct {
	*adapterProtocolAgent
	outcome string
}

func (p *steeringPeer) Initialize(ctx context.Context, req acp.InitializeRequest) (acp.InitializeResponse, error) {
	resp, err := p.adapterProtocolAgent.Initialize(ctx, req)
	resp.Meta = acp.Meta{"steering": acp.Meta{"supported": true}}
	return resp, err
}

func (p *steeringPeer) HandleExtensionMethod(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	if method != "_session/steering" || p.outcome == "unsupported" {
		return nil, acp.NewMethodNotFound(method)
	}
	var req acp.PromptRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	steer, _ := req.Meta["steering"].(map[string]any)
	if req.SessionId != "new-1" || steer["idleBehavior"] != "promptRequired" || len(req.Prompt) != 2 || req.Prompt[0].Text == nil || req.Prompt[0].Text.Text != "correction" || req.Prompt[1].Image == nil {
		return nil, acp.NewInvalidParams("incorrect session, content or idle behavior")
	}
	switch p.outcome {
	case "injected":
		// Some peers echo the input before replying to the request.
		if err := p.update(ctx, req.SessionId, acp.UpdateUserMessageText("correction")); err != nil {
			return nil, err
		}
	case "error":
		return nil, acp.NewInternalError("unknown delivery")
	case "missing":
		return struct{}{}, nil
	}
	return map[string]string{"outcome": p.outcome}, nil
}

func TestRemoteSteering(t *testing.T) {
	for _, outcome := range []string{"injected", "startedNewTurn", "promptRequired", "unsupported", "failed", "error", "unexpected", "missing"} {
		t.Run(outcome, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			release := make(chan struct{})
			peer := &steeringPeer{adapterProtocolAgent: &adapterProtocolAgent{}, outcome: outcome}
			peer.promptFn = func(ctx context.Context, req acp.PromptRequest) (acp.TurnResult, error) {
				if err := peer.update(ctx, req.SessionId, acp.UpdateAgentMessageText("before")); err != nil {
					return acp.TurnResult{}, err
				}
				select {
				case <-ctx.Done():
					return acp.TurnResult{}, ctx.Err()
				case <-release:
				}
				return acp.TurnResult{StopReason: acp.StopReasonEndTurn}, peer.update(ctx, req.SessionId, acp.UpdateAgentMessageText("after"))
			}
			a, tap := newTappedAdapterForTest(t, peer)
			id, err := a.NewSession(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !a.TurnFeatures(id).Steer {
				t.Fatal("advertised steering unavailable")
			}
			stream, err := a.Send(ctx, id, []harness.Content{{Text: "first"}})
			if err != nil {
				t.Fatal(err)
			}
			accepted := outcome == "injected" || outcome == "startedNewTurn"
			steered := false
			for msg, err := range stream {
				if err != nil {
					t.Fatal(err)
				}
				if steered || len(msg.Content) == 0 || msg.Content[0].Text != "before" {
					continue
				}
				steered = true
				err = a.Steer(ctx, id, code.TurnInput{ID: "second", Content: []harness.Content{{
					Text: "correction", File: &harness.File{Name: "pixel.png", Data: "data:image/png;base64,AA=="},
				}}})
				close(release)
				retry := outcome == "promptRequired" || outcome == "unsupported"
				if (err == nil) != accepted || errors.Is(err, code.ErrTurnNotSteerable) != retry || errors.Is(err, code.ErrNoActiveTurn) {
					t.Fatalf("steer returned %v, want accepted=%v, queue=%v", err, accepted, retry)
				}
			}
			if !steered || tap.sent("session/prompt") != 1 || tap.sent("_session/steering") != 1 {
				t.Fatal("expected one prompt and one steering request")
			}
			var corrections int
			for _, msg := range a.Messages(id) {
				if msg.Role == harness.RoleUser && msg.Content[0].Text == "correction" {
					corrections++
					if msg.InputID != "second" || msg.Content[0].File == nil {
						t.Fatalf("missing original id or attachment: %+v", msg)
					}
				}
			}
			if accepted && corrections != 1 || !accepted && corrections != 0 {
				t.Fatalf("persisted %d corrections", corrections)
			}
		})
	}
}
