package code

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"go.opentelemetry.io/otel/trace"

	"github.com/adrianliechti/wingman-agent/pkg/harness"
)

type TurnInputIntent string

const (
	TurnInputFollowUp TurnInputIntent = "follow_up"
	TurnInputSteer    TurnInputIntent = "steer"
)

type TurnInputState string

const (
	TurnInputQueued     TurnInputState = "queued"
	TurnInputActive     TurnInputState = "active"
	TurnInputSteered    TurnInputState = "steered"
	TurnInputCompleted  TurnInputState = "completed"
	TurnInputCancelled  TurnInputState = "cancelled"
	TurnInputFailed     TurnInputState = "failed"
	TurnInputIncomplete TurnInputState = "incomplete"
)

type TurnFeatures struct {
	Steer bool `json:"steer"`
}

// TurnFeatureProvider advertises optional in-turn behavior. FIFO follow-up
// queueing is supplied by TurnManager for every Agent; providers only need to
// advertise behavior that must be implemented by the backend itself.
type TurnFeatureProvider interface {
	TurnFeatures(sessionID string) TurnFeatures
}

// TurnSteerer injects input into the currently active turn. ErrNoActiveTurn and
// ErrTurnNotSteerable ask TurnManager to preserve the input as a FIFO follow-up,
// or, for an input that waits, ErrNoActiveTurn to keep it waiting; other errors
// are returned to the caller. Implementations must not mutate
// input and must copy its content if they retain it after Steer returns.
type TurnSteerer interface {
	Steer(ctx context.Context, sessionID string, input TurnInput) error
}

var (
	// ErrNoActiveTurn means a steer lost the active-turn boundary race.
	ErrNoActiveTurn = errors.New("no active turn")
	// ErrTurnNotSteerable means the active backend turn rejects same-turn input.
	ErrTurnNotSteerable = errors.New("active turn is not steerable")
	// ErrInputNotQueued means a queue mutation targeted an input that is not
	// queued, or steering that is being delivered to its turn.
	ErrInputNotQueued = errors.New("turn input is not queued")
	// ErrDuplicateInput means an input ID is already live in the session.
	ErrDuplicateInput = errors.New("turn input id already exists")
	// ErrInvalidIntent means the input requested an unsupported routing mode.
	ErrInvalidIntent = errors.New("invalid turn input intent")
)

type TurnInput struct {
	ID      string            `json:"id"`
	Content []harness.Content `json:"content"`
	Intent  TurnInputIntent   `json:"intent"`
	// Display is the original visible input, persisted with the execution payload.
	// A nil display denotes an older queue record and is normalized on read.
	Display *TurnInputDisplay `json:"display,omitempty"`
	Origin  string            `json:"origin,omitempty"`
	// Compact runs compaction instead of a model turn; Content is its focus.
	Compact bool `json:"compact,omitempty"`
	// Context is what the model reads before the input and the transcript does
	// not show. Agents receive it through harness.WithInputContext.
	Context []string `json:"context,omitempty"`
	// Wait keeps a steer that no turn can take queued until a turn runs,
	// instead of making it a follow-up that starts one.
	Wait bool `json:"wait,omitempty"`
	// TraceParent is the client's span that the turn belongs to. A queue does
	// not save it: that span is long over when a recovered input runs.
	TraceParent trace.SpanContext `json:"-"`
}

type TurnInputDisplay struct {
	Text   string   `json:"text"`
	Files  []string `json:"files,omitempty"`
	Images []string `json:"images,omitempty"`
	// Chats are the chats whose conversation Context holds.
	Chats []ChatRef `json:"chats,omitempty"`
	// Source is the input in its client's own form, which a host shows as is.
	Source json.RawMessage `json:"source,omitempty"`
}

func CloneTurnInput(input TurnInput) TurnInput {
	input.Content = harness.CloneContent(input.Content)
	input.Context = append([]string(nil), input.Context...)
	if input.Display != nil {
		display := *input.Display
		display.Files = append([]string(nil), display.Files...)
		display.Images = append([]string(nil), display.Images...)
		display.Chats = append([]ChatRef(nil), display.Chats...)
		display.Source = slices.Clone(display.Source)
		input.Display = &display
	}
	return input
}

// TurnQueueState contains only inputs that have not started. Active and
// steered inputs are represented by the runtime ledger and are never replayed
// automatically after a crash.
type TurnQueueState struct {
	Inputs []TurnInput `json:"inputs,omitempty"`
	Paused bool        `json:"paused,omitempty"`
}

// TurnQueueStore is an optional Agent capability used by TurnManager. A
// backend that does not implement it keeps the existing in-memory behavior.
type TurnQueueStore interface {
	LoadTurnQueue(sessionID string) (TurnQueueState, error)
	SaveTurnQueue(sessionID string, state TurnQueueState) error
}

type TurnInputSnapshot struct {
	ID       string
	State    TurnInputState
	Intent   TurnInputIntent
	Position int
	Input    TurnInput
}

type TurnSnapshot struct {
	Inputs     []TurnInputSnapshot
	Paused     bool
	Compacting bool
	Features   TurnFeatures
	Error      error
}

type TurnEvent struct {
	SessionID string
	InputID   string
	State     TurnInputState
	Intent    TurnInputIntent
	Position  int
	Input     TurnInput
	// StreamEvent carries a transport lifecycle boundary separately from
	// conversational messages.
	StreamEvent harness.StreamEvent
	Retry       *harness.RetryInfo
	// Message is only valid for the duration of the synchronous event handler.
	// Handlers that retain it must copy its content.
	Message *harness.Message
	// Compaction is a compact input's result, reported before its terminal state.
	Compaction *harness.CompactResult
	Err        error
	// Executed is true only for the primary input whose Agent.Send call ended.
	// Steered and removed queued inputs also receive terminal states but must not
	// trigger turn-finalization side effects such as checkpoints.
	Executed bool
}
