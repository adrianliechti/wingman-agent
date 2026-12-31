package remote

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"slices"
	"strings"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/google/uuid"
	types "github.com/microsoft/agent-host-protocol/clients/go/ahptypes"
)

const (
	stopTimeout  = 5 * time.Second
	steerTimeout = 5 * time.Second // the UI waits for it
)

func (a *Agent) TurnFeatures(string) code.TurnFeatures { return code.TurnFeatures{Steer: true} }

func (a *Agent) newMessage(contexts []string, input []harness.Content) types.Message {
	message := types.Message{Origin: types.MessageOrigin{Kind: types.MessageKindUser}, Meta: a.promptMeta()}
	attach := func(value *types.SimpleMessageAttachment) {
		value.Type = types.MessageAttachmentKindSimple
		message.Attachments = append(message.Attachments, types.MessageAttachment{Value: value})
	}
	for _, text := range contexts {
		attach(&types.SimpleMessageAttachment{Label: "Context", ModelRepresentation: &text})
	}
	var visible []string
	for _, content := range input {
		switch {
		case content.File != nil:
			media, data, ok := strings.Cut(strings.TrimPrefix(content.File.Data, "data:"), ";base64,")
			if ok {
				message.Attachments = append(message.Attachments, types.MessageAttachment{Value: &types.MessageEmbeddedResourceAttachment{
					Type: types.MessageAttachmentKindEmbeddedResource, Label: content.File.Name, ContentType: media, Data: data,
				}})
			}
		case content.Hidden && content.Text != "":
			attach(&types.SimpleMessageAttachment{Label: "Context", ModelRepresentation: &content.Text})
		case content.Text != "":
			visible = append(visible, content.Text)
		}
	}
	message.Text = strings.Join(visible, "\n")
	return message
}

func pendingMessage(kind types.PendingMessageKind, id string, message types.Message) types.StateAction {
	return types.StateAction{Value: &types.ChatPendingMessageSetAction{Type: types.ActionTypeChatPendingMessageSet, Kind: kind, Id: id, Message: message}}
}

// Send hands the input to the host's queue, which starts it once the chat is
// idle: another device may have a turn running.
func (a *Agent) Send(ctx context.Context, id string, input []harness.Content) (iter.Seq2[harness.Message, error], error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(input) == 0 {
		return nil, code.ErrEmptyInput
	}
	turn := harness.InputIDFromContext(ctx)
	if turn == "" {
		turn = uuid.NewString()
	}
	a.mu.Lock()
	s := a.sessions[id]
	if s == nil {
		a.mu.Unlock()
		return nil, fmt.Errorf("%s: %w", id, code.ErrSessionNotFound)
	}
	if s.gone != nil {
		a.mu.Unlock()
		if err := a.LoadSession(ctx, id); err != nil {
			return nil, err
		}
		return a.Send(ctx, id, input)
	}
	if s.streaming != "" {
		a.mu.Unlock()
		return nil, code.ErrTurnInProgress
	}
	s.streaming, s.streamed, s.unused = turn, 0, false
	a.mu.Unlock()
	message := a.newMessage(harness.InputContextFromContext(ctx), input)
	if err := a.deliver(ctx, s, pendingMessage(types.PendingMessageKindQueued, turn, message)); err != nil {
		if ctx.Err() != nil {
			a.takeBack(ctx, s, turn)
		}
		a.finish(s)
		return nil, err
	}
	return func(yield func(harness.Message, error) bool) {
		defer a.finish(s)
		if err := a.stream(ctx, s, turn, yield); err != nil {
			yield(harness.Message{}, err)
		}
	}, nil
}

// deliver repeats an action whose answer a lost connection swallowed; the host
// knows a message or a request by its ID and takes it once.
func (a *Agent) deliver(ctx context.Context, s *session, action types.StateAction) error {
	for {
		a.mu.Lock()
		chat, online := s.chat.Resource, a.online
		if a.client != nil {
			online = nil
		}
		a.mu.Unlock()
		if online != nil {
			wait, cancel := context.WithTimeout(ctx, requestTimeout)
			select {
			case <-online:
			case <-wait.Done():
			}
			cancel()
			if ctx.Err() != nil {
				return ctx.Err()
			}
		}
		err := a.dispatch(ctx, chat, action)
		if !errors.Is(err, errDisconnected) || online != nil {
			return err
		}
		time.Sleep(100 * time.Millisecond) // until the lost connection is noticed
	}
}

// takeBack stops a turn whose message was on its way when the user gave up.
func (a *Agent) takeBack(ctx context.Context, s *session, turn string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopTimeout)
	defer cancel()
	for {
		a.mu.Lock()
		news, connected := s.news, a.client != nil && !a.detached
		arrived := s.runs(turn) || s.waits(turn)
		a.mu.Unlock()
		if arrived {
			a.interrupt(ctx, s, turn)
		}
		if arrived || !connected {
			return
		}
		select {
		case <-news:
		case <-ctx.Done():
			return
		}
	}
}

func (a *Agent) finish(s *session) {
	a.mu.Lock()
	s.streaming, s.streamed = "", 0
	s.rebuild(true)
	s.publish()
	chat, late := s.chat.Resource, s.missedSteering()
	a.mu.Unlock()
	for _, message := range late {
		a.work.Go(func() { a.answerLate(a.ctx, chat, message) })
	}
	a.changed(s)
}

// missedSteering are the inputs of this side that no turn took.
func (s *session) missedSteering() []types.PendingMessage {
	if s.chat.ActiveTurn != nil {
		return nil
	}
	var missed []types.PendingMessage
	for _, message := range s.chat.QueuedMessages {
		if message.Kind != nil && *message.Kind == types.PendingMessageKindSteering && slices.Contains(s.steered, message.Id) {
			missed = append(missed, message)
		}
	}
	return missed
}

// answerLate starts a turn for steering that would wait for the next one.
func (a *Agent) answerLate(ctx context.Context, chat string, message types.PendingMessage) {
	_ = a.dispatch(ctx, chat, pendingMessage(types.PendingMessageKindQueued, message.Id, message.Message))
}

func (a *Agent) stream(ctx context.Context, s *session, turn string, yield func(harness.Message, error) bool) error {
	view := &turnView{turn: turn}
	a.mu.Lock()
	links := a.links
	a.mu.Unlock()
	var stopped <-chan time.Time
	interrupted := ctx.Done()
	for {
		a.mu.Lock()
		news := s.news
		update := turnUpdate{state: turnRuns}
		if !s.resending {
			if update = view.next(s); update.state != turnUnknown {
				links = a.links
			}
		}
		if update.state == turnUnknown && s.gone == nil && a.links != links && s.chat.ActiveTurn == nil && a.client != nil {
			update.state, update.err = turnEnded, fmt.Errorf("%s was restarted and no longer runs this turn", a.config.Computer)
		}
		if s.gone != nil {
			update.state, update.err = turnEnded, s.gone
		}
		a.mu.Unlock()

		if update.reset {
			harness.EmitStreamEvent(ctx, harness.StreamEventReset)
		}
		for _, notice := range update.notices {
			a.notify(s.id, code.Notice{Message: notice})
		}
		for _, message := range update.messages {
			if !yield(message, nil) {
				a.leave(ctx, s, turn)
				return nil
			}
		}
		a.mu.Lock()
		if update.settled > s.streamed {
			s.streamed = update.settled
			s.rebuild(false)
			a.mu.Unlock()
			harness.EmitStreamEvent(ctx, harness.StreamEventCommit)
		} else {
			a.mu.Unlock()
		}
		if update.state == turnEnded {
			if err := ctx.Err(); err != nil {
				return err
			}
			return update.err
		}

		select {
		case <-news:
		case <-interrupted:
			interrupted = nil
			if !a.leave(ctx, s, turn) {
				return ctx.Err()
			}
			stopped = time.After(stopTimeout)
		case <-stopped:
			return ctx.Err()
		}
	}
}

// leave stops a turn and reports whether its end is worth waiting for.
func (a *Agent) leave(ctx context.Context, s *session, turn string) bool {
	a.mu.Lock()
	detached := a.detached
	a.mu.Unlock()
	if detached {
		return false
	}
	stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopTimeout)
	defer cancel()
	return a.interrupt(stop, s, turn)
}

// interrupt stops a turn, or takes back its message while it waits.
func (a *Agent) interrupt(ctx context.Context, s *session, turn string) bool {
	a.mu.Lock()
	chat := s.chat.Resource
	var action types.StateAction
	switch {
	case s.runs(turn):
		action.Value = &types.ChatTurnCancelledAction{Type: types.ActionTypeChatTurnCancelled, TurnId: turn}
	case s.waits(turn):
		action.Value = &types.ChatPendingMessageRemovedAction{Type: types.ActionTypeChatPendingMessageRemoved, Kind: types.PendingMessageKindQueued, Id: turn}
	}
	a.mu.Unlock()
	if action.Value == nil || a.dispatch(ctx, chat, action) != nil {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return s.runs(turn)
}

func (s *session) runs(turn string) bool {
	return s.chat.ActiveTurn != nil && s.chat.ActiveTurn.Id == turn
}

func (s *session) waits(turn string) bool {
	return slices.ContainsFunc(s.chat.QueuedMessages, func(m types.PendingMessage) bool { return m.Id == turn })
}

// Busy reports a turn that another device, or the host itself, started.
func (a *Agent) Busy(id string) bool {
	return read(a, id, func(s *session) bool { return s.streaming == "" && s.chat.ActiveTurn != nil })
}

// Cancel stops such a turn; those of Send end with their context.
func (a *Agent) Cancel(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.sessions[id]
	if s == nil || a.detached || s.streaming != "" || s.chat.ActiveTurn == nil {
		return
	}
	turn := s.chat.ActiveTurn.Id
	a.work.Go(func() {
		ctx, cancel := context.WithTimeout(a.ctx, stopTimeout)
		defer cancel()
		a.interrupt(ctx, s, turn)
	})
}

func (a *Agent) Steer(ctx context.Context, id string, input code.TurnInput) error {
	a.mu.Lock()
	s := a.sessions[id]
	if s == nil || s.chat.ActiveTurn == nil {
		a.mu.Unlock()
		return code.ErrNoActiveTurn
	}
	if s.streaming != "" && !s.runs(s.streaming) { // the turn it is meant for still waits
		a.mu.Unlock()
		return code.ErrTurnNotSteerable
	}
	chat := s.chat.Resource
	s.steered = append(s.steered, input.ID)
	a.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, steerTimeout)
	defer cancel()
	message := a.newMessage(nil, input.Content)
	if err := a.dispatch(ctx, chat, pendingMessage(types.PendingMessageKindSteering, input.ID, message)); err != nil {
		return err
	}
	a.mu.Lock()
	late := s.missedSteering()
	a.mu.Unlock()
	for _, message := range late {
		a.answerLate(ctx, chat, message)
	}
	return nil
}

type turnState int

const (
	turnUnknown turnState = iota
	turnRuns              // or waits in the queue
	turnEnded
)

type turnUpdate struct {
	state    turnState
	err      error
	messages []harness.Message
	notices  []string
	reset    bool
	settled  int // parts that are shown in full and no longer change
}

// turnView turns the changing state of a turn into stream messages.
type turnView struct {
	turn  string
	shown []shownPart
}

type shownPart struct {
	id     string
	text   string
	status string
}

func (v *turnView) next(s *session) turnUpdate {
	var update turnUpdate
	var parts []types.ResponsePart
	if s.runs(v.turn) {
		update.state, parts = turnRuns, s.chat.ActiveTurn.ResponseParts
	} else if i := slices.IndexFunc(s.chat.Turns, func(turn types.Turn) bool { return turn.Id == v.turn }); i >= 0 {
		turn := s.chat.Turns[i]
		update.state, parts = turnEnded, turn.ResponseParts
		switch turn.State {
		case types.TurnStateCancelled:
			update.err = fmt.Errorf("stopped on another device: %w", context.Canceled)
		case types.TurnStateError:
			update.err = errors.New("the turn failed")
			for _, part := range parts {
				if failure, ok := part.Value.(*types.ErrorResponsePart); ok {
					update.err = errors.New(failure.Error.Message)
				}
			}
		}
	} else {
		if s.waits(v.turn) {
			update.state = turnRuns
		}
		return update
	}
	if update.settled = settled(parts); update.state == turnEnded {
		update.settled = len(parts)
	}
	// Steering shows nothing here, and the host may move it.
	parts = slices.DeleteFunc(slices.Clone(parts), func(part types.ResponsePart) bool {
		p, ok := part.Value.(*types.SystemNotificationResponsePart)
		if ok {
			_, ok = steeringOf(p)
		}
		return ok
	})
	for i, part := range parts {
		id, message, next := partDelta(part, v.at(i))
		// The host can take back what an attempt that failed had said.
		if i < len(v.shown) && next.id != v.shown[i].id {
			v.shown = v.shown[:i]
			update.reset = true
			id, message, next = partDelta(part, shownPart{})
		}
		if i == len(v.shown) {
			v.shown = append(v.shown, shownPart{})
			if p, ok := part.Value.(*types.SystemNotificationResponsePart); ok && id == "notice" {
				update.notices = append(update.notices, p.Content.AsText())
			}
		}
		v.shown[i] = next
		if len(message.Content) > 0 {
			update.messages = append(update.messages, message)
		}
	}
	if len(parts) < len(v.shown) {
		v.shown = v.shown[:len(parts)]
		update.reset = true
	}
	return update
}

func (v *turnView) at(i int) shownPart {
	if i < len(v.shown) {
		return v.shown[i]
	}
	return shownPart{}
}

// partDelta is what a part says beyond what was shown of it.
func partDelta(part types.ResponsePart, shown shownPart) (string, harness.Message, shownPart) {
	message := harness.Message{Role: harness.RoleAssistant}
	added := func(id, text string) (string, shownPart) {
		if id == shown.id && strings.HasPrefix(text, shown.text) {
			return text[len(shown.text):], shownPart{id: id, text: text}
		}
		if id == shown.id {
			return "", shownPart{id: id, text: text} // rewritten; the history shows it
		}
		return text, shownPart{id: id, text: text}
	}
	switch p := part.Value.(type) {
	case *types.MarkdownResponsePart:
		delta, next := added(p.Id, markdownText(p))
		if delta != "" {
			message.Content = []harness.Content{{Text: delta, TextID: p.Id}}
		}
		return p.Id, message, next
	case *types.ReasoningResponsePart:
		delta, next := added(p.Id, p.Content)
		if delta != "" {
			message.Content = []harness.Content{{Reasoning: &harness.Reasoning{ID: p.Id, Summary: delta}}}
		}
		return p.Id, message, next
	case *types.ToolCallResponsePart:
		next := shownPart{id: toolCallID(p.ToolCall)}
		if approval(p) {
			return next.id, message, next
		}
		call, result := toolState(p.ToolCall)
		if call == nil {
			return next.id, message, next
		}
		next.text, next.status = call.Args, "running"
		if call.Partial {
			next.status = "partial"
		}
		if result != nil {
			next.status = "ended"
		}
		if next == shown {
			return next.id, message, next
		}
		if shown.status != next.status || shown.text != next.text {
			if result == nil || shown.status == "" {
				message.Content = append(message.Content, harness.Content{ToolCall: call})
			}
			if result != nil {
				message.Content = append(message.Content, harness.Content{ToolResult: result})
			}
		}
		return next.id, message, next
	case *types.SystemNotificationResponsePart:
		return "notice", message, shownPart{id: "notice"}
	case *types.InputRequestResponsePart:
		return p.Request.Id, message, shownPart{id: p.Request.Id}
	}
	return "other", message, shownPart{id: "other"}
}
