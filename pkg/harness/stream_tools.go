package harness

import (
	"context"
	"errors"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
)

type toolStopKey struct{}

// Each tool round owns its stop scope, so child-agent stops cannot cancel the
// parent's turn. Cancellation prevents queued calls from reaching executors.
func withToolStop(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(ctx)
	return context.WithValue(ctx, toolStopKey{}, cancel), func() { cancel(nil) }
}

func stopToolTurn(ctx context.Context, reason string) {
	if cancel, ok := ctx.Value(toolStopKey{}).(context.CancelCauseFunc); ok {
		cancel(hookStopError(reason))
	}
}

// Completed calls start while the response is still streaming. Results are
// collected in call order after the response, keeping them behind its items in
// provider history. Reads may overlap; mutations wait for earlier work and
// prevent later reads from overtaking them.
type streamToolRound struct {
	agent   *Agent
	ctx     context.Context
	tools   []tool.Tool
	calls   []*streamToolCall
	barrier <-chan struct{}
	reads   []<-chan struct{}
	slots   chan struct{}
}

type streamToolCall struct {
	call    ToolCall
	done    chan struct{}
	outcome toolCallOutcome
}

func (r *streamToolRound) start(call ToolCall) {
	if len(r.calls) == 0 {
		r.agent.beginToolRound()
		limit := r.agent.MaxParallelTools
		if limit == 0 {
			limit = DefaultMaxParallelTools
		}
		if limit > 0 {
			r.slots = make(chan struct{}, limit)
		}
	}
	entry := &streamToolCall{call: call, done: make(chan struct{})}
	previous := r.barrier
	var reads []<-chan struct{}
	var admitted chan struct{}
	if r.agent.isReadOnly(call, r.tools) {
		// Queue reads in call order. Once a read has a slot, the next
		// can take whichever slot opens first, even while it is running.
		if r.slots != nil {
			admitted = make(chan struct{})
			r.barrier = admitted
		}
		r.reads = append(r.reads, entry.done)
	} else {
		reads = r.reads
		r.reads = nil
		r.barrier = entry.done
	}
	r.calls = append(r.calls, entry)
	go func() {
		defer close(entry.done)
		if previous != nil {
			<-previous
		}
		for _, done := range reads {
			<-done
		}
		if admitted != nil {
			r.slots <- struct{}{}
			close(admitted)
			defer func() { <-r.slots }()
		}
		entry.outcome = r.agent.runSingleToolCallOutcomeDeferred(r.ctx, call, r.tools)
	}()
}

func (r *streamToolRound) drain(yield func(Message, error) bool) error {
	var err error
	for _, entry := range r.calls {
		<-entry.done
		outcome := r.agent.commitToolOutcome(entry.call, entry.outcome)
		message := toolResultMessage(entry.call, outcome.result)
		if !outcome.recorded {
			if appendErr := r.agent.appendMessages(message); appendErr != nil {
				err = errors.Join(err, appendErr)
				continue
			}
		}
		if err == nil && !yield(message, nil) {
			err = errYieldStopped
		}
	}
	if stop, ok := errors.AsType[hookStopError](context.Cause(r.ctx)); ok {
		err = errors.Join(err, stop)
	}
	return err
}
