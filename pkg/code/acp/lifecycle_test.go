package acp

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
)

func TestCancelledTurnDrainsLateUpdatesBeforeNextPrompt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peer := &adapterProtocolAgent{}
		started, cancelled, finish := make(chan struct{}), make(chan struct{}), make(chan struct{})
		peer.promptFn = func(ctx context.Context, p acp.PromptRequest) (acp.TurnResult, error) {
			if p.Prompt[0].Text.Text == "first" {
				close(started)
				// The host's cancellation ends the context of the turn.
				<-ctx.Done()
				close(cancelled)
				_ = peer.update(context.WithoutCancel(ctx), p.SessionId, acp.UpdateAgentMessageText("stale"))
				<-finish
				return acp.TurnResult{StopReason: acp.StopReasonCancelled}, nil
			}
			_ = peer.update(ctx, p.SessionId, acp.UpdateAgentMessageText("fresh"))
			return acp.TurnResult{StopReason: acp.StopReasonEndTurn}, nil
		}
		a, tap := newTappedAdapterForTest(t, peer)
		id, err := a.NewSession(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		stream, err := a.Send(ctx, id, []harness.Content{{Text: "first"}})
		if err != nil {
			t.Fatal(err)
		}
		completed := make(chan error, 1)
		go func() {
			var last error
			for _, err := range stream {
				last = err
			}
			completed <- last
		}()
		<-started
		cancel()
		<-cancelled
		synctest.Wait()
		if _, err := a.Send(context.Background(), id, []harness.Content{{Text: "too soon"}}); !errors.Is(err, code.ErrTurnInProgress) {
			t.Fatalf("next prompt started before cancellation drained: %v", err)
		}
		close(finish)
		if err := <-completed; !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel = %v", err)
		}
		next, err := a.Send(context.Background(), id, []harness.Content{{Text: "second"}})
		if err != nil {
			t.Fatal(err)
		}
		var text string
		for msg, err := range next {
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range msg.Content {
				text += c.Text
			}
		}
		if text != "fresh" {
			t.Fatalf("next turn received %q", text)
		}
		for _, m := range a.Messages(id) {
			for _, c := range m.Content {
				if strings.Contains(c.Text, "stale") {
					t.Fatal("late cancelled output entered history")
				}
			}
		}
		// The agent read the cancellation before the prompt it answered next.
		if cancels := tap.sent(acp.MethodSessionCancel); cancels != 1 {
			t.Fatalf("cancel count = %d", cancels)
		}
	})
}

func TestReaderThatStartsLateReceivesTheWholeBurst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const chunks = 5000
		peer := &adapterProtocolAgent{}
		sent := make(chan struct{})
		peer.promptFn = func(ctx context.Context, p acp.PromptRequest) (acp.TurnResult, error) {
			defer close(sent)
			for range chunks {
				if err := peer.update(ctx, p.SessionId, acp.UpdateAgentMessageText("x")); err != nil {
					return acp.TurnResult{}, err
				}
			}
			return acp.TurnResult{StopReason: acp.StopReasonEndTurn}, nil
		}
		a := newAdapterForTest(t, peer)
		id, err := a.NewSession(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		stream, err := a.Send(context.Background(), id, []harness.Content{{Text: "burst"}})
		if err != nil {
			t.Fatal(err)
		}
		<-sent
		synctest.Wait()
		received := 0
		for msg, err := range stream {
			if err != nil {
				t.Fatalf("after %d of %d chunks: %v", received, chunks, err)
			}
			for _, c := range msg.Content {
				received += len(c.Text)
			}
		}
		if received != chunks {
			t.Fatalf("received %d of %d chunks", received, chunks)
		}
	})
}

func TestUnreadTurnCannotBlockAnotherSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peer := &adapterProtocolAgent{}
		flooded := make(chan struct{})
		peer.promptFn = func(ctx context.Context, p acp.PromptRequest) (acp.TurnResult, error) {
			if p.Prompt[0].Text.Text == "flood" {
				defer close(flooded)
				for range turnEventBacklog + 100 {
					if err := peer.update(context.WithoutCancel(ctx), p.SessionId, acp.UpdateAgentMessageText("x")); err != nil {
						return acp.TurnResult{}, err
					}
				}
			} else {
				_ = peer.update(ctx, p.SessionId, acp.UpdateAgentMessageText("ok"))
			}
			return acp.TurnResult{StopReason: acp.StopReasonEndTurn}, nil
		}
		a := newAdapterForTest(t, peer)
		id, err := a.NewSession(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		flood, err := a.Send(context.Background(), id, []harness.Content{{Text: "flood"}})
		if err != nil {
			t.Fatal(err)
		}
		<-flooded
		synctest.Wait()
		other, err := a.NewSession(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		stream, err := a.Send(context.Background(), other, []harness.Content{{Text: "other"}})
		if err != nil {
			t.Fatal(err)
		}
		var text string
		for msg, err := range stream {
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range msg.Content {
				text += c.Text
			}
		}
		if text != "ok" {
			t.Fatalf("other session = %q", text)
		}
		var failure error
		for _, err := range flood {
			if err != nil {
				failure = err
			}
		}
		if failure == nil || !strings.Contains(failure.Error(), "buffer exhausted") {
			t.Fatalf("overflow = %v", failure)
		}
	})
}

func TestCancelledInteractionsDiscardLateAnswersAndStaySessionScoped(t *testing.T) {
	for _, form := range []bool{false, true} {
		name := "permission"
		if form {
			name = "form"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				otherCtx, cancelOther := context.WithCancel(context.Background())
				defer cancelOther()
				a := &Agent{sessions: map[string]*sessionState{
					"a": {inflight: &turn{ctx: ctx, cancel: cancel}},
					"b": {inflight: &turn{ctx: otherCtx, cancel: cancelOther}},
				}}
				entered, release := make(chan context.Context, 1), make(chan struct{})
				var confirms atomic.Int32
				a.SetUI(&fakeUI{
					elicitContext: func(ctx context.Context, _ tool.ElicitRequest) (tool.ElicitResult, error) {
						entered <- ctx
						<-release
						return tool.ElicitResult{Action: tool.ElicitAccept, Content: map[string]any{"choice": "Allow"}}, nil
					},
					confirm: func(string) (bool, error) { confirms.Add(1); return true, nil },
				})
				result := make(chan bool, 1)
				go func() {
					if form {
						req := acp.CreateElicitationRequest{Form: &acp.CreateElicitationForm{
							RequestedSchema: acp.ElicitationSchema{Type: acp.ElicitationSchemaTypeObject, Properties: map[string]acp.ElicitationPropertySchema{}},
							Session:         &acp.ElicitationSessionScope{SessionId: "a"},
						}}
						r, _ := a.CreateElicitation(context.Background(), req)
						result <- r.Cancel != nil
					} else {
						r, _ := a.RequestPermission(context.Background(), acp.RequestPermissionRequest{SessionId: "a", Options: []acp.PermissionOption{{OptionId: "allow", Name: "Allow", Kind: acp.PermissionOptionKindAllowOnce}}})
						result <- r.Outcome.Cancelled != nil
					}
				}()
				uiCtx := <-entered
				a.Cancel("a")
				if !<-result {
					t.Error("cancelled interaction accepted a late response")
				}
				if uiCtx.Err() == nil {
					t.Error("dialog did not inherit turn cancellation")
				}
				if otherCtx.Err() != nil {
					t.Error("cancelled another session")
				}
				close(release)
				synctest.Wait()
				if confirms.Load() != 0 {
					t.Error("cancellation opened a second confirmation dialog")
				}
			})
		})
	}
}

func TestPreparedLoadsDoNotReplayHistoryTwice(t *testing.T) {
	peer := &adapterProtocolAgent{}
	a := newAdapterForTest(t, peer)
	first := a.LoadSessionStream(context.Background(), "saved")
	second := a.LoadSessionStream(context.Background(), "saved")
	for _, err := range first {
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, err := range second {
		if err != nil {
			t.Fatal(err)
		}
	}
	if calls := len(peer.resumeCalls()); calls != 1 {
		t.Fatalf("history replayed %d times", calls)
	}
}

func TestSessionUpdateCallbackCanIssueACPRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peer := &adapterProtocolAgent{}
		peer.promptFn = func(ctx context.Context, req acp.PromptRequest) (acp.TurnResult, error) {
			err := peer.update(ctx, req.SessionId, acp.SessionUpdate{
				SessionInfoUpdate: &acp.SessionInfoUpdate{Title: acp.PatchSet("Updated")},
			})
			return acp.TurnResult{StopReason: acp.StopReasonEndTurn}, err
		}
		a := newAdapterForTest(t, peer)
		id, err := a.NewSession(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		called := make(chan error, 1)
		a.SetSessionUpdateHandler(func(string) { _, err := a.ListSessions(context.Background()); called <- err })
		stream, err := a.Send(context.Background(), id, []harness.Content{{Text: "go"}})
		if err != nil {
			t.Fatal(err)
		}
		for _, err := range stream {
			if err != nil {
				t.Fatal(err)
			}
		}
		if err := <-called; err != nil {
			t.Fatalf("callback request = %v", err)
		}
	})
}

func TestUnsettledCancellationRetiresConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peer := &adapterProtocolAgent{}
		started, release := make(chan struct{}), make(chan struct{})
		defer close(release)
		// An agent that does not end its turn when the turn is cancelled.
		peer.promptFn = func(context.Context, acp.PromptRequest) (acp.TurnResult, error) {
			close(started)
			<-release
			return acp.TurnResult{StopReason: acp.StopReasonEndTurn}, nil
		}
		a := newAdapterForTest(t, peer)
		id, err := a.NewSession(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		stream, err := a.Send(ctx, id, []harness.Content{{Text: "unresponsive"}})
		if err != nil {
			t.Fatal(err)
		}
		<-started
		cancel()
		var failure error
		for _, err := range stream {
			if err != nil {
				failure = err
			}
		}
		if !errors.Is(failure, context.Canceled) {
			t.Fatalf("cancelled stream = %v", failure)
		}
		<-a.conn.Done()
		if _, err := a.NewSession(context.Background()); err == nil {
			t.Fatal("unsettled connection accepted a new session")
		}
	})
}

func TestInitializeRejectsUnimplementedOlderMajorVersion(t *testing.T) {
	for _, version := range []acp.ProtocolVersion{0, acp.ProtocolVersionNumber - 1} {
		a, err := newPeerForTest(t, version)
		if a != nil {
			_ = a.Close()
		}
		if err == nil {
			t.Fatalf("accepted the unsupported older major protocol version %d", version)
		}
	}
}

func TestInvalidElicitationScopeDoesNotFallBackToAnotherSession(t *testing.T) {
	a := &Agent{sessions: map[string]*sessionState{"active": {inflight: &turn{ctx: context.Background()}}}}
	var calls atomic.Int32
	a.SetUI(&fakeUI{elicit: func(tool.ElicitRequest) (tool.ElicitResult, error) {
		calls.Add(1)
		return tool.ElicitResult{Action: tool.ElicitAccept}, nil
	}})
	req := acp.CreateElicitationRequest{Form: &acp.CreateElicitationForm{
		RequestedSchema: acp.ElicitationSchema{Type: acp.ElicitationSchemaTypeObject, Properties: map[string]acp.ElicitationPropertySchema{}},
		Session:         &acp.ElicitationSessionScope{SessionId: "deleted"},
	}}
	r, err := a.CreateElicitation(context.Background(), req)
	if err != nil || r.Cancel == nil || calls.Load() != 0 {
		t.Fatalf("invalid session form = %#v, %v; UI calls=%d", r, err, calls.Load())
	}
}

func TestReasoningDeltasDoNotShareMutableHistory(t *testing.T) {
	f := newTurnFixture(t)
	first := f.apply(acp.UpdateAgentThoughtText("first"))
	if len(first) != 1 {
		t.Fatal("first reasoning chunk was dropped")
	}
	f.apply(acp.UpdateAgentThoughtText(" second"))
	if got := first[0].Content[0].Reasoning.Summary; got != "first" {
		t.Fatalf("previously emitted delta changed to %q", got)
	}
	first[0].Content[0].Reasoning.Summary = "client-owned"
	if got := f.emitted()[0].Content[0].Reasoning.Summary; got != "first second" {
		t.Fatalf("client mutation changed history to %q", got)
	}
}

// A turn ends with one of the protocol's stop reasons. An agent that gives
// none ended the turn normally.
func TestMalformedPromptStopReasonIsNotSuccess(t *testing.T) {
	for reason, valid := range map[acp.StopReason]bool{"": true, "unknown": false} {
		t.Run(string(reason), func(t *testing.T) {
			peer := &adapterProtocolAgent{promptFn: func(context.Context, acp.PromptRequest) (acp.TurnResult, error) {
				return acp.TurnResult{StopReason: reason}, nil
			}}
			a := newAdapterForTest(t, peer)
			id, err := a.NewSession(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			stream, err := a.Send(context.Background(), id, []harness.Content{{Text: "go"}})
			if err != nil {
				t.Fatal(err)
			}
			var failure error
			for _, err := range stream {
				if err != nil {
					failure = err
				}
			}
			if valid && failure != nil {
				t.Fatalf("a turn without a stop reason failed: %v", failure)
			}
			if !valid && failure == nil {
				t.Fatalf("invalid stop reason %q was reported as success", reason)
			}
		})
	}
}
