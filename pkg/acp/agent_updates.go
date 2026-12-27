package acp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
)

// wire encodes a message for the client. Keys of _meta objects that are not
// namespaced are reserved for the protocol, so an agent's own are dropped.
// Tool input and output are the agent's data and stay as they are.
func wire(v any) (json.RawMessage, error) {
	data, err := json.Marshal(v)
	if err != nil || !bytes.Contains(data, []byte(`"_meta"`)) {
		return data, err
	}
	var tree any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&tree); err != nil {
		return nil, err
	}
	if !dropReservedMeta(tree) {
		return data, nil
	}
	return json.Marshal(tree)
}

func dropReservedMeta(value any) (changed bool) {
	switch node := value.(type) {
	case []any:
		for _, v := range node {
			changed = dropReservedMeta(v) || changed
		}
	case map[string]any:
		for k, v := range node {
			switch k {
			case "_meta":
				fields, ok := v.(map[string]any)
				if !ok {
					continue
				}
				for name := range fields {
					if !namespacedMetaKey(name) {
						delete(fields, name)
						changed = true
					}
				}
				if len(fields) == 0 {
					delete(node, k)
					changed = true
				}
			case "rawInput", "rawOutput", "data", "structuredContent":
			default:
				changed = dropReservedMeta(v) || changed
			}
		}
	}
	return changed
}

// namespacedMetaKey reports whether a _meta key may go on the wire: one under
// Wingman's own prefix or under a reverse-DNS one.
func namespacedMetaKey(name string) bool {
	prefix, local, ok := strings.Cut(name, "/")
	return ok && local != "" && (prefix == MetaNamespace || strings.Contains(prefix, "."))
}

func (c *AgentConnection) sendCumulativeUsage(ctx context.Context, id SessionId, s *agentSession) error {
	if s.tokens == nil {
		return nil
	}
	return c.sendLocked(ctx, id, SessionUpdate{UsageUpdate: &UsageUpdate{
		CumulativeUsage: PatchSet(CumulativeUsage{TokenCounts: *s.tokens}),
	}})
}

// A client may react to a response as the write is returning. Flush pending
// updates first so subsequent requests and notifications keep their order.
func (c *AgentConnection) flushWrittenSetupLocked(s *agentSession, id SessionId) {
	c.rpc.awaitWrite()
	select {
	case <-s.setup:
		c.flushSetupLocked(s, id)
	default:
	}
}

func (c *AgentConnection) sendLocked(ctx context.Context, id SessionId, update SessionUpdate) error {
	if s := c.sessions[id]; s != nil {
		if s.closed && !cancelledIdle(update.StateUpdate) {
			return nil
		}
		if s.setup != nil {
			c.flushWrittenSetupLocked(s, id)
		}
		if !s.ready || s.setup != nil {
			s.recordEntity(update)
			s.deferred = append(s.deferred, update)
			return nil
		}
		s.recordEntity(update)
		if update.ConfigOptionUpdate != nil {
			config, err := json.Marshal(nonNil(update.ConfigOptionUpdate.ConfigOptions))
			if err != nil {
				return err
			}
			if bytes.Equal(s.lastConfig, config) {
				return nil
			}
			s.lastConfig = config
		}
	}
	params, err := wire(SessionNotification{SessionId: id, Update: update})
	if err != nil {
		return err
	}
	return c.rpc.SendNotification(ctx, MethodSessionUpdate, params)
}

func cancelledIdle(state *StateUpdate) bool {
	return state != nil && state.State == SessionStateIdle && state.StopReason != nil && *state.StopReason == StopReasonCancelled
}

// SessionUpdate reports a change of a session to the client.
func (c *AgentConnection) SessionUpdate(ctx context.Context, p SessionNotification) error {
	if p.Update.AgentMessageChunk != nil || p.Update.AgentThoughtChunk != nil || p.Update.ToolCall != nil {
		// Output means the backend took the prompt: answer the prompt request
		// before the first update of its turn.
		c.mu.Lock()
		s := c.sessions[p.SessionId]
		var turn *agentTurn
		var accept func(string)
		if s != nil {
			turn = s.turn
			if turn != nil {
				accept = turn.accept
			}
		}
		c.mu.Unlock()
		if accept != nil {
			accept("")
			select {
			case <-turn.acknowledged:
			case <-ctx.Done():
				return ctx.Err()
			case <-c.ctx.Done():
				return c.ctx.Err()
			}
		}
	}

	id := p.SessionId
	c.mu.Lock()
	s := c.sessionLocked(id)
	closed, cwd := s.closed, s.cwd
	c.mu.Unlock()
	if closed {
		return nil
	}
	// Turning a file replacement into a patch compares its texts line by
	// line. That is done here, where it does not hold up the connection.
	update := resolveUpdate(p.Update, cwd)

	c.mu.Lock()
	defer c.mu.Unlock()
	s = c.sessionLocked(id)
	if s.closed {
		return nil
	}
	if s.replaying && (Arrival(ctx) != s.replaySequence || update.Notice != nil || update.UsageUpdate != nil || update.TokenUsage != nil) {
		// Only the resume request produces history. Hold live updates back
		// before assigning message IDs or applying tool transitions. The
		// caller may reuse what it passed once this returns.
		held, err := cloneUpdate(update)
		if err == nil {
			s.afterReplay = append(s.afterReplay, held)
		}
		return err
	}
	return c.updateLocked(ctx, id, s, update)
}

func cloneUpdate(update SessionUpdate) (SessionUpdate, error) {
	if update.ToolCall != nil {
		call := *update.ToolCall
		call.Content, call.Locations = slices.Clone(call.Content), slices.Clone(call.Locations)
		call.RawInput, call.RawOutput = bytes.Clone(call.RawInput), bytes.Clone(call.RawOutput)
		return SessionUpdate{ToolCall: &call}, nil
	}
	data, err := json.Marshal(update)
	if err != nil {
		return SessionUpdate{}, err
	}
	var held SessionUpdate
	return held, json.Unmarshal(data, &held)
}

// resolveUpdate makes the paths of a tool call absolute and turns file
// replacements into diffs. It leaves what the caller passed untouched.
func resolveUpdate(update SessionUpdate, cwd string) SessionUpdate {
	switch {
	case update.ToolCall != nil:
		call := *update.ToolCall
		call.Content, call.Locations = resolveContent(call.Content, cwd), resolveLocations(call.Locations, cwd)
		update.ToolCall = &call
	case update.ToolCallUpdate != nil:
		call := resolveToolCall(*update.ToolCallUpdate, cwd)
		update.ToolCallUpdate = &call
	case update.ToolCallContentChunk != nil:
		chunk := *update.ToolCallContentChunk
		chunk.Content = resolveContent([]ToolCallContent{chunk.Content}, cwd)[0]
		update.ToolCallContentChunk = &chunk
	}
	return update
}

func resolveToolCall(call ToolCallUpdate, cwd string) ToolCallUpdate {
	if content, ok := call.Content.Value(); ok {
		call.Content = PatchSet(resolveContent(content, cwd))
	}
	if locations, ok := call.Locations.Value(); ok {
		call.Locations = PatchSet(resolveLocations(locations, cwd))
	}
	return call
}

func resolveContent(content []ToolCallContent, cwd string) []ToolCallContent {
	if content == nil {
		return nil
	}
	resolved := make([]ToolCallContent, len(content))
	for i, item := range content {
		switch {
		case item.Replacement != nil:
			replacement := *item.Replacement
			replacement.Path = ResolvePath(replacement.Path, cwd)
			item = ToolCallContent{Diff: replacement.Diff()}
		case item.Diff != nil:
			diff := *item.Diff
			diff.Changes = slices.Clone(diff.Changes)
			for j := range diff.Changes {
				diff.Changes[j].Path = ResolvePath(diff.Changes[j].Path, cwd)
			}
			item.Diff = &diff
		}
		resolved[i] = item
	}
	return resolved
}

func resolveLocations(locations []ToolCallLocation, cwd string) []ToolCallLocation {
	resolved := slices.Clone(locations)
	for i := range resolved {
		resolved[i].Path = ResolvePath(resolved[i].Path, cwd)
	}
	return resolved
}

func (c *AgentConnection) updateLocked(ctx context.Context, id SessionId, s *agentSession, u SessionUpdate) error {
	switch {
	case u.TokenUsage != nil:
		s.tokens = s.tokens.plus(u.TokenUsage.Usage)
		if s.turn != nil {
			s.turn.reportedTokens = true
		}
	case u.SessionInfoUpdate != nil:
		if !u.SessionInfoUpdate.Title.IsUnset() {
			s.info.Title = u.SessionInfoUpdate.Title
		}
		if !u.SessionInfoUpdate.UpdatedAt.IsUnset() {
			s.info.UpdatedAt = u.SessionInfoUpdate.UpdatedAt
		}
		if s.restoring {
			return nil
		}
	case u.AvailableCommandsUpdate != nil:
		s.commands = nonNil(u.AvailableCommandsUpdate.AvailableCommands)
		if !s.ready || s.restoring {
			return nil
		}
	case u.ConfigOptionUpdate != nil:
		s.config = u.ConfigOptionUpdate.ConfigOptions
		if s.restoring {
			return nil
		}
	case u.UserMessageChunk != nil, u.AgentMessageChunk != nil, u.AgentThoughtChunk != nil:
		kind := u.Kind()
		var chunk ContentChunk
		switch {
		case u.UserMessageChunk != nil:
			chunk = *u.UserMessageChunk
		case u.AgentMessageChunk != nil:
			chunk = *u.AgentMessageChunk
		default:
			chunk = *u.AgentThoughtChunk
		}
		if chunk.MessageId == "" {
			if s.lastKind != kind {
				if s.replaying {
					// A replayed message keeps its ID across resumes.
					s.replayMessage++
					s.lastMessage = MessageId(uuid.NewSHA1(uuid.NameSpaceOID, fmt.Appendf(nil, "%s/%s/%d", id, kind, s.replayMessage)).String())
				} else {
					s.lastMessage = MessageId(uuid.NewString())
				}
			}
			chunk.MessageId = s.lastMessage
		}
		s.lastKind, s.lastMessage = kind, chunk.MessageId
		key := strings.TrimSuffix(kind, "_chunk") + ":" + string(chunk.MessageId)
		if !s.reportedEntities[key] {
			// Creating the message replaces its content and metadata, so a
			// client that resumes with messages it already holds does not
			// append to them twice.
			message := &Message{MessageId: chunk.MessageId, Content: PatchSet([]ContentBlock{}), Meta: PatchNull[Meta]()}
			var entity SessionUpdate
			switch {
			case u.UserMessageChunk != nil:
				entity.UserMessage = message
			case u.AgentMessageChunk != nil:
				entity.AgentMessage = message
			default:
				entity.AgentThought = message
			}
			if err := c.sendLocked(ctx, id, entity); err != nil {
				return err
			}
		}
		switch {
		case u.UserMessageChunk != nil:
			u = SessionUpdate{UserMessageChunk: &chunk}
		case u.AgentMessageChunk != nil:
			u = SessionUpdate{AgentMessageChunk: &chunk}
		default:
			u = SessionUpdate{AgentThoughtChunk: &chunk}
		}
	case u.ToolCall != nil, u.ToolCallUpdate != nil:
		snapshot := u.ToolCall != nil
		var call ToolCallUpdate
		if snapshot {
			call = u.ToolCall.patch()
		} else {
			call = *u.ToolCallUpdate
		}
		if meta, ok := call.Meta.Value(); ok {
			kept := Meta{}
			for name, value := range meta {
				if namespacedMetaKey(name) {
					kept[name] = value
				}
			}
			call.Meta = PatchSet(kept)
			if len(kept) == 0 {
				call.Meta = Patch[Meta]{}
			}
		}
		previous, seen := s.toolStatuses[call.ToolCallId]
		key := "tool:" + string(call.ToolCallId)
		firstReplay := s.replaying && !s.reportedEntities[key]
		if firstReplay {
			if _, ok := call.Meta.Value(); !ok {
				call.Meta = PatchNull[Meta]()
			} else if err := c.sendLocked(ctx, id, SessionUpdate{ToolCallUpdate: &ToolCallUpdate{ToolCallId: call.ToolCallId, Meta: PatchNull[Meta]()}}); err != nil {
				return err
			}
		}
		if snapshot && (!seen || firstReplay) {
			call.fillNull()
		}
		if !call.Status.IsUnset() {
			next, _ := call.Status.Value()
			if next == "" {
				next = ToolCallStatusPending
			}
			switch {
			case previous == ToolCallStatusCompleted || previous == ToolCallStatusFailed || previous == ToolCallStatusCancelled,
				seen && previous != ToolCallStatusPending && next == ToolCallStatusPending:
				// A replay may show earlier states. A live update may add
				// output to a finished call, but cannot restart it or reset
				// its status.
				if !s.replaying && next != previous {
					call.Status = Patch[ToolCallStatus]{}
				}
			default:
				s.toolStatuses[call.ToolCallId] = next
			}
		} else if !seen {
			s.toolStatuses[call.ToolCallId] = ToolCallStatusPending
		}
		s.lastKind = ""
		u = SessionUpdate{ToolCallUpdate: &call}
	}
	return c.sendLocked(ctx, id, u)
}

// interaction ties a request to the user to its session: the request ends
// with the session or its turn, and the session reports requires_action
// while a foreground turn waits for the answer.
func (c *AgentConnection) interaction(ctx context.Context, id SessionId, background bool) (context.Context, func()) {
	c.mu.Lock()
	s := c.sessionLocked(id)
	combined, cancel := context.WithCancel(context.WithValue(ctx, orderedCancellationKey{}, true))
	stop := context.AfterFunc(s.ctx, cancel)
	if s.closed {
		cancel()
	} else {
		s.requests.Add(1)
	}
	registered := !s.closed
	stopTurn := func() bool { return false }
	turn := s.turn
	if turn != nil && !background {
		if turn.ctx.Err() != nil {
			cancel()
		} else {
			stopTurn = context.AfterFunc(turn.ctx, cancel)
		}
	}
	foreground := !background && !s.closed && turn != nil && combined.Err() == nil
	if foreground {
		turn.interactions.Add(1)
		s.interactions++
		if s.interactions == 1 {
			_ = c.sendLocked(ctx, id, SessionUpdate{StateUpdate: &StateUpdate{State: SessionStateRequiresAction}})
		}
	}
	c.mu.Unlock()
	return combined, func() {
		if registered {
			defer s.requests.Done()
		}
		stop()
		stopTurn()
		cancel()
		c.mu.Lock()
		defer c.mu.Unlock()
		if foreground {
			defer turn.interactions.Done()
			s.interactions--
			if s.interactions == 0 && s.turn == turn && turn.ctx.Err() == nil {
				_ = c.sendLocked(c.ctx, id, SessionUpdate{StateUpdate: &StateUpdate{State: SessionStateRunning}})
			}
		}
	}
}

// RequestPermission asks the user to decide. A request without a title takes
// the title of the tool call it is about.
func (c *AgentConnection) RequestPermission(ctx context.Context, p RequestPermissionRequest) (RequestPermissionResponse, error) {
	ctx, finish := c.interaction(ctx, p.SessionId, false)
	defer finish()
	c.mu.Lock()
	cwd := c.sessionLocked(p.SessionId).cwd
	c.mu.Unlock()
	if p.Subject != nil && p.Subject.ToolCall != nil {
		subject := *p.Subject.ToolCall
		subject.ToolCall = resolveToolCall(subject.ToolCall, cwd)
		// The permission does not change what the tool call is doing.
		subject.ToolCall.Status = Patch[ToolCallStatus]{}
		if title, ok := subject.ToolCall.Title.Value(); ok && p.Title == "" {
			p.Title = title
		}
		p.Subject = &RequestPermissionSubject{ToolCall: &subject}
	}
	if p.Title == "" {
		p.Title = "Allow this action?"
	}
	params, err := wire(p)
	if err != nil {
		return RequestPermissionResponse{}, err
	}
	response, err := SendRequest[RequestPermissionResponse](c.rpc, ctx, MethodSessionRequestPermission, params)
	if err != nil {
		return RequestPermissionResponse{}, err
	}
	if response.Outcome.Selected == nil {
		// A dismissed dialog is a refusal, not a cancellation of the turn.
		response.Outcome = NewRequestPermissionOutcomeCancelled()
		if ctx.Err() == nil {
			for _, option := range p.Options {
				if option.Kind == PermissionOptionKindRejectOnce {
					response.Outcome = NewRequestPermissionOutcomeSelected(option.OptionId)
					break
				}
			}
		}
	}
	return response, nil
}

// CreateElicitation asks the user for input.
func (c *AgentConnection) CreateElicitation(ctx context.Context, p CreateElicitationRequest) (CreateElicitationResponse, error) {
	if id := p.SessionId(); id != "" {
		background, _ := ctx.Value(backgroundInteractionKey{}).(bool)
		var finish func()
		ctx, finish = c.interaction(ctx, id, background)
		defer finish()
	}
	params, err := wire(p)
	if err != nil {
		return CreateElicitationResponse{}, err
	}
	return SendRequest[CreateElicitationResponse](c.rpc, ctx, MethodElicitationCreate, params)
}
