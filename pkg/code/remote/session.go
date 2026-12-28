package remote

import (
	"encoding/json"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/microsoft/agent-host-protocol/clients/go/ahp"
	types "github.com/microsoft/agent-host-protocol/clients/go/ahptypes"
)

// session mirrors a session and its default chat. Agent.mu guards it.
type session struct {
	id, resource string
	unused       bool // made by this side, and nobody said anything yet
	gone         error

	state types.SessionState
	chat  types.ChatState
	news  chan struct{} // closed and replaced with each change

	// The host sends a changed chat again as a cut and what follows it. Until
	// all of that is here, the chat shows what it did before.
	resending bool

	past     []harness.Message // of the turns that ended
	now      []harness.Message // of the running one
	revision uint64            // changes when messages do, but not when some are added

	// streaming is the turn a Send of this side shows. Its messages join the
	// history once they were streamed, so nothing is shown twice.
	streaming string
	streamed  int
	steered   []string // inputs of this side for a running turn

	prompts map[string]*prompt

	commands        []code.Command
	commandsAt      time.Time
	commandsPending bool
}

func newSession(id, resource string) *session {
	return &session{id: id, resource: resource, news: make(chan struct{}), prompts: map[string]*prompt{}}
}

func (s *session) publish() {
	close(s.news)
	s.news = make(chan struct{})
}

// noteUse is for good, since a chat that is sent again is empty for a moment.
func (s *session) noteUse() {
	if len(s.chat.Turns) > 0 || s.chat.ActiveTurn != nil || len(s.chat.QueuedMessages) > 0 || len(s.state.Chats) > 1 {
		s.unused = false
	}
}

// apply reports whether more changed than what a running answer says.
func (s *session) apply(action types.StateAction) bool {
	ahp.ApplyActionToChat(&s.chat, action)
	s.noteUse()
	if s.resending {
		return false
	}
	defer s.publish()
	switch action.Value.(type) {
	case *types.ChatDeltaAction, *types.ChatReasoningAction, *types.ChatToolCallDeltaAction, *types.ChatUsageAction:
		return false
	case *types.ChatTurnCompleteAction, *types.ChatTurnCancelledAction, *types.ChatErrorAction, *types.ChatTurnsLoadedAction:
		s.rebuild(true)
	default:
		s.rebuild(false)
	}
	return true
}

// rebuild brings the messages up to date; ended also renews those of ended turns.
func (s *session) rebuild(ended bool) {
	before := s.history()
	if ended {
		s.past = nil
		for _, turn := range s.chat.Turns {
			s.past = append(s.past, s.messages(turn.Id, turn.Message, turn.ResponseParts, len(turn.ResponseParts))...)
		}
	}
	s.now = nil
	if turn := s.chat.ActiveTurn; turn != nil {
		s.now = s.messages(turn.Id, turn.Message, turn.ResponseParts, settled(turn.ResponseParts))
	}
	after := s.history()
	if len(after) < len(before) || len(before) > 0 && !reflect.DeepEqual(after[:len(before)], before) {
		s.revision++
	}
}

func (s *session) history() []harness.Message { return slices.Concat(s.past, s.now) }

// settled counts the leading parts that no longer change.
func settled(parts []types.ResponsePart) int {
	for i, part := range parts {
		switch p := part.Value.(type) {
		case *types.MarkdownResponsePart, *types.ReasoningResponsePart:
			if i == len(parts)-1 {
				return i
			}
		case *types.ToolCallResponsePart:
			if approval(p) {
				continue
			}
			switch p.ToolCall.Value.(type) {
			case *types.ToolCallCompletedState, *types.ToolCallCancelledState:
			default:
				return i
			}
		}
	}
	return len(parts)
}

func (s *session) messages(turn string, message types.Message, parts []types.ResponsePart, count int) []harness.Message {
	if turn == s.streaming {
		count = min(count, s.streamed)
	}
	var result []harness.Message
	if content := userContent(message.Text, message.Attachments); len(content) > 0 && message.Origin.Kind == types.MessageKindUser {
		result = append(result, harness.Message{Role: harness.RoleUser, InputID: turn, Content: content})
	}
	for _, part := range parts[:min(count, len(parts))] {
		result = append(result, partMessages(part)...)
	}
	return result
}

func userContent(text string, attachments []types.MessageAttachment) []harness.Content {
	var content []harness.Content
	if text != "" {
		content = append(content, harness.Content{Text: text})
	}
	for _, attachment := range attachments {
		if a, ok := attachment.Value.(*types.MessageEmbeddedResourceAttachment); ok && strings.HasPrefix(a.ContentType, "image/") {
			content = append(content, harness.Content{File: &harness.File{Name: a.Label, Data: "data:" + a.ContentType + ";base64," + a.Data}})
		}
	}
	return content
}

// The host writes an answer's images into its Markdown.
var embeddedImage = regexp.MustCompile(`!\[Image\]\(data:image/[^)]*\)`)

func partMessages(part types.ResponsePart) []harness.Message {
	assistant := func(content harness.Content) harness.Message {
		return harness.Message{Role: harness.RoleAssistant, Content: []harness.Content{content}}
	}
	switch p := part.Value.(type) {
	case *types.MarkdownResponsePart:
		return []harness.Message{assistant(harness.Content{Text: markdownText(p), TextID: p.Id})}
	case *types.ReasoningResponsePart:
		return []harness.Message{assistant(harness.Content{Reasoning: &harness.Reasoning{ID: p.Id, Summary: p.Content}})}
	case *types.SystemNotificationResponsePart:
		if steering, ok := steeringOf(p); ok {
			return []harness.Message{{Role: harness.RoleUser, Content: userContent(p.Content.AsText(), steering)}}
		}
	case *types.ToolCallResponsePart:
		if approval(p) {
			return nil
		}
		call, result := toolState(p.ToolCall)
		if call == nil {
			return nil
		}
		messages := []harness.Message{assistant(harness.Content{ToolCall: call})}
		if result != nil {
			messages = append(messages, assistant(harness.Content{ToolResult: result}))
		}
		return messages
	}
	return nil
}

func markdownText(p *types.MarkdownResponsePart) string {
	if !strings.Contains(p.Content, "![Image](data:") {
		return p.Content
	}
	return embeddedImage.ReplaceAllString(p.Content, "[image]")
}

// steeringOf recognizes an input that joined a running turn.
func steeringOf(p *types.SystemNotificationResponsePart) ([]types.MessageAttachment, bool) {
	var steering struct {
		Attachments []types.MessageAttachment `json:"attachments"`
	}
	data, ok := p.Meta["wingman.steering"]
	ok = ok && json.Unmarshal(data, &steering) == nil
	return steering.Attachments, ok
}

// An approval is a tool call of its own; it is asked, not shown.
func approval(p *types.ToolCallResponsePart) bool {
	return strings.HasPrefix(toolCallID(p.ToolCall), approvalPrefix)
}

const approvalPrefix = "approval:"

func toolCallID(call types.ToolCallState) string {
	switch c := call.Value.(type) {
	case *types.ToolCallStreamingState:
		return c.ToolCallId
	case *types.ToolCallRunningState:
		return c.ToolCallId
	case *types.ToolCallPendingConfirmationState:
		return c.ToolCallId
	case *types.ToolCallCompletedState:
		return c.ToolCallId
	case *types.ToolCallCancelledState:
		return c.ToolCallId
	}
	return ""
}

// toolState is a tool call and, once it has ended, its result.
func toolState(state types.ToolCallState) (*harness.ToolCall, *harness.ToolResult) {
	inline := func(input *types.ToolInput) string {
		if input == nil || input.Inline == nil {
			return ""
		}
		return *input.Inline
	}
	switch c := state.Value.(type) {
	case *types.ToolCallStreamingState:
		call := &harness.ToolCall{ID: c.ToolCallId, Name: c.ToolName, Kind: toolKind(c.Meta), Partial: true}
		if c.PartialInput != nil {
			call.Args = *c.PartialInput
		}
		return call, nil
	case *types.ToolCallRunningState:
		return &harness.ToolCall{ID: c.ToolCallId, Name: c.ToolName, Kind: toolKind(c.Meta), Args: inline(c.ToolInput)}, nil
	case *types.ToolCallPendingConfirmationState:
		return &harness.ToolCall{ID: c.ToolCallId, Name: c.ToolName, Kind: toolKind(c.Meta), Args: inline(c.ToolInput)}, nil
	case *types.ToolCallCompletedState:
		call := &harness.ToolCall{ID: c.ToolCallId, Name: c.ToolName, Kind: toolKind(c.Meta), Args: inline(c.ToolInput)}
		return call, &harness.ToolResult{ID: call.ID, Name: call.Name, Kind: call.Kind, Args: call.Args, Content: toolContent(c.Content), IsError: !c.Success}
	case *types.ToolCallCancelledState:
		call := &harness.ToolCall{ID: c.ToolCallId, Name: c.ToolName, Kind: toolKind(c.Meta), Args: inline(c.ToolInput)}
		reason := "cancelled"
		if c.ReasonMessage != nil {
			reason = c.ReasonMessage.AsText()
		}
		return call, &harness.ToolResult{ID: call.ID, Name: call.Name, Kind: call.Kind, Args: call.Args, Content: tool.Content{tool.TextBlock(reason)}, IsError: true}
	}
	return nil, nil
}

func toolKind(meta map[string]json.RawMessage) string {
	var kind string
	_ = json.Unmarshal(meta["toolKind"], &kind)
	if kind == "terminal" {
		return "execute"
	}
	return kind
}

func toolContent(content []types.ToolResultContent) tool.Content {
	var result tool.Content
	for _, item := range content {
		switch c := item.Value.(type) {
		case *types.ToolResultTextContent:
			result = append(result, tool.TextBlock(c.Text))
		case *types.ToolResultEmbeddedResourceContent:
			if strings.HasPrefix(c.ContentType, "image/") {
				// Only its type is shown, so the picture is not decoded with every change.
				result = append(result, tool.ContentBlock{Image: &tool.ImageContent{MIMEType: c.ContentType}})
			}
		}
	}
	return result
}

func (a *Agent) Messages(id string) []harness.Message { return read(a, id, (*session).history) }

func (a *Agent) HistorySnapshot(id string) code.HistorySnapshot {
	return read(a, id, func(s *session) code.HistorySnapshot {
		return code.HistorySnapshot{Messages: s.history(), Revision: s.revision}
	})
}

func (a *Agent) HistoryVersion(id string) code.HistoryVersion {
	return read(a, id, func(s *session) code.HistoryVersion {
		return code.HistoryVersion{Revision: s.revision, MessageCount: len(s.past) + len(s.now)}
	})
}

// changed tells the UI about a session and asks what the host waits for.
func (a *Agent) changed(s *session) {
	a.askPrompts(s)
	a.mu.Lock()
	update := a.onUpdate
	a.mu.Unlock()
	if update != nil {
		update(s.id)
	}
}
