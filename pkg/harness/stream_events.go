package harness

import "context"

// StreamEvent describes a lifecycle boundary in an Agent.Send stream. These
// events are separate from Message because they are transport concerns, not
// conversational content that can be retained or sent back to a model.
type StreamEvent uint8

const (
	// StreamEventReset asks a consumer to discard visible deltas from the
	// current failed attempt since its last commit before retrying the request.
	StreamEventReset StreamEvent = iota + 1
	// StreamEventCommit marks completed output as accepted into retained
	// history. It can occur during a response, before its terminal event.
	// A later retry reset must not discard output preceding this checkpoint.
	StreamEventCommit
	// StreamEventReady reports that the backend has accepted the prompt.
	// The turn can take input even if the model has yet to produce output.
	StreamEventReady
)

// StreamEventHandlers declares the lifecycle operations a stream consumer can
// actually perform. In particular, a non-nil Reset is a capability promise:
// the consumer can discard uncommitted deltas from the failed attempt before
// Send retries it.
type StreamEventHandlers struct {
	Reset  func()
	Commit func()
	Retry  func(RetryInfo)
	Ready  func()
}

type streamEventHandlersKey struct{}

type noToolPreviewsKey struct{}

// WithoutToolCallPreviews skips partial argument snapshots for consumers
// that only display completed calls. A dropped connection during a hidden
// preview can then be retried without retracting visible output.
func WithoutToolCallPreviews(ctx context.Context) context.Context {
	return context.WithValue(ctx, noToolPreviewsKey{}, true)
}

// WithStreamEventHandlers installs synchronous lifecycle operations for an
// Agent.Send consumer. Handlers must return quickly.
func WithStreamEventHandlers(ctx context.Context, handlers StreamEventHandlers) context.Context {
	if handlers.Reset == nil && handlers.Commit == nil && handlers.Retry == nil && handlers.Ready == nil {
		return ctx
	}
	return context.WithValue(ctx, streamEventHandlersKey{}, handlers)
}

// EmitStreamEvent synchronously publishes a lifecycle event to the sink in
// ctx. It reports whether the consumer implements that exact event; agents
// must not retry after visible partial output unless Reset is implemented.
func EmitStreamEvent(ctx context.Context, event StreamEvent) bool {
	handlers, _ := ctx.Value(streamEventHandlersKey{}).(StreamEventHandlers)
	var handler func()
	switch event {
	case StreamEventReset:
		handler = handlers.Reset
	case StreamEventCommit:
		handler = handlers.Commit
	case StreamEventReady:
		handler = handlers.Ready
	}
	if handler == nil {
		return false
	}
	handler()
	return true
}
