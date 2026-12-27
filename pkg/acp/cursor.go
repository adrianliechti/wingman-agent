package acp

import (
	"context"
	"encoding/json"
	"maps"
	"slices"

	"github.com/google/uuid"
)

// CursorUpdate describes an opaque position in one session. An omitted
// capabilities patch leaves it unchanged, while null retires the cursor.
type CursorUpdate struct {
	CursorId     string                    `json:"cursorId"`
	Capabilities Patch[CursorCapabilities] `json:"capabilities,omitzero"`
	Anchor       *CursorAnchor             `json:"anchor,omitempty"`
	Meta         Meta                      `json:"_meta,omitempty"`
}

type CursorCapabilities struct {
	Fork   *Capability `json:"fork,omitempty"`
	Rewind *Capability `json:"rewind,omitempty"`
	Meta   Meta        `json:"_meta,omitempty"`
}

type CursorAnchor struct {
	Type         string     `json:"type"`
	Position     string     `json:"position"`
	MessageId    MessageId  `json:"messageId,omitempty"`
	ToolCallId   ToolCallId `json:"toolCallId,omitempty"`
	CompactionId string     `json:"compactionId,omitempty"`
	Meta         Meta       `json:"_meta,omitempty"`
}

type forkCursor struct {
	anchor CursorAnchor
	point  string // backend position, or empty for a whole-session clone
}

// ForkCursorResolver looks up a retained backend position after a reconnect.
// Returning an empty point means the cursor does not belong to this session.
type ForkCursorResolver interface {
	ResolveForkCursor(ctx context.Context, id SessionId, cwd, cursor string) (string, error)
}

// ForkCursorID gives a saved position the same opaque name across connections.
// The bridge resolves the ID against the source history, so accepting one
// never requires trusting a client-supplied turn ID or maintaining a sidecar.
func ForkCursorID(id SessionId, point string) string {
	key, _ := json.Marshal([3]string{"acp/fork", string(id), point})
	return uuid.NewSHA1(uuid.NameSpaceOID, key).String()
}

// ReplayForkPoint remembers a saved turn boundary after its entities were
// replayed. Cursor notifications follow the history, before replay_complete.
func ReplayForkPoint(ctx context.Context, conn ClientConnection, id SessionId, point string) {
	c, ok := conn.(*AgentConnection)
	if !ok || point == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.sessions[id]
	if s == nil || !s.replaying || Arrival(ctx) != s.replaySequence || s.lastAnchor.Type == "" {
		return
	}
	cursor := s.retainedCursor(id, point)
	if cursor == "" {
		return
	}
	if s.cursors == nil {
		s.cursors = make(map[string]forkCursor)
	}
	s.cursors[cursor] = forkCursor{anchor: s.lastAnchor, point: point}
}

// A CLI can finish another turn before flushing its transcript. A retained
// cursor must never move to a different entity, including during replay.
func (s *agentSession) retainedCursor(id SessionId, point string) string {
	if point == "" {
		return ""
	}
	cursor := ForkCursorID(id, point)
	if old, ok := s.cursors[cursor]; ok && old.anchor.key() != s.lastAnchor.key() {
		return ""
	}
	return cursor
}

// Observe creation order, not patch order. For example, a late tool result
// may update a call that preceded the last agent message.
func (s *agentSession) recordEntity(u SessionUpdate) {
	a := CursorAnchor{Position: "after"}
	switch {
	case u.UserMessage != nil:
		a.Type, a.MessageId = "user_message", u.UserMessage.MessageId
	case u.AgentMessage != nil:
		a.Type, a.MessageId = "agent_message", u.AgentMessage.MessageId
	case u.AgentThought != nil:
		a.Type, a.MessageId = "agent_thought", u.AgentThought.MessageId
	case u.ToolCallUpdate != nil:
		a.Type, a.ToolCallId = "tool_call", u.ToolCallUpdate.ToolCallId
	default:
		return
	}
	key := a.key()
	if !s.reportedEntities[key] {
		s.reportedEntities[key] = true
		s.lastAnchor = a
	}
}

func (a CursorAnchor) key() string {
	if a.Type == "tool_call" {
		return "tool:" + string(a.ToolCallId)
	}
	return a.Type + ":" + string(a.MessageId)
}

func (c *AgentConnection) sendCursor(ctx context.Context, id SessionId, cursor string, anchor CursorAnchor) error {
	return c.sendLocked(ctx, id, SessionUpdate{CursorUpdate: &CursorUpdate{
		CursorId: cursor, Anchor: &anchor, Capabilities: PatchSet(CursorCapabilities{Fork: &Capability{}}),
	}})
}

func (c *AgentConnection) announceCursor(ctx context.Context, id SessionId, s *agentSession, point string) error {
	a := s.lastAnchor
	if c.capabilities.Fork == nil || s.closed {
		return nil
	}
	if a.Type == "" {
		c.retireTip(ctx, id, s)
		return nil
	}
	if s.cursors == nil {
		s.cursors = make(map[string]forkCursor)
	}
	cursor := s.retainedCursor(id, point)
	if cursor == "" {
		point = ""
		if old, ok := s.cursors[s.latestCursor]; ok && old.point == "" && old.anchor.key() == a.key() {
			cursor = s.latestCursor
		}
	}
	if cursor == "" || cursor != s.latestCursor {
		c.retireTip(ctx, id, s)
		if cursor == "" {
			cursor = uuid.NewString()
		}
	}
	if s.replaying {
		// A full replay rebuilds the client's cursor list. Re-issue every
		// retained position whose anchor was included, with the tip last.
		for _, key := range slices.Sorted(maps.Keys(s.cursors)) {
			previous := s.cursors[key]
			if key != cursor && s.reportedEntities[previous.anchor.key()] {
				if err := c.sendCursor(ctx, id, key, previous.anchor); err != nil {
					return err
				}
			}
		}
	}
	if err := c.sendCursor(ctx, id, cursor, a); err != nil {
		return err
	}
	s.cursors[cursor] = forkCursor{anchor: a, point: point}
	s.latestCursor = cursor
	return nil
}

// A bridge that can only clone the current tip loses that fork point
// when a new prompt is inserted. Never silently copy the newer history.
func (c *AgentConnection) retireTip(ctx context.Context, id SessionId, s *agentSession) {
	if s.latestCursor == "" {
		return
	}
	if s.cursors[s.latestCursor].point == "" {
		delete(s.cursors, s.latestCursor)
		if !s.replaying {
			_ = c.sendLocked(ctx, id, SessionUpdate{CursorUpdate: &CursorUpdate{CursorId: s.latestCursor, Capabilities: PatchNull[CursorCapabilities]()}})
		}
	}
	s.latestCursor = ""
}

// Hold the source still until the backend has made the copy. Sessions that
// were never active on this connection can be forked by their stored ID.
func (c *AgentConnection) beginFork(p *setupRequest) (func(), error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.sessions[p.SessionId]
	if p.CursorId != nil {
		var cursor forkCursor
		var known bool
		if s != nil {
			cursor, known = s.cursors[*p.CursorId]
		}
		if known {
			p.forkPoint = cursor.point
		} else {
			// Avoid doing any history I/O under the session lock.
			candidate, err := uuid.Parse(*p.CursorId)
			p.resolver, _ = c.agent.(ForkCursorResolver)
			if err != nil || candidate.Version() != 5 || p.resolver == nil {
				return nil, NewInvalidParams("unknown or expired fork cursor")
			}
		}
	}
	if s == nil {
		return func() {}, nil
	}
	if s.closing != nil || s.restoring || s.turn != nil && p.forkPoint == "" && p.resolver == nil {
		return nil, NewRequestError(CodeInvalidRequest, "Cannot fork while the source session is busy", nil)
	}
	s.forking++
	s.requests.Add(1)
	return func() {
		c.mu.Lock()
		s.forking--
		s.startNext()
		c.mu.Unlock()
		s.requests.Done()
	}, nil
}
