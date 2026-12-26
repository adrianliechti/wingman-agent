package task

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// KindMessage marks a message that a running background agent sent to the agent
// that launched it. The agent keeps running, so it reports no outcome.
const KindMessage = "message"

// sendRetry bounds how long Send waits for an agent that is just starting or
// just finishing to accept the message.
const (
	sendRetry    = 10 * time.Second
	sendInterval = 50 * time.Millisecond
)

// ErrNotBackground rejects a message to the launching agent from a child it is
// blocked on: nothing would read it before the child's report.
var ErrNotBackground = errors.New("the agent that launched you is waiting for your final report and reads no messages until then; put this in the report")

// SetDeliver installs the hook that hands a message to the running agent. It
// returns false while the agent has no turn that could still read it.
func (t *Task) SetDeliver(fn func(message string) bool) {
	t.mu.Lock()
	t.deliver = fn
	t.mu.Unlock()
}

// Background reports whether the current run is detached from the agent that
// launched it, which is then free to read messages.
func (t *Task) Background() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.background
}

// Deliver gives message to a running agent, which reads it before its next
// step. It returns false when the agent finished before it could accept it.
func (t *Task) Deliver(ctx context.Context, message string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, sendRetry)
	defer cancel()
	for {
		t.mu.Lock()
		running := t.status == StatusRunning && !t.stopped
		fn := t.deliver
		finishing := t.finishing
		t.mu.Unlock()
		if running && fn != nil && fn(message) {
			return true, nil
		}
		if !running && !finishing {
			return false, nil
		}
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return false, fmt.Errorf("agent %s did not accept the message; try again", t.ID)
			}
			return false, ctx.Err()
		case <-time.After(sendInterval):
		}
	}
}

// Send gives message to a running agent, or resumes a finished one with it.
func (t *Task) Send(ctx context.Context, message string) (resumed bool, err error) {
	delivered, err := t.Deliver(ctx, message)
	if delivered || err != nil {
		return false, err
	}
	return true, t.ResumeContext(ctx, message)
}

// Report sends text from the running task to the agent that launched it: to a
// Wait in progress, which returns with it, or else as an event.
func (r *Registry) Report(t *Task, text string) error {
	info := t.Info()
	if !t.Background() {
		return ErrNotBackground
	}
	ev := Event{
		Task: t, ID: t.ID, Kind: KindMessage, MessageID: uuid.NewString()[:8],
		Description: t.Description, AgentType: t.AgentType,
		Seq: info.Seq, Status: StatusRunning, Result: text, Elapsed: info.Elapsed,
	}
	r.mu.Lock()
	if r.ctx.Err() != nil {
		r.mu.Unlock()
		return errors.New("session is shutting down")
	}
	held := r.waiters > 0
	if held {
		r.inbox = append(r.inbox, ev)
		r.wakeLocked()
	}
	r.mu.Unlock()
	if !held {
		r.Publish(ev)
	}
	return nil
}

// wakeLocked makes every Wait in progress look at the current state again.
func (r *Registry) wakeLocked() {
	close(r.stateCh)
	r.stateCh = make(chan struct{})
}

// takeQueuedMessages moves messages sent before the Wait into its inbox. The
// host may not have read them yet, or not read events at all.
func (r *Registry) takeQueuedMessages() {
	var messages, rest []Event
	for range len(r.events) {
		select {
		case ev := <-r.events:
			if ev.Kind == KindMessage {
				messages = append(messages, ev)
			} else {
				rest = append(rest, ev)
			}
		default:
		}
	}
	for _, ev := range rest {
		r.send(ev)
	}
	r.mu.Lock()
	r.inbox = append(messages, r.inbox...)
	r.mu.Unlock()
}

func (r *Registry) takeInbox() []Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	inbox := r.inbox
	r.inbox = nil
	return inbox
}
