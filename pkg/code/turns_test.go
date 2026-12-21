package code

import (
	"context"
	"errors"
	"iter"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/model"
)

type turnManagerTestAgent struct {
	mu sync.Mutex

	starts     chan string
	sessionIDs chan string
	releases   chan struct{}
	contexts   chan []string
	cancels    int
	steers     []string
	steerErr   error
	steerPanic bool
	steer      bool
	queues     map[string]TurnQueueState
}

type blockingSteerAgent struct {
	*turnManagerTestAgent
	started chan struct{}
	release chan struct{}
}

func (a *blockingSteerAgent) Steer(ctx context.Context, sessionID string, input TurnInput) error {
	if err := a.turnManagerTestAgent.Steer(ctx, sessionID, input); err != nil {
		return err
	}
	close(a.started)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-a.release:
		return nil
	}
}

func newTurnManagerTestAgent() *turnManagerTestAgent {
	return &turnManagerTestAgent{
		starts: make(chan string, 16), sessionIDs: make(chan string, 16), releases: make(chan struct{}, 16), contexts: make(chan []string, 16),
	}
}

func (a *turnManagerTestAgent) Name() string                                        { return "test" }
func (a *turnManagerTestAgent) Workspace() *Workspace                               { return nil }
func (a *turnManagerTestAgent) Models(string) ([]model.Model, string)               { return nil, "" }
func (a *turnManagerTestAgent) SetModel(context.Context, string, string) error      { return nil }
func (a *turnManagerTestAgent) Effort(string) (string, []string)                    { return "", nil }
func (a *turnManagerTestAgent) SetEffort(context.Context, string, string) error     { return nil }
func (a *turnManagerTestAgent) Modes(string) ([]Mode, string)                       { return nil, "" }
func (a *turnManagerTestAgent) SetMode(context.Context, string, string) error       { return nil }
func (a *turnManagerTestAgent) ListSessions(context.Context) ([]SessionInfo, error) { return nil, nil }
func (a *turnManagerTestAgent) NewSession(context.Context) (string, error)          { return "s", nil }
func (a *turnManagerTestAgent) LoadSession(context.Context, string) error           { return nil }
func (a *turnManagerTestAgent) DeleteSession(context.Context, string) error         { return nil }
func (a *turnManagerTestAgent) Messages(string) []harness.Message                   { return nil }
func (a *turnManagerTestAgent) Usage(string) harness.Usage                          { return harness.Usage{} }
func (a *turnManagerTestAgent) Close() error                                        { return nil }

func (a *turnManagerTestAgent) LoadTurnQueue(sessionID string) (TurnQueueState, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	state := a.queues[sessionID]
	state.Inputs = cloneTurnInputs(state.Inputs)
	return state, nil
}

func (a *turnManagerTestAgent) SaveTurnQueue(sessionID string, state TurnQueueState) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.queues == nil {
		a.queues = map[string]TurnQueueState{}
	}
	state.Inputs = cloneTurnInputs(state.Inputs)
	a.queues[sessionID] = state
	return nil
}

func cloneTurnInputs(inputs []TurnInput) []TurnInput {
	out := make([]TurnInput, len(inputs))
	for i := range inputs {
		out[i] = inputs[i]
		out[i].Content = harness.CloneContent(inputs[i].Content)
	}
	return out
}

func (a *turnManagerTestAgent) Send(ctx context.Context, _ string, input []harness.Content) (iter.Seq2[harness.Message, error], error) {
	text := input[0].Text
	if text == "panic" {
		panic("test panic")
	}
	return func(yield func(harness.Message, error) bool) {
		a.starts <- text
		a.sessionIDs <- SessionIDFromContext(ctx)
		if attached := harness.InputContextFromContext(ctx); attached != nil {
			a.contexts <- attached
		}
		if text == "reset" {
			harness.EmitStreamEvent(ctx, harness.StreamEventReset)
		}
		select {
		case <-ctx.Done():
			yield(harness.Message{}, ctx.Err())
			return
		case <-a.releases:
		}
		if text == "incomplete" {
			yield(harness.Message{}, harness.ErrTurnIncomplete)
			return
		}
		yield(harness.Message{Role: harness.RoleAssistant, Content: []harness.Content{{Text: "done " + text}}}, nil)
	}, nil
}

func TestTurnManagerInstallsSessionIDOnRunContext(t *testing.T) {
	a := newTurnManagerTestAgent()
	m := NewTurnManager(context.Background(), a, nil)
	defer m.Close()

	if _, err := m.Submit(context.Background(), "session-1", turnInput("1", "context", TurnInputFollowUp)); err != nil {
		t.Fatal(err)
	}
	waitValue(t, a.starts)
	if got := waitValue(t, a.sessionIDs); got != "session-1" {
		t.Fatalf("session ID = %q, want session-1", got)
	}
	a.releases <- struct{}{}
}

func TestTurnManagerRestoresQueuedInputsPaused(t *testing.T) {
	a := newTurnManagerTestAgent()
	if err := a.SaveTurnQueue("s", TurnQueueState{Inputs: []TurnInput{
		{ID: "one", Intent: TurnInputFollowUp, Content: []harness.Content{{Text: "first restored"}}},
		{ID: "two", Intent: TurnInputFollowUp, Content: []harness.Content{{Text: "second restored"}}},
	}}); err != nil {
		t.Fatal(err)
	}

	m := NewTurnManager(context.Background(), a, nil)
	defer m.Close()
	snapshot := m.Snapshot("s")
	if !snapshot.Paused || len(snapshot.Inputs) != 2 {
		t.Fatalf("restored snapshot = %#v", snapshot)
	}
	if snapshot.Inputs[0].State != TurnInputQueued || snapshot.Inputs[0].Position != 1 {
		t.Fatalf("first restored input = %#v", snapshot.Inputs[0])
	}
	select {
	case started := <-a.starts:
		t.Fatalf("restored queue auto-replayed %q", started)
	default:
	}

	if !m.Resume("s") {
		t.Fatal("resume did not start restored queue")
	}
	if got := waitValue(t, a.starts); got != "first restored" {
		t.Fatalf("started = %q", got)
	}
	a.mu.Lock()
	persisted := a.queues["s"]
	a.mu.Unlock()
	if len(persisted.Inputs) != 1 || persisted.Inputs[0].ID != "two" {
		t.Fatalf("persisted remainder = %#v", persisted)
	}
}

func TestTurnManagerForwardsStreamLifecycleEvents(t *testing.T) {
	a := newTurnManagerTestAgent()
	events := make(chan TurnEvent, 32)
	m := NewTurnManager(context.Background(), a, func(ev TurnEvent) { events <- ev })
	defer m.Close()

	if _, err := m.Submit(context.Background(), "s", turnInput("1", "reset", TurnInputFollowUp)); err != nil {
		t.Fatal(err)
	}
	waitValue(t, a.starts)

	deadline := time.After(2 * time.Second)
	for {
		select {
		case ev := <-events:
			if ev.StreamEvent == harness.StreamEventReset {
				if ev.SessionID != "s" || ev.InputID != "1" || ev.Message != nil {
					t.Fatalf("stream event metadata = %+v", ev)
				}
				return
			}
		case <-deadline:
			t.Fatal("timed out waiting for stream reset event")
		}
	}
}

func (a *turnManagerTestAgent) Cancel(string) {
	a.mu.Lock()
	a.cancels++
	a.mu.Unlock()
}

func (a *turnManagerTestAgent) TurnFeatures(string) TurnFeatures {
	return TurnFeatures{Steer: a.steer}
}

func (a *turnManagerTestAgent) Steer(_ context.Context, _ string, input TurnInput) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.steerPanic {
		panic("test steer panic")
	}
	if a.steerErr != nil {
		return a.steerErr
	}
	// TurnManager prepends any attached context as hidden parts.
	for _, part := range input.Content {
		if !part.Hidden {
			a.steers = append(a.steers, part.Text)
			break
		}
	}
	return nil
}

func turnInput(id, text string, intent TurnInputIntent) TurnInput {
	return TurnInput{ID: id, Intent: intent, Content: []harness.Content{{Text: text}}}
}

func waitValue[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for value")
		var zero T
		return zero
	}
}

func waitForState(t *testing.T, events <-chan TurnEvent, id string, state TurnInputState) TurnEvent {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case ev := <-events:
			if ev.InputID == id && ev.State == state {
				return ev
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %s=%s", id, state)
		}
	}
}

type compactingTestAgent struct {
	*turnManagerTestAgent
	compacts chan string
	release  chan error
}

func newCompactingTestAgent() *compactingTestAgent {
	return &compactingTestAgent{turnManagerTestAgent: newTurnManagerTestAgent(), compacts: make(chan string, 1), release: make(chan error, 1)}
}

func (a *compactingTestAgent) Compact(ctx context.Context, _ string, focus string) (harness.CompactResult, error) {
	a.compacts <- focus
	select {
	case <-ctx.Done():
		return harness.CompactResult{}, ctx.Err()
	case err := <-a.release:
		return harness.CompactResult{TokensBefore: 100, TokensAfter: 10}, err
	}
}

func TestTurnManagerCompactionQueuesInputsBehindIt(t *testing.T) {
	a := newCompactingTestAgent()
	m := NewTurnManager(context.Background(), a, nil)
	defer m.Close()

	results := make(chan harness.CompactResult, 1)
	if err := m.StartCompact("s", "api design", func(result harness.CompactResult, err error) {
		if err != nil {
			t.Error(err)
		}
		results <- result
	}); err != nil {
		t.Fatal(err)
	}
	if focus := waitValue(t, a.compacts); focus != "api design" {
		t.Fatalf("focus = %q", focus)
	}
	if !m.Snapshot("s").Compacting {
		t.Fatal("snapshot does not report the running compaction")
	}
	if err := m.StartCompact("s", "", func(harness.CompactResult, error) {}); !errors.Is(err, ErrTurnInProgress) {
		t.Fatalf("second compaction err = %v", err)
	}
	snap, err := m.Submit(context.Background(), "s", turnInput("1", "after", TurnInputFollowUp))
	if err != nil || snap.State != TurnInputQueued {
		t.Fatalf("input during compaction = %+v, %v", snap, err)
	}

	a.release <- nil
	if got := waitValue(t, results); got.TokensAfter != 10 {
		t.Fatalf("result = %+v", got)
	}
	if text := waitValue(t, a.starts); text != "after" {
		t.Fatalf("queued input started as %q", text)
	}
	a.releases <- struct{}{}
}

func TestTurnManagerCancelStopsCompactionAndPausesQueue(t *testing.T) {
	a := newCompactingTestAgent()
	m := NewTurnManager(context.Background(), a, nil)
	defer m.Close()

	errs := make(chan error, 1)
	if err := m.StartCompact("s", "", func(_ harness.CompactResult, err error) { errs <- err }); err != nil {
		t.Fatal(err)
	}
	waitValue(t, a.compacts)
	if _, err := m.Submit(context.Background(), "s", turnInput("1", "after", TurnInputFollowUp)); err != nil {
		t.Fatal(err)
	}
	if err := m.CancelCurrent("s"); err != nil {
		t.Fatal(err)
	}
	if err := waitValue(t, errs); !errors.Is(err, context.Canceled) {
		t.Fatalf("compaction err = %v", err)
	}
	snap := m.Snapshot("s")
	if snap.Compacting || !snap.Paused || len(snap.Inputs) != 1 || snap.Inputs[0].State != TurnInputQueued {
		t.Fatalf("snapshot after cancel = %+v", snap)
	}
}

func TestTurnManagerRunsQueuedCompactInputAsATurn(t *testing.T) {
	a := newCompactingTestAgent()
	events := make(chan TurnEvent, 32)
	m := NewTurnManager(context.Background(), a, func(ev TurnEvent) { events <- ev })
	defer m.Close()

	if _, err := m.Submit(context.Background(), "s", turnInput("1", "first", TurnInputFollowUp)); err != nil {
		t.Fatal(err)
	}
	waitValue(t, a.starts)
	compact := TurnInput{ID: "2", Intent: TurnInputSteer, Compact: true, Content: []harness.Content{{Text: "api design"}}}
	if snap, err := m.Submit(context.Background(), "s", compact); err != nil || snap.State != TurnInputQueued {
		t.Fatalf("compact behind a turn = %+v, %v", snap, err)
	}
	a.releases <- struct{}{}
	if focus := waitValue(t, a.compacts); focus != "api design" || !m.Snapshot("s").Compacting {
		t.Fatalf("focus = %q", focus)
	}
	a.release <- nil
	for ev := waitForState(t, events, "2", TurnInputActive); ev.Compaction == nil; ev = <-events {
	}
	if ev := waitForState(t, events, "2", TurnInputCompleted); !ev.Executed {
		t.Fatalf("compaction terminal = %+v", ev)
	}
}

func TestTurnManagerCompactionRequiresCapability(t *testing.T) {
	m := NewTurnManager(context.Background(), newTurnManagerTestAgent(), nil)
	defer m.Close()
	if err := m.StartCompact("s", "", func(harness.CompactResult, error) {}); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("err = %v", err)
	}
}

func TestTurnManagerQueuesFIFO(t *testing.T) {
	a := newTurnManagerTestAgent()
	events := make(chan TurnEvent, 32)
	m := NewTurnManager(context.Background(), a, func(ev TurnEvent) { events <- ev })
	defer m.Close()

	first, err := m.Submit(context.Background(), "s", turnInput("1", "one", TurnInputFollowUp))
	if err != nil || first.State != TurnInputActive {
		t.Fatalf("first submit = %+v, %v", first, err)
	}
	second, _ := m.Submit(context.Background(), "s", turnInput("2", "two", TurnInputFollowUp))
	third, _ := m.Submit(context.Background(), "s", turnInput("3", "three", TurnInputFollowUp))
	if second.State != TurnInputQueued || second.Position != 1 || third.Position != 2 {
		t.Fatalf("queue positions = %+v, %+v", second, third)
	}

	if got := waitValue(t, a.starts); got != "one" {
		t.Fatalf("first start = %q", got)
	}
	a.releases <- struct{}{}
	waitForState(t, events, "1", TurnInputCompleted)
	if got := waitValue(t, a.starts); got != "two" {
		t.Fatalf("second start = %q", got)
	}
	a.releases <- struct{}{}
	waitForState(t, events, "2", TurnInputCompleted)
	if got := waitValue(t, a.starts); got != "three" {
		t.Fatalf("third start = %q", got)
	}
	a.releases <- struct{}{}
	waitForState(t, events, "3", TurnInputCompleted)
	if snap := m.Snapshot("s"); len(snap.Inputs) != 0 || snap.Paused {
		t.Fatalf("final snapshot = %+v", snap)
	}
}

func TestTurnManagerTerminalHandlerCanInspectPromotedFollowUp(t *testing.T) {
	a := newTurnManagerTestAgent()
	snapshots := make(chan TurnSnapshot, 1)
	var m *TurnManager
	m = NewTurnManager(context.Background(), a, func(ev TurnEvent) {
		if ev.InputID == "1" && ev.State == TurnInputCompleted {
			snapshots <- m.Snapshot(ev.SessionID)
		}
	})
	defer m.Close()

	_, _ = m.Submit(context.Background(), "s", turnInput("1", "one", TurnInputFollowUp))
	_, _ = m.Submit(context.Background(), "s", turnInput("2", "two", TurnInputFollowUp))
	_ = waitValue(t, a.starts)
	a.releases <- struct{}{}

	select {
	case snapshot := <-snapshots:
		if len(snapshot.Inputs) != 1 || snapshot.Inputs[0].ID != "2" || snapshot.Inputs[0].State != TurnInputActive {
			t.Fatalf("terminal snapshot = %+v", snapshot)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("terminal handler did not receive a snapshot")
	}

	if got := waitValue(t, a.starts); got != "two" {
		t.Fatalf("promoted start = %q", got)
	}
	a.releases <- struct{}{}
}

func TestTurnManagerRemovingLastPausedInputUnpauses(t *testing.T) {
	a := newTurnManagerTestAgent()
	events := make(chan TurnEvent, 32)
	m := NewTurnManager(context.Background(), a, func(ev TurnEvent) { events <- ev })
	defer m.Close()

	_, _ = m.Submit(context.Background(), "s", turnInput("1", "one", TurnInputFollowUp))
	_ = waitValue(t, a.starts)
	_, _ = m.Submit(context.Background(), "s", turnInput("2", "two", TurnInputFollowUp))
	m.CancelCurrent("s")
	waitForState(t, events, "1", TurnInputCancelled)
	if err := m.RemoveQueued("s", "2"); err != nil {
		t.Fatal(err)
	}
	if snap := m.Snapshot("s"); snap.Paused || len(snap.Inputs) != 0 {
		t.Fatalf("snapshot after removing last paused input = %+v", snap)
	}
	if state, _ := a.LoadTurnQueue("s"); state.Paused {
		t.Fatal("persisted queue still paused")
	}
	snap, err := m.Submit(context.Background(), "s", turnInput("3", "three", TurnInputFollowUp))
	if err != nil || snap.State != TurnInputActive {
		t.Fatalf("submit after emptied queue = %+v, %v", snap, err)
	}
	if got := waitValue(t, a.starts); got != "three" {
		t.Fatalf("start = %q", got)
	}
	a.releases <- struct{}{}
}

func TestTurnManagerReplaceQueuedKeepsFollowUpIntent(t *testing.T) {
	a := newTurnManagerTestAgent()
	m := NewTurnManager(context.Background(), a, nil)
	defer m.Close()
	_, _ = m.Submit(context.Background(), "s", turnInput("1", "one", TurnInputFollowUp))
	_ = waitValue(t, a.starts)
	_, _ = m.Submit(context.Background(), "s", turnInput("2", "two", TurnInputFollowUp))
	if err := m.ReplaceQueued("s", "2", turnInput("ignored", "new", TurnInputSteer)); err != nil {
		t.Fatal(err)
	}
	snap := m.Snapshot("s")
	if len(snap.Inputs) != 2 || snap.Inputs[1].Intent != TurnInputFollowUp {
		t.Fatalf("snapshot = %+v", snap)
	}
	a.releases <- struct{}{}
	_ = waitValue(t, a.starts)
	a.releases <- struct{}{}
}

func TestTurnManagerCancelPausesAndResumesQueue(t *testing.T) {
	a := newTurnManagerTestAgent()
	events := make(chan TurnEvent, 32)
	m := NewTurnManager(context.Background(), a, func(ev TurnEvent) { events <- ev })
	defer m.Close()

	_, _ = m.Submit(context.Background(), "s", turnInput("1", "one", TurnInputFollowUp))
	_, _ = m.Submit(context.Background(), "s", turnInput("2", "two", TurnInputFollowUp))
	if got := waitValue(t, a.starts); got != "one" {
		t.Fatalf("first start = %q", got)
	}
	m.CancelCurrent("s")
	waitForState(t, events, "1", TurnInputCancelled)
	snap := m.Snapshot("s")
	if !snap.Paused || len(snap.Inputs) != 1 || snap.Inputs[0].ID != "2" {
		t.Fatalf("paused snapshot = %+v", snap)
	}
	if !m.Resume("s") {
		t.Fatal("resume returned false")
	}
	if got := waitValue(t, a.starts); got != "two" {
		t.Fatalf("resumed start = %q", got)
	}
	a.releases <- struct{}{}
	waitForState(t, events, "2", TurnInputCompleted)
}

func TestTurnManagerSteersAndFallsBackToQueue(t *testing.T) {
	a := newTurnManagerTestAgent()
	a.steer = true
	events := make(chan TurnEvent, 32)
	m := NewTurnManager(context.Background(), a, func(ev TurnEvent) { events <- ev })
	defer m.Close()

	_, _ = m.Submit(context.Background(), "s", turnInput("1", "one", TurnInputFollowUp))
	_ = waitValue(t, a.starts)
	steered, err := m.Submit(context.Background(), "s", turnInput("2", "guide", TurnInputSteer))
	if err != nil || steered.State != TurnInputSteered {
		t.Fatalf("steer = %+v, %v", steered, err)
	}
	a.mu.Lock()
	if len(a.steers) != 1 || a.steers[0] != "guide" {
		t.Fatalf("steers = %v", a.steers)
	}
	a.steerErr = ErrTurnNotSteerable
	a.mu.Unlock()
	fallback, err := m.Submit(context.Background(), "s", turnInput("3", "later", TurnInputSteer))
	if err != nil || fallback.State != TurnInputQueued || fallback.Intent != TurnInputFollowUp {
		t.Fatalf("fallback = %+v, %v", fallback, err)
	}
	a.releases <- struct{}{}
	waitForState(t, events, "1", TurnInputCompleted)
	waitForState(t, events, "2", TurnInputCompleted)
	if got := waitValue(t, a.starts); got != "later" {
		t.Fatalf("fallback start = %q", got)
	}
	a.releases <- struct{}{}
	waitForState(t, events, "3", TurnInputCompleted)
}

func TestTurnManagerSteeredInputFollowsCancellation(t *testing.T) {
	a := newTurnManagerTestAgent()
	a.steer = true
	events := make(chan TurnEvent, 32)
	m := NewTurnManager(context.Background(), a, func(ev TurnEvent) { events <- ev })
	defer m.Close()

	_, _ = m.Submit(context.Background(), "s", turnInput("1", "one", TurnInputFollowUp))
	_ = waitValue(t, a.starts)
	steered, err := m.Submit(context.Background(), "s", turnInput("2", "guide", TurnInputSteer))
	if err != nil || steered.State != TurnInputSteered {
		t.Fatalf("steer = %+v, %v", steered, err)
	}
	m.CancelAll("s")
	waitForState(t, events, "1", TurnInputCancelled)
	waitForState(t, events, "2", TurnInputCancelled)
	if snapshot := m.Snapshot("s"); len(snapshot.Inputs) != 0 {
		t.Fatalf("cancelled steering remained live: %+v", snapshot)
	}

	if _, err := m.Submit(context.Background(), "s", turnInput("2", "reused", TurnInputFollowUp)); err != nil {
		t.Fatalf("cancelled steer id was not released: %v", err)
	}
	_ = waitValue(t, a.starts)
	a.releases <- struct{}{}
	waitForState(t, events, "2", TurnInputCompleted)
}

func TestTurnManagerDoesNotAttachLateSteerToPromotedTurn(t *testing.T) {
	for _, tc := range []struct {
		text  string
		state TurnInputState
	}{{"one", TurnInputCompleted}, {"incomplete", TurnInputIncomplete}} {
		t.Run(tc.text, func(t *testing.T) {
			base := newTurnManagerTestAgent()
			base.steer = true
			a := &blockingSteerAgent{
				turnManagerTestAgent: base,
				started:              make(chan struct{}),
				release:              make(chan struct{}),
			}
			events := make(chan TurnEvent, 32)
			m := NewTurnManager(context.Background(), a, func(ev TurnEvent) { events <- ev })
			defer m.Close()

			_, _ = m.Submit(context.Background(), "s", turnInput("1", tc.text, TurnInputFollowUp))
			_ = waitValue(t, a.starts)
			_, _ = m.Submit(context.Background(), "s", turnInput("2", "two", TurnInputFollowUp))

			type submitResult struct {
				snapshot TurnInputSnapshot
				err      error
			}
			result := make(chan submitResult, 1)
			go func() {
				snapshot, err := m.Submit(context.Background(), "s", turnInput("steer", "guide", TurnInputSteer))
				result <- submitResult{snapshot: snapshot, err: err}
			}()
			select {
			case <-a.started:
			case <-time.After(2 * time.Second):
				t.Fatal("steer did not start")
			}

			a.releases <- struct{}{}
			waitForState(t, events, "1", tc.state)
			if got := waitValue(t, a.starts); got != "two" {
				t.Fatalf("promoted start = %q", got)
			}
			close(a.release)

			got := waitValue(t, result)
			if got.err != nil || got.snapshot.State != tc.state {
				t.Fatalf("late steer = %+v, %v", got.snapshot, got.err)
			}
			if snapshot := m.Snapshot("s"); len(snapshot.Inputs) != 1 || snapshot.Inputs[0].ID != "2" {
				t.Fatalf("late steer attached to promoted turn: %+v", snapshot)
			}

			a.releases <- struct{}{}
			waitForState(t, events, "2", TurnInputCompleted)
		})
	}
}

func TestTurnManagerSurfacesUnexpectedSteerFailure(t *testing.T) {
	a := newTurnManagerTestAgent()
	a.steer = true
	m := NewTurnManager(context.Background(), a, nil)
	defer m.Close()

	_, _ = m.Submit(context.Background(), "s", turnInput("1", "one", TurnInputFollowUp))
	_ = waitValue(t, a.starts)
	a.mu.Lock()
	a.steerErr = errors.New("transport failed")
	a.mu.Unlock()
	if _, err := m.Submit(context.Background(), "s", turnInput("2", "guide", TurnInputSteer)); err == nil || err.Error() != "steer active turn: transport failed" {
		t.Fatalf("steer error = %v", err)
	}
	if snap := m.Snapshot("s"); len(snap.Inputs) != 1 || snap.Inputs[0].ID != "1" {
		t.Fatalf("unexpected steer was queued: %+v", snap)
	}
	a.releases <- struct{}{}
}

func TestTurnManagerContainsSteerPanic(t *testing.T) {
	a := newTurnManagerTestAgent()
	a.steer = true
	a.steerPanic = true
	m := NewTurnManager(context.Background(), a, nil)
	defer m.Close()

	_, _ = m.Submit(context.Background(), "s", turnInput("1", "one", TurnInputFollowUp))
	_ = waitValue(t, a.starts)
	_, err := m.Submit(context.Background(), "s", turnInput("2", "guide", TurnInputSteer))
	if err == nil || err.Error() != "steer active turn: agent steer panicked: test steer panic" {
		t.Fatalf("steer panic error = %v", err)
	}
	if snapshot := m.Snapshot("s"); len(snapshot.Inputs) != 1 || snapshot.Inputs[0].ID != "1" {
		t.Fatalf("steer panic changed queue: %+v", snapshot)
	}
	a.releases <- struct{}{}
}

func TestTurnManagerNormalizesSteerWithoutActiveTurn(t *testing.T) {
	a := newTurnManagerTestAgent()
	a.steer = true
	m := NewTurnManager(context.Background(), a, nil)
	defer m.Close()

	snapshot, err := m.Submit(context.Background(), "s", turnInput("1", "new turn", TurnInputSteer))
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.State != TurnInputActive || snapshot.Intent != TurnInputFollowUp {
		t.Fatalf("snapshot = %+v", snapshot)
	}
	if got := waitValue(t, a.starts); got != "new turn" {
		t.Fatalf("start = %q", got)
	}
	a.releases <- struct{}{}
}

func TestTurnManagerRejectsInvalidIntent(t *testing.T) {
	a := newTurnManagerTestAgent()
	m := NewTurnManager(context.Background(), a, nil)
	defer m.Close()

	input := turnInput("1", "one", TurnInputIntent("later"))
	if _, err := m.Submit(context.Background(), "s", input); !errors.Is(err, ErrInvalidIntent) {
		t.Fatalf("invalid intent error = %v", err)
	}
	if snapshot := m.Snapshot("s"); len(snapshot.Inputs) != 0 {
		t.Fatalf("invalid input was accepted: %+v", snapshot)
	}
}

func TestTurnManagerRemoveAndReplaceQueued(t *testing.T) {
	a := newTurnManagerTestAgent()
	m := NewTurnManager(context.Background(), a, nil)
	defer m.Close()
	_, _ = m.Submit(context.Background(), "s", turnInput("1", "one", TurnInputFollowUp))
	_ = waitValue(t, a.starts)
	_, _ = m.Submit(context.Background(), "s", turnInput("2", "old", TurnInputFollowUp))
	_, _ = m.Submit(context.Background(), "s", turnInput("3", "remove", TurnInputFollowUp))
	if err := m.ReplaceQueued("s", "2", turnInput("ignored", "new", TurnInputFollowUp)); err != nil {
		t.Fatal(err)
	}
	if err := m.RemoveQueued("s", "3"); err != nil {
		t.Fatal(err)
	}
	a.releases <- struct{}{}
	if got := waitValue(t, a.starts); got != "new" {
		t.Fatalf("replacement start = %q", got)
	}
	a.releases <- struct{}{}
}

// An agent receives an input's context with it, apart from its content.
func TestTurnManagerGivesAnInputItsContext(t *testing.T) {
	a := newTurnManagerTestAgent()
	m := NewTurnManager(context.Background(), a, nil)
	defer m.Close()
	input := turnInput("1", "question", TurnInputFollowUp)
	input.Context = []string{"an attached chat"}
	_, _ = m.Submit(context.Background(), "s", input)
	if got := waitValue(t, a.starts); got != "question" {
		t.Fatalf("the turn started with %q", got)
	}
	a.releases <- struct{}{}
	if got := waitValue(t, a.contexts); !slices.Equal(got, input.Context) {
		t.Fatalf("context = %q", got)
	}
	if content := harness.ContextContent(input.Context, input.Content); len(content) != 2 || !content[0].Hidden || content[1].Hidden || content[1].Text != "question" {
		t.Fatalf("content for steering = %+v", content)
	}
}

func TestTurnManagerReorderQueued(t *testing.T) {
	a := newTurnManagerTestAgent()
	m := NewTurnManager(context.Background(), a, nil)
	defer m.Close()
	for _, text := range []string{"one", "two", "three", "four"} {
		_, _ = m.Submit(context.Background(), "s", turnInput(text, text, TurnInputFollowUp))
	}
	_ = waitValue(t, a.starts)
	// Unknown and repeated names are ignored; unnamed inputs keep their order.
	if err := m.ReorderQueued("s", []string{"four", "missing", "four", "two"}); err != nil {
		t.Fatal(err)
	}
	var queued []string
	for _, input := range m.Snapshot("s").Inputs {
		if input.State == TurnInputQueued {
			queued = append(queued, input.ID)
		}
	}
	if !slices.Equal(queued, []string{"four", "two", "three"}) {
		t.Fatalf("queue = %v", queued)
	}
	for _, want := range queued {
		a.releases <- struct{}{}
		if got := waitValue(t, a.starts); got != want {
			t.Fatalf("started %q, wanted %q", got, want)
		}
	}
	a.releases <- struct{}{}
}

func TestTurnManagerRejectsDuplicateLiveInputIDs(t *testing.T) {
	a := newTurnManagerTestAgent()
	m := NewTurnManager(context.Background(), a, nil)
	defer m.Close()

	_, err := m.Submit(context.Background(), "s", turnInput("same", "one", TurnInputFollowUp))
	if err != nil {
		t.Fatal(err)
	}
	_ = waitValue(t, a.starts)
	if _, err := m.Submit(context.Background(), "s", turnInput("same", "duplicate", TurnInputFollowUp)); !errors.Is(err, ErrDuplicateInput) {
		t.Fatalf("duplicate submit error = %v", err)
	}

	a.releases <- struct{}{}
	deadline := time.Now().Add(2 * time.Second)
	for len(m.Snapshot("s").Inputs) > 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if _, err := m.Submit(context.Background(), "s", turnInput("same", "reused", TurnInputFollowUp)); err != nil {
		t.Fatalf("completed id should be reusable: %v", err)
	}
	if got := waitValue(t, a.starts); got != "reused" {
		t.Fatalf("reused start = %q", got)
	}
	a.releases <- struct{}{}
}

func TestTurnManagerCancelCanClearQueue(t *testing.T) {
	a := newTurnManagerTestAgent()
	events := make(chan TurnEvent, 32)
	m := NewTurnManager(context.Background(), a, func(ev TurnEvent) { events <- ev })
	defer m.Close()

	_, _ = m.Submit(context.Background(), "s", turnInput("1", "one", TurnInputFollowUp))
	_, _ = m.Submit(context.Background(), "s", turnInput("2", "two", TurnInputFollowUp))
	_ = waitValue(t, a.starts)
	m.CancelAll("s")
	waitForState(t, events, "2", TurnInputCancelled)
	waitForState(t, events, "1", TurnInputCancelled)
	if snap := m.Snapshot("s"); snap.Paused || len(snap.Inputs) != 0 {
		t.Fatalf("cleared snapshot = %+v", snap)
	}
}

func TestTurnManagerContainsAgentPanicAndContinuesQueue(t *testing.T) {
	a := newTurnManagerTestAgent()
	events := make(chan TurnEvent, 32)
	m := NewTurnManager(context.Background(), a, func(ev TurnEvent) { events <- ev })
	defer m.Close()

	_, _ = m.Submit(context.Background(), "s", turnInput("1", "panic", TurnInputFollowUp))
	_, _ = m.Submit(context.Background(), "s", turnInput("2", "after", TurnInputFollowUp))
	failed := waitForState(t, events, "1", TurnInputFailed)
	if failed.Err == nil || failed.Err.Error() != "agent turn panicked: test panic" {
		t.Fatalf("panic error = %v", failed.Err)
	}
	if got := waitValue(t, a.starts); got != "after" {
		t.Fatalf("next start = %q", got)
	}
	a.releases <- struct{}{}
}

func waitingSteer(id, text string) TurnInput {
	input := turnInput(id, text, TurnInputSteer)
	input.Wait = true
	return input
}

func TestTurnManagerSteeringWaitsForATurn(t *testing.T) {
	a := newTurnManagerTestAgent()
	a.steer = true
	events := make(chan TurnEvent, 32)
	m := NewTurnManager(context.Background(), a, func(ev TurnEvent) { events <- ev })
	defer m.Close()

	for _, id := range []string{"a", "b"} {
		if snap, err := m.Submit(context.Background(), "s", waitingSteer(id, "steer "+id)); err != nil || snap.State != TurnInputQueued || snap.Intent != TurnInputSteer {
			t.Fatalf("waiting steer %s = %+v, %v", id, snap, err)
		}
	}
	select {
	case got := <-a.starts:
		t.Fatalf("steering started a turn: %q", got)
	case <-time.After(50 * time.Millisecond):
	}
	if err := m.ReorderQueued("s", []string{"b", "a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Submit(context.Background(), "s", turnInput("1", "one", TurnInputFollowUp)); err != nil {
		t.Fatal(err)
	}
	if got := waitValue(t, a.starts); got != "one" {
		t.Fatalf("started = %q", got)
	}
	a.mu.Lock()
	steers, persisted := slices.Clone(a.steers), a.queues["s"]
	a.mu.Unlock()
	if !slices.Equal(steers, []string{"steer b", "steer a"}) || len(persisted.Inputs) != 0 {
		t.Fatalf("steers = %v, persisted = %+v", steers, persisted)
	}
	a.releases <- struct{}{}
	waitForState(t, events, "a", TurnInputCompleted)
}

func TestTurnManagerWaitingSteeringRetriesWhenItsTurnAnswers(t *testing.T) {
	a := newTurnManagerTestAgent()
	a.steer, a.steerErr = true, ErrNoActiveTurn
	events := make(chan TurnEvent, 32)
	m := NewTurnManager(context.Background(), a, func(ev TurnEvent) { events <- ev })
	defer m.Close()

	_, _ = m.Submit(context.Background(), "s", waitingSteer("w", "guide"))
	_, _ = m.Submit(context.Background(), "s", turnInput("1", "one", TurnInputFollowUp))
	_ = waitValue(t, a.starts)
	if snap := m.Snapshot("s"); len(snap.Inputs) != 2 || snap.Inputs[1].State != TurnInputQueued {
		t.Fatalf("refused steering left the queue: %+v", snap)
	}
	a.mu.Lock()
	a.steerErr = nil
	a.mu.Unlock()
	a.releases <- struct{}{}
	waitForState(t, events, "w", TurnInputSteered)
	waitForState(t, events, "w", TurnInputCompleted)
}

func TestTurnManagerUnsteerableTurnAnswersWaitingSteeringAfterIt(t *testing.T) {
	a := newTurnManagerTestAgent()
	m := NewTurnManager(context.Background(), a, nil)
	defer m.Close()

	_, _ = m.Submit(context.Background(), "s", waitingSteer("w", "later"))
	_, _ = m.Submit(context.Background(), "s", turnInput("1", "one", TurnInputFollowUp))
	_ = waitValue(t, a.starts)
	if snap := m.Snapshot("s"); len(snap.Inputs) != 2 || snap.Inputs[1].Intent != TurnInputFollowUp {
		t.Fatalf("snapshot = %+v", snap)
	}
	a.releases <- struct{}{}
	if got := waitValue(t, a.starts); got != "later" {
		t.Fatalf("started = %q", got)
	}
	a.releases <- struct{}{}
}

func TestTurnManagerWaitingSteeringLeavesWithTheQueue(t *testing.T) {
	a := newTurnManagerTestAgent()
	a.steer = true
	m := NewTurnManager(context.Background(), a, nil)
	defer m.Close()

	_, _ = m.Submit(context.Background(), "s", waitingSteer("w", "old instructions"))
	if err := m.StopSession(context.Background(), "s"); err != nil {
		t.Fatal(err)
	}
	if snap := m.Snapshot("s"); len(snap.Inputs) != 0 {
		t.Fatalf("snapshot after stop = %+v", snap)
	}
	_, _ = m.Submit(context.Background(), "s", turnInput("1", "one", TurnInputFollowUp))
	_ = waitValue(t, a.starts)
	a.mu.Lock()
	steers := slices.Clone(a.steers)
	a.mu.Unlock()
	if len(steers) != 0 {
		t.Fatalf("a stopped session's steering reached the next turn: %v", steers)
	}
	a.releases <- struct{}{}
}

func TestTurnManagerWaitingSteeringQueuedAgainStartsATurn(t *testing.T) {
	a := newTurnManagerTestAgent()
	a.steer = true
	m := NewTurnManager(context.Background(), a, nil)
	defer m.Close()

	_, _ = m.Submit(context.Background(), "s", waitingSteer("w", "steer"))
	if err := m.ReplaceQueued("s", "w", waitingSteer("", "still steering")); err != nil {
		t.Fatal(err)
	}
	if snap := m.Snapshot("s"); len(snap.Inputs) != 1 || snap.Inputs[0].Intent != TurnInputSteer {
		t.Fatalf("snapshot = %+v", snap)
	}
	if err := m.ReplaceQueued("s", "w", turnInput("", "now", TurnInputFollowUp)); err != nil {
		t.Fatal(err)
	}
	if got := waitValue(t, a.starts); got != "now" {
		t.Fatalf("started = %q", got)
	}
	a.releases <- struct{}{}
}

func TestTurnManagerSteeringBeingDeliveredCannotBeEdited(t *testing.T) {
	base := newTurnManagerTestAgent()
	base.steer = true
	a := &blockingSteerAgent{turnManagerTestAgent: base, started: make(chan struct{}), release: make(chan struct{})}
	events := make(chan TurnEvent, 32)
	m := NewTurnManager(context.Background(), a, func(ev TurnEvent) { events <- ev })
	defer m.Close()

	_, _ = m.Submit(context.Background(), "s", waitingSteer("w", "old instructions"))
	_, _ = m.Submit(context.Background(), "s", turnInput("1", "one", TurnInputFollowUp))
	waitValue(t, a.started)
	if err := m.ReplaceQueued("s", "w", waitingSteer("", "new instructions")); !errors.Is(err, ErrInputNotQueued) {
		t.Fatalf("edit during delivery = %v", err)
	}
	if err := m.RemoveQueued("s", "w"); !errors.Is(err, ErrInputNotQueued) {
		t.Fatalf("removal during delivery = %v", err)
	}
	close(a.release)
	if ev := waitForState(t, events, "w", TurnInputSteered); ev.Input.Content[0].Text != "old instructions" {
		t.Fatalf("steered %q, delivered old instructions", ev.Input.Content[0].Text)
	}
	_ = waitValue(t, base.starts)
	base.releases <- struct{}{}
}

type cancelOnSteerAgent struct {
	*turnManagerTestAgent
	once   sync.Once
	cancel func()
}

func (a *cancelOnSteerAgent) Steer(ctx context.Context, sessionID string, input TurnInput) error {
	if err := a.turnManagerTestAgent.Steer(ctx, sessionID, input); err != nil {
		return err
	}
	a.once.Do(a.cancel)
	return nil
}

func TestTurnManagerSteeringTakenBeforeACancelIsNotDeliveredAgain(t *testing.T) {
	base := newTurnManagerTestAgent()
	base.steer = true
	a := &cancelOnSteerAgent{turnManagerTestAgent: base}
	events := make(chan TurnEvent, 32)
	m := NewTurnManager(context.Background(), a, func(ev TurnEvent) { events <- ev })
	defer m.Close()
	a.cancel = func() { _ = m.CancelCurrent("s") }

	_, _ = m.Submit(context.Background(), "s", waitingSteer("w", "apply once"))
	_, _ = m.Submit(context.Background(), "s", turnInput("1", "one", TurnInputFollowUp))
	waitForState(t, events, "w", TurnInputCancelled) // it ends with the turn that took it
	_, _ = m.Submit(context.Background(), "s", turnInput("2", "two", TurnInputFollowUp))
	for _, want := range []string{"one", "two"} {
		if got := waitValue(t, base.starts); got != want {
			t.Fatalf("started %q, want %q", got, want)
		}
	}
	base.mu.Lock()
	steers := slices.Clone(base.steers)
	base.mu.Unlock()
	if len(steers) != 1 {
		t.Fatalf("steering delivered %d times: %v", len(steers), steers)
	}
	base.releases <- struct{}{}
}

// handoverSteerAgent holds steering in delivery until released with nil, which takes it, or an error.
type handoverSteerAgent struct {
	*turnManagerTestAgent
	started chan struct{}
	release chan error
}

func (a *handoverSteerAgent) Steer(ctx context.Context, sessionID string, input TurnInput) error {
	close(a.started)
	if err := <-a.release; err != nil {
		return err
	}
	return a.turnManagerTestAgent.Steer(ctx, sessionID, input)
}

func TestTurnManagerStopDuringSteeringDelivery(t *testing.T) {
	for name, refusal := range map[string]error{"taken": nil, "refused": ErrNoActiveTurn} {
		t.Run(name, func(t *testing.T) {
			base := newTurnManagerTestAgent()
			base.steer = true
			a := &handoverSteerAgent{turnManagerTestAgent: base, started: make(chan struct{}), release: make(chan error, 1)}
			events := make(chan TurnEvent, 32)
			m := NewTurnManager(context.Background(), a, func(ev TurnEvent) { events <- ev })
			defer m.Close()

			_, _ = m.Submit(context.Background(), "s", waitingSteer("w", "guide"))
			_, _ = m.Submit(context.Background(), "s", turnInput("1", "one", TurnInputFollowUp))
			waitValue(t, a.started)
			if err := m.CancelTurn("s", "1", true); err != nil {
				t.Fatal(err)
			}
			a.release <- refusal
			var states []TurnInputState
			stopped := false
			for deadline := time.After(2 * time.Second); !stopped || len(states) == 0 || states[len(states)-1] != TurnInputCancelled; {
				select {
				case ev := <-events:
					if ev.InputID == "w" {
						states = append(states, ev.State)
					}
					stopped = stopped || ev.InputID == "1" && ev.State == TurnInputCancelled
				case <-deadline:
					t.Fatalf("steering states: %v", states)
				}
			}
			// Steering the agent took ends with its turn; refused steering ends with the stop.
			want := []TurnInputState{TurnInputQueued, TurnInputSteered, TurnInputCancelled}
			if refusal != nil {
				want = []TurnInputState{TurnInputQueued, TurnInputCancelled}
			}
			if !slices.Equal(states, want) {
				t.Fatalf("steering states = %v, want %v", states, want)
			}
			if snap := m.Snapshot("s"); len(snap.Inputs) != 0 {
				t.Fatalf("the stop left %+v", snap.Inputs)
			}
		})
	}
}

// slowSetupAgent accepts steering while its turn's setup has not returned yet.
type slowSetupAgent struct {
	*turnManagerTestAgent
	setup, proceed chan struct{}
}

func (a *slowSetupAgent) Send(ctx context.Context, id string, input []harness.Content) (iter.Seq2[harness.Message, error], error) {
	close(a.setup)
	<-a.proceed
	return a.turnManagerTestAgent.Send(ctx, id, input)
}

func TestTurnManagerWaitingSteeringKeepsItsOrder(t *testing.T) {
	base := newTurnManagerTestAgent()
	base.steer = true
	a := &slowSetupAgent{turnManagerTestAgent: base, setup: make(chan struct{}), proceed: make(chan struct{})}
	m := NewTurnManager(context.Background(), a, nil)
	defer m.Close()

	_, _ = m.Submit(context.Background(), "s", waitingSteer("a", "first"))
	_, _ = m.Submit(context.Background(), "s", turnInput("1", "one", TurnInputFollowUp))
	<-a.setup
	snap, err := m.Submit(context.Background(), "s", waitingSteer("b", "second"))
	close(a.proceed)
	if err != nil || snap.State != TurnInputQueued {
		t.Fatalf("steering behind waiting steering = %+v, %v", snap, err)
	}
	_ = waitValue(t, base.starts)
	base.mu.Lock()
	steers := slices.Clone(base.steers)
	base.mu.Unlock()
	if !slices.Equal(steers, []string{"first", "second"}) {
		t.Fatalf("steering arrived as %v", steers)
	}
	base.releases <- struct{}{}
}

func TestTurnManagerInvalidReplacementLeavesTheSessionUsable(t *testing.T) {
	a := newTurnManagerTestAgent()
	m := NewTurnManager(context.Background(), a, nil)

	_, _ = m.Submit(context.Background(), "s", waitingSteer("w", "guide"))
	if err := m.ReplaceQueued("s", "w", turnInput("", "guide", "bogus")); !errors.Is(err, ErrInvalidIntent) {
		t.Fatalf("invalid replacement = %v", err)
	}
	snapshot := make(chan TurnSnapshot, 1)
	go func() { snapshot <- m.Snapshot("s") }()
	select {
	case snap := <-snapshot:
		if len(snap.Inputs) != 1 || snap.Inputs[0].Input.Content[0].Text != "guide" {
			t.Fatalf("snapshot = %+v", snap)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("an invalid replacement left the session locked") // Close would wait for it too
	}
	m.Close()
}

func TestTurnManagerQueueOfWaitingSteeringIsNotPaused(t *testing.T) {
	a := newTurnManagerTestAgent()
	a.steer, a.steerErr = true, ErrNoActiveTurn
	events := make(chan TurnEvent, 32)
	m := NewTurnManager(context.Background(), a, func(ev TurnEvent) { events <- ev })
	defer m.Close()

	_, _ = m.Submit(context.Background(), "s", turnInput("1", "one", TurnInputFollowUp))
	_ = waitValue(t, a.starts)
	_, _ = m.Submit(context.Background(), "s", waitingSteer("w", "guide"))
	_, _ = m.Submit(context.Background(), "s", turnInput("2", "two", TurnInputFollowUp))
	if err := m.CancelCurrent("s"); err != nil {
		t.Fatal(err)
	}
	waitForState(t, events, "1", TurnInputCancelled)
	if !m.Snapshot("s").Paused {
		t.Fatal("stopping the turn did not pause its queue")
	}
	if err := m.RemoveQueued("s", "2"); err != nil {
		t.Fatal(err)
	}
	if snap := m.Snapshot("s"); snap.Paused || len(snap.Inputs) != 1 {
		t.Fatalf("waiting steering alone stays paused: %+v", snap)
	}
}

type chattyTestAgent struct {
	*turnManagerTestAgent
	done chan struct{}
}

func (a *chattyTestAgent) Send(context.Context, string, []harness.Content) (iter.Seq2[harness.Message, error], error) {
	return func(yield func(harness.Message, error) bool) {
		defer close(a.done)
		for range 500 {
			if !yield(harness.Message{Role: harness.RoleAssistant, Content: []harness.Content{{Text: "delta"}}}, nil) {
				return
			}
		}
	}, nil
}

func TestTurnManagerEditsWaitingSteeringWhileItsTurnStreams(t *testing.T) {
	base := newTurnManagerTestAgent()
	base.steer, base.steerErr = true, ErrNoActiveTurn
	a := &chattyTestAgent{turnManagerTestAgent: base, done: make(chan struct{})}
	m := NewTurnManager(context.Background(), a, nil)
	defer m.Close()

	_, _ = m.Submit(context.Background(), "s", waitingSteer("w", "old instructions"))
	_, _ = m.Submit(context.Background(), "s", turnInput("1", "one", TurnInputFollowUp))
	for range 500 {
		if err := m.ReplaceQueued("s", "w", waitingSteer("", "new instructions")); err != nil && !errors.Is(err, ErrInputNotQueued) {
			t.Fatal(err)
		}
	}
	waitValue(t, a.done)
}

// emptySteerAgent refuses steering without content, as the builtin harness does.
type emptySteerAgent struct{ *turnManagerTestAgent }

func (a *emptySteerAgent) Steer(ctx context.Context, id string, input TurnInput) error {
	if len(input.Content) == 0 {
		return ErrNoActiveTurn
	}
	return a.turnManagerTestAgent.Steer(ctx, id, input)
}

func TestTurnManagerWaitingSteeringEditedIntoACompactionRunsAsOne(t *testing.T) {
	a := &emptySteerAgent{newTurnManagerTestAgent()}
	a.steer = true
	events := make(chan TurnEvent, 32)
	m := NewTurnManager(context.Background(), a, func(ev TurnEvent) { events <- ev })
	defer m.Close()

	_, _ = m.Submit(context.Background(), "s", waitingSteer("w", "guide w"))
	_, _ = m.Submit(context.Background(), "s", waitingSteer("later", "guide later"))
	if err := m.ReplaceQueued("s", "w", TurnInput{Intent: TurnInputSteer, Wait: true, Compact: true}); err != nil {
		t.Fatal(err)
	}
	if ev := waitForState(t, events, "w", TurnInputActive); !ev.Input.Compact || ev.Intent != TurnInputFollowUp {
		t.Fatalf("the edited steering runs as %+v", ev.Input)
	}
	waitForState(t, events, "w", TurnInputFailed) // the test agent cannot compact
	_, _ = m.Submit(context.Background(), "s", turnInput("1", "one", TurnInputFollowUp))
	_ = waitValue(t, a.starts)
	a.mu.Lock()
	steers := slices.Clone(a.steers)
	a.mu.Unlock()
	if !slices.Equal(steers, []string{"guide later"}) {
		t.Fatalf("steers = %v", steers)
	}
	a.releases <- struct{}{}
}
