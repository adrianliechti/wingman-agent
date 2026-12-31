package acptest

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	host "github.com/adrianliechti/wingman-agent/pkg/code/acp"
	chat "github.com/adrianliechti/wingman-agent/pkg/harness"
)

// Exercise the same adapter and turn manager as the desktop client. The
// blocking prompt gives us a deterministic point at which to queue and steer.
type activeTurn struct {
	ctx   context.Context
	agent *host.Agent
	turns *code.TurnManager
	id    string
	ended chan code.TurnEvent
}

func startActiveTurn(t *testing.T, factory Factory) *activeTurn {
	t.Helper()
	testenv.WingmanHome(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	backend := factory(t)
	var closeAgent func() error
	if c, ok := backend.(closer); ok {
		closeAgent = c.Close
	}
	a, err := host.NewInProcess(ctx, &code.Workspace{RootPath: t.TempDir()}, code.AgentDef{Name: "contract"}, backend, closeAgent)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	id, err := a.NewSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s := &activeTurn{ctx: ctx, agent: a, id: id, ended: make(chan code.TurnEvent, 16)}
	ready := make(chan struct{}, 1)
	s.turns = code.NewTurnManager(ctx, a, func(e code.TurnEvent) {
		if e.Message != nil {
			for _, part := range e.Message.Content {
				if strings.Contains(part.Text, CancelText) {
					select {
					case ready <- struct{}{}:
					default:
					}
				}
			}
		}
		switch e.State {
		case code.TurnInputCompleted, code.TurnInputCancelled, code.TurnInputFailed, code.TurnInputIncomplete:
			s.ended <- e
		}
	})
	t.Cleanup(s.turns.Close)
	s.submit(t, "first", CancelPrompt, code.TurnInputFollowUp, code.TurnInputActive)
	select {
	case <-ready:
	case ev := <-s.ended:
		t.Fatalf("prompt ended before streaming: %s, %v", ev.State, ev.Err)
	case <-ctx.Done():
		t.Fatal("blocking prompt did not stream")
	}
	return s
}

func input(id, text string, intent code.TurnInputIntent) code.TurnInput {
	return code.TurnInput{
		ID: id, Content: []chat.Content{{Text: text}}, Intent: intent, Wait: intent == code.TurnInputSteer,
	}
}

func (s *activeTurn) submit(t *testing.T, id, text string, intent code.TurnInputIntent, want code.TurnInputState) {
	t.Helper()
	got, err := s.turns.Submit(s.ctx, s.id, input(id, text, intent))
	if err != nil || got.State != want {
		t.Fatalf("submit %s = %s, %v, want %s", id, got.State, err, want)
	}
	if want == code.TurnInputQueued && got.Intent != code.TurnInputFollowUp {
		t.Fatalf("%s waiting for another turn instead of a runnable follow-up", id)
	}
}

func (s *activeTurn) expectEnd(t *testing.T, id string, want code.TurnInputState, executed bool) {
	t.Helper()
	select {
	case e := <-s.ended:
		if e.InputID != id || e.State != want || e.Executed != executed {
			t.Fatalf("end %s = %s executed=%v err=%v, want %s %s executed=%v", e.InputID, e.State, e.Executed, e.Err, id, want, executed)
		}
	case <-s.ctx.Done():
		t.Fatalf("no terminal event for %s, session = %+v", id, s.turns.Snapshot(s.id))
	}
}

func (s *activeTurn) checkHistory(t *testing.T, want ...string) {
	t.Helper()
	var got []string
	for _, message := range s.agent.Messages(s.id) {
		if message.Role == chat.RoleUser {
			got = append(got, message.InputID)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("user inputs = %q, want %q", got, want)
	}
	if snap := s.turns.Snapshot(s.id); snap.Error != nil || len(snap.Inputs) != 0 {
		t.Fatalf("turns left after completion: %+v", snap)
	}
}

func testSteeringContract(t *testing.T, factory Factory) {
	s := startActiveTurn(t, factory)
	steer := s.turns.Features(s.id).Steer
	s.submit(t, "queued", NormalPrompt, code.TurnInputFollowUp, code.TurnInputQueued)
	want := code.TurnInputQueued
	if steer {
		want = code.TurnInputSteered
	}
	s.submit(t, "one", "first correction", code.TurnInputSteer, want)
	s.submit(t, "two", "second correction", code.TurnInputSteer, want)
	if _, err := s.turns.Submit(s.ctx, s.id, input("one", "first correction", code.TurnInputSteer)); !errors.Is(err, code.ErrDuplicateInput) {
		t.Fatalf("reused input id: %v", err)
	}
	if err := s.turns.CancelCurrent(s.id); err != nil {
		t.Fatal(err)
	}
	s.expectEnd(t, "first", code.TurnInputCancelled, true)
	if steer {
		s.expectEnd(t, "one", code.TurnInputCancelled, false)
		s.expectEnd(t, "two", code.TurnInputCancelled, false)
	}
	if !s.turns.Snapshot(s.id).Paused {
		t.Fatal("cancellation did not pause the follow-up queue")
	}
	s.turns.Resume(s.id)
	s.expectEnd(t, "queued", code.TurnInputCompleted, true)
	if steer {
		s.checkHistory(t, "first", "one", "two", "queued")
	} else {
		s.expectEnd(t, "one", code.TurnInputCompleted, true)
		s.expectEnd(t, "two", code.TurnInputCompleted, true)
		s.checkHistory(t, "first", "queued", "one", "two")
	}
}

// RunSteering checks adapters that support live input. The fixture holds the
// blocking prompt open until finish is called, including after a refusal.
// This lets the host see the steer response before the original turn's end.
func RunSteering(t *testing.T, factory func(*testing.T, SteerResult) (Agent, func())) {
	t.Helper()
	for _, result := range []SteerResult{SteerAccepted, SteerTooLate, SteerRejected, SteerUnknown, SteerWrongTurn} {
		t.Run(string(result), func(t *testing.T) {
			agent, finish := factory(t, result)
			s := startActiveTurn(t, func(*testing.T) Agent { return agent })
			if !s.turns.Features(s.id).Steer {
				t.Fatal("adapter did not enable steering")
			}
			s.submit(t, "queued", NormalPrompt, code.TurnInputFollowUp, code.TurnInputQueued)
			switch result {
			case SteerAccepted:
				s.submit(t, "one", "first correction", code.TurnInputSteer, code.TurnInputSteered)
				s.submit(t, "two", "second correction", code.TurnInputSteer, code.TurnInputSteered)
			case SteerTooLate, SteerRejected:
				s.submit(t, "late", "correction", code.TurnInputSteer, code.TurnInputQueued)
			case SteerUnknown, SteerWrongTurn:
				// A backend error does not establish whether the input was consumed.
				if _, err := s.turns.Submit(s.ctx, s.id, input("unknown", "correction", code.TurnInputSteer)); err == nil {
					t.Fatal("ambiguous failure was reported as success")
				}
			}
			finish()
			s.expectEnd(t, "first", code.TurnInputCompleted, true)
			if result == SteerAccepted {
				s.expectEnd(t, "one", code.TurnInputCompleted, false)
				s.expectEnd(t, "two", code.TurnInputCompleted, false)
			}
			s.expectEnd(t, "queued", code.TurnInputCompleted, true)
			switch result {
			case SteerAccepted:
				s.checkHistory(t, "first", "one", "two", "queued")
			case SteerTooLate, SteerRejected:
				s.expectEnd(t, "late", code.TurnInputCompleted, true)
				s.checkHistory(t, "first", "queued", "late")
			case SteerUnknown, SteerWrongTurn:
				s.checkHistory(t, "first", "queued")
			}
		})
	}
}

type SteerResult string

const (
	SteerAccepted  SteerResult = "accepted"
	SteerTooLate   SteerResult = "turn_already_ended"
	SteerRejected  SteerResult = "turn_not_steerable"
	SteerUnknown   SteerResult = "unknown_outcome"
	SteerWrongTurn SteerResult = "wrong_turn_acknowledged"
)
