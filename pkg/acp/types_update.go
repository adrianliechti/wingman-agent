package acp

import (
	"encoding/json"
	"fmt"
)

// SessionNotification is the params of session/update.
type SessionNotification struct {
	SessionId SessionId     `json:"sessionId"`
	Update    SessionUpdate `json:"update"`
	Meta      Meta          `json:"_meta,omitempty"`
}

// SessionUpdate is one change to a session that an agent reports.
//
// Messages are entities keyed by their message ID: a chunk appends content
// to a message, and UserMessage, AgentMessage and AgentThought create a
// message or replace its content. Tool calls and plans are keyed by their
// IDs in the same way.
type SessionUpdate struct {
	UserMessageChunk  *ContentChunk
	AgentMessageChunk *ContentChunk
	AgentThoughtChunk *ContentChunk
	UserMessage       *Message
	AgentMessage      *Message
	AgentThought      *Message
	StateUpdate       *StateUpdate
	// ToolCall is the whole state of a tool call. It is written as a
	// tool_call_update that sets every field and never read from the wire.
	ToolCall                *ToolCall
	ToolCallUpdate          *ToolCallUpdate
	ToolCallContentChunk    *ToolCallContentChunk
	PlanUpdate              *PlanUpdate
	PlanRemoved             *PlanRemoved
	AvailableCommandsUpdate *AvailableCommandsUpdate
	ConfigOptionUpdate      *ConfigOptionUpdate
	SessionInfoUpdate       *SessionInfoUpdate
	UsageUpdate             *UsageUpdate
	TokenUsage              *TokenUsage
	CursorUpdate            *CursorUpdate
	Notice                  *Notice
	ReplayComplete          *ReplayComplete
	// Other is an update of a kind this package does not model, such as a
	// terminal or a subagent update.
	Other json.RawMessage
}

// ContentChunk appends content to a message. An agent may leave MessageId
// empty: its connection then continues the current message of that kind.
type ContentChunk struct {
	MessageId MessageId    `json:"messageId"`
	Content   ContentBlock `json:"content"`
	Meta      Meta         `json:"_meta,omitempty"`
}

// Message creates a message or changes one. Content that is left out keeps
// what the client has.
type Message struct {
	MessageId MessageId             `json:"messageId"`
	Content   Patch[[]ContentBlock] `json:"content,omitzero"`
	Meta      Patch[Meta]           `json:"_meta,omitzero"`
}

type SessionState string

const (
	SessionStateRunning        SessionState = "running"
	SessionStateIdle           SessionState = "idle"
	SessionStateRequiresAction SessionState = "requires_action"
	SessionStateUnknown        SessionState = "unknown"
)

// StateUpdate reports what a session is doing. An idle state ends a turn and
// then carries its stop reason; with StopReasonError it also carries Error.
type StateUpdate struct {
	State      SessionState     `json:"state"`
	Background []BackgroundWork `json:"background,omitempty"`
	StopReason *StopReason      `json:"stopReason,omitempty"`
	Error      *RequestError    `json:"error,omitempty"`
	Meta       Meta             `json:"_meta,omitempty"`
	// Earlier v2 previews carried the turn's usage on the idle update.
	// It is read for compatibility, never sent.
	Usage *Usage `json:"-"`
}

// BackgroundWork is work that continues while the session is otherwise idle
// or waiting. Type is "terminal", "tool_call" or "subagent".
type BackgroundWork struct {
	Type       string      `json:"type"`
	TerminalId *TerminalId `json:"terminalId,omitempty"`
	ToolCallId *ToolCallId `json:"toolCallId,omitempty"`
	SessionId  *SessionId  `json:"sessionId,omitempty"`
	Meta       Meta        `json:"_meta,omitempty"`
}

// ToolCallContentChunk appends one item to a tool call's content.
type ToolCallContentChunk struct {
	ToolCallId ToolCallId      `json:"toolCallId"`
	Content    ToolCallContent `json:"content"`
	Meta       Meta            `json:"_meta,omitempty"`
}

// DefaultPlanId is the plan of an agent that keeps a single plan.
const DefaultPlanId PlanId = "plan"

// PlanUpdate creates a plan or replaces its content.
type PlanUpdate struct {
	Plan PlanUpdateContent `json:"plan"`
	Meta Meta              `json:"_meta,omitempty"`
}

type PlanUpdateContent struct {
	Items    *PlanItems
	Markdown *PlanMarkdown
	Other    json.RawMessage
}

type PlanItems struct {
	PlanId  PlanId      `json:"planId"`
	Entries []PlanEntry `json:"entries"`
	Meta    Meta        `json:"_meta,omitempty"`
}

type PlanMarkdown struct {
	PlanId  PlanId  `json:"planId"`
	Content string  `json:"content"`
	Path    *string `json:"path,omitempty"`
	Meta    Meta    `json:"_meta,omitempty"`
}

func (p PlanItems) MarshalJSON() ([]byte, error) {
	type plain PlanItems
	v := plain(p)
	v.Entries = nonNil(v.Entries)
	return json.Marshal(v)
}

func (c PlanUpdateContent) MarshalJSON() ([]byte, error) {
	switch {
	case c.Items != nil:
		return tagged("type", "items", c.Items)
	case c.Markdown != nil:
		return tagged("type", "markdown", c.Markdown)
	case len(c.Other) > 0:
		return c.Other, nil
	}
	return nil, fmt.Errorf("acp: empty plan")
}

func (c *PlanUpdateContent) UnmarshalJSON(data []byte) error {
	tag, err := tagOf(data, "type")
	if err != nil {
		return err
	}
	*c = PlanUpdateContent{}
	switch tag {
	case "items":
		type plain PlanItems
		var items plain
		if err := json.Unmarshal(data, &items); err != nil {
			return err
		}
		c.Items = (*PlanItems)(&items)
		return nil
	case "markdown":
		c.Markdown = &PlanMarkdown{}
		return json.Unmarshal(data, c.Markdown)
	}
	c.Other = append(json.RawMessage(nil), data...)
	return nil
}

type PlanRemoved struct {
	PlanId PlanId `json:"planId"`
	Meta   Meta   `json:"_meta,omitempty"`
}

type AvailableCommandsUpdate struct {
	AvailableCommands []AvailableCommand `json:"availableCommands"`
	Meta              Meta               `json:"_meta,omitempty"`
}

func (u AvailableCommandsUpdate) MarshalJSON() ([]byte, error) {
	type plain AvailableCommandsUpdate
	p := plain(u)
	p.AvailableCommands = nonNil(p.AvailableCommands)
	return json.Marshal(p)
}

// ConfigOptionUpdate carries the session's whole set of config options.
type ConfigOptionUpdate struct {
	ConfigOptions []SessionConfigOption `json:"configOptions"`
	Meta          Meta                  `json:"_meta,omitempty"`
}

func (u ConfigOptionUpdate) MarshalJSON() ([]byte, error) {
	type plain ConfigOptionUpdate
	p := plain(u)
	p.ConfigOptions = nonNil(p.ConfigOptions)
	return json.Marshal(p)
}

type SessionInfoUpdate struct {
	Title     Patch[string] `json:"title,omitzero"`
	UpdatedAt Patch[string] `json:"updatedAt,omitzero"`
	Meta      Patch[Meta]   `json:"_meta,omitzero"`
}

type Cost struct {
	Amount   float64 `json:"amount"`
	Currency string  `json:"currency"`
	Meta     Meta    `json:"_meta,omitempty"`
}

// UsageUpdate reports how much of the context window is in use, and what the
// session has cost.
type UsageUpdate struct {
	Used            Patch[int64]           `json:"used,omitzero"`
	Size            Patch[int64]           `json:"size,omitzero"`
	Cost            Patch[Cost]            `json:"cost,omitzero"`
	CumulativeUsage Patch[CumulativeUsage] `json:"cumulativeUsage,omitzero"`
	Meta            Patch[Meta]            `json:"_meta,omitzero"`
}

type NoticeSeverity string

const (
	NoticeSeverityInfo    NoticeSeverity = "info"
	NoticeSeverityWarning NoticeSeverity = "warning"
	NoticeSeverityError   NoticeSeverity = "error"
)

// Notice tells the user something that is not part of the conversation.
type Notice struct {
	Severity    NoticeSeverity `json:"severity"`
	Title       string         `json:"title"`
	Description *string        `json:"description,omitempty"`
	Meta        Meta           `json:"_meta,omitempty"`
}

// ReplayComplete ends the replay a client asked for when resuming.
type ReplayComplete struct {
	Meta Meta `json:"_meta,omitempty"`
}

const sessionUpdateKey = "sessionUpdate"

func (u SessionUpdate) MarshalJSON() ([]byte, error) {
	switch {
	case u.UserMessageChunk != nil:
		return tagged(sessionUpdateKey, "user_message_chunk", u.UserMessageChunk)
	case u.AgentMessageChunk != nil:
		return tagged(sessionUpdateKey, "agent_message_chunk", u.AgentMessageChunk)
	case u.AgentThoughtChunk != nil:
		return tagged(sessionUpdateKey, "agent_thought_chunk", u.AgentThoughtChunk)
	case u.UserMessage != nil:
		return tagged(sessionUpdateKey, "user_message", u.UserMessage)
	case u.AgentMessage != nil:
		return tagged(sessionUpdateKey, "agent_message", u.AgentMessage)
	case u.AgentThought != nil:
		return tagged(sessionUpdateKey, "agent_thought", u.AgentThought)
	case u.StateUpdate != nil:
		return tagged(sessionUpdateKey, "state_update", u.StateUpdate)
	case u.ToolCall != nil:
		return tagged(sessionUpdateKey, "tool_call_update", u.ToolCall.Update())
	case u.ToolCallUpdate != nil:
		return tagged(sessionUpdateKey, "tool_call_update", u.ToolCallUpdate)
	case u.ToolCallContentChunk != nil:
		return tagged(sessionUpdateKey, "tool_call_content_chunk", u.ToolCallContentChunk)
	case u.PlanUpdate != nil:
		return tagged(sessionUpdateKey, "plan_update", u.PlanUpdate)
	case u.PlanRemoved != nil:
		return tagged(sessionUpdateKey, "plan_removed", u.PlanRemoved)
	case u.AvailableCommandsUpdate != nil:
		return tagged(sessionUpdateKey, "available_commands_update", u.AvailableCommandsUpdate)
	case u.ConfigOptionUpdate != nil:
		return tagged(sessionUpdateKey, "config_option_update", u.ConfigOptionUpdate)
	case u.SessionInfoUpdate != nil:
		return tagged(sessionUpdateKey, "session_info_update", u.SessionInfoUpdate)
	case u.UsageUpdate != nil:
		return tagged(sessionUpdateKey, "usage_update", u.UsageUpdate)
	case u.CursorUpdate != nil:
		return tagged(sessionUpdateKey, "cursor_update", u.CursorUpdate)
	case u.TokenUsage != nil:
		return tagged(sessionUpdateKey, "token_usage", u.TokenUsage)
	case u.Notice != nil:
		return tagged(sessionUpdateKey, "notice", u.Notice)
	case u.ReplayComplete != nil:
		return tagged(sessionUpdateKey, "replay_complete", u.ReplayComplete)
	case len(u.Other) > 0:
		return u.Other, nil
	}
	return nil, fmt.Errorf("acp: empty session update")
}

func (u *SessionUpdate) UnmarshalJSON(data []byte) error {
	tag, err := tagOf(data, sessionUpdateKey)
	if err != nil {
		return err
	}
	*u = SessionUpdate{}
	var target any
	switch tag {
	case "user_message_chunk":
		u.UserMessageChunk = &ContentChunk{}
		target = u.UserMessageChunk
	case "agent_message_chunk":
		u.AgentMessageChunk = &ContentChunk{}
		target = u.AgentMessageChunk
	case "agent_thought_chunk":
		u.AgentThoughtChunk = &ContentChunk{}
		target = u.AgentThoughtChunk
	case "user_message":
		u.UserMessage = &Message{}
		target = u.UserMessage
	case "agent_message":
		u.AgentMessage = &Message{}
		target = u.AgentMessage
	case "agent_thought":
		u.AgentThought = &Message{}
		target = u.AgentThought
	case "state_update":
		var state struct {
			StateUpdate
			LegacyUsage *Usage `json:"usage"`
		}
		if err := json.Unmarshal(data, &state); err != nil {
			return err
		}
		state.Usage = state.LegacyUsage
		u.StateUpdate = &state.StateUpdate
		return nil
	case "tool_call_update":
		u.ToolCallUpdate = &ToolCallUpdate{}
		target = u.ToolCallUpdate
	case "tool_call_content_chunk":
		u.ToolCallContentChunk = &ToolCallContentChunk{}
		target = u.ToolCallContentChunk
	case "plan_update":
		u.PlanUpdate = &PlanUpdate{}
		target = u.PlanUpdate
	case "plan_removed":
		u.PlanRemoved = &PlanRemoved{}
		target = u.PlanRemoved
	case "available_commands_update":
		type plain AvailableCommandsUpdate
		var v plain
		if err := json.Unmarshal(data, &v); err != nil {
			return err
		}
		u.AvailableCommandsUpdate = (*AvailableCommandsUpdate)(&v)
		return nil
	case "config_option_update":
		type plain ConfigOptionUpdate
		var v plain
		if err := json.Unmarshal(data, &v); err != nil {
			return err
		}
		u.ConfigOptionUpdate = (*ConfigOptionUpdate)(&v)
		return nil
	case "session_info_update":
		u.SessionInfoUpdate = &SessionInfoUpdate{}
		target = u.SessionInfoUpdate
	case "usage_update":
		u.UsageUpdate = &UsageUpdate{}
		target = u.UsageUpdate
	case "cursor_update":
		u.CursorUpdate = &CursorUpdate{}
		target = u.CursorUpdate
	case "token_usage":
		u.TokenUsage = &TokenUsage{}
		target = u.TokenUsage
	case "notice":
		u.Notice = &Notice{}
		target = u.Notice
	case "replay_complete":
		u.ReplayComplete = &ReplayComplete{}
		target = u.ReplayComplete
	default:
		u.Other = append(json.RawMessage(nil), data...)
		return nil
	}
	return json.Unmarshal(data, target)
}

// Kind returns the update's sessionUpdate discriminator.
func (u SessionUpdate) Kind() string {
	switch {
	case u.UserMessageChunk != nil:
		return "user_message_chunk"
	case u.AgentMessageChunk != nil:
		return "agent_message_chunk"
	case u.AgentThoughtChunk != nil:
		return "agent_thought_chunk"
	case u.UserMessage != nil:
		return "user_message"
	case u.AgentMessage != nil:
		return "agent_message"
	case u.AgentThought != nil:
		return "agent_thought"
	case u.StateUpdate != nil:
		return "state_update"
	case u.ToolCall != nil, u.ToolCallUpdate != nil:
		return "tool_call_update"
	case u.ToolCallContentChunk != nil:
		return "tool_call_content_chunk"
	case u.PlanUpdate != nil:
		return "plan_update"
	case u.PlanRemoved != nil:
		return "plan_removed"
	case u.AvailableCommandsUpdate != nil:
		return "available_commands_update"
	case u.ConfigOptionUpdate != nil:
		return "config_option_update"
	case u.SessionInfoUpdate != nil:
		return "session_info_update"
	case u.UsageUpdate != nil:
		return "usage_update"
	case u.CursorUpdate != nil:
		return "cursor_update"
	case u.TokenUsage != nil:
		return "token_usage"
	case u.Notice != nil:
		return "notice"
	case u.ReplayComplete != nil:
		return "replay_complete"
	}
	tag, _ := tagOf(u.Other, sessionUpdateKey)
	return tag
}
