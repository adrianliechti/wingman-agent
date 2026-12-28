package acp

import "encoding/json"

// UpdateNotice reports operational information without adding a chat message.
func UpdateNotice(severity NoticeSeverity, title, description string) SessionUpdate {
	notice := &Notice{Severity: severity, Title: title}
	if description != "" {
		notice.Description = &description
	}
	return SessionUpdate{Notice: notice}
}

func TextBlock(text string) ContentBlock {
	return ContentBlock{Text: &ContentBlockText{Text: text}}
}

func ImageBlock(data, mimeType string) ContentBlock {
	return ContentBlock{Image: &ContentBlockImage{Data: data, MimeType: mimeType}}
}

func AudioBlock(data, mimeType string) ContentBlock {
	return ContentBlock{Audio: &ContentBlockAudio{Data: data, MimeType: mimeType}}
}

func ResourceLinkBlock(name, uri string) ContentBlock {
	return ContentBlock{ResourceLink: &ContentBlockResourceLink{Name: name, Uri: uri}}
}

func ResourceBlock(resource EmbeddedResourceResource) ContentBlock {
	return ContentBlock{Resource: &ContentBlockResource{Resource: resource}}
}

// ToolContent wraps a content block as tool call content.
func ToolContent(block ContentBlock) ToolCallContent {
	return ToolCallContent{Content: &ToolCallContentContent{Content: block}}
}

// ToolDiffContent describes a change to a text file by its new text and,
// for a file that existed, its old text. The connection writes it as a diff
// with a patch.
func ToolDiffContent(path, newText string, oldText ...string) ToolCallContent {
	replacement := &FileReplacement{Path: path, NewText: newText}
	if len(oldText) > 0 {
		replacement.OldText = &oldText[0]
	}
	return ToolCallContent{Replacement: replacement}
}

// The message helpers leave the message ID empty: the agent's connection
// continues the current message of that kind, or starts one.

func UpdateUserMessage(content ContentBlock) SessionUpdate {
	return SessionUpdate{UserMessageChunk: &ContentChunk{Content: content}}
}

func UpdateUserMessageText(text string) SessionUpdate {
	return UpdateUserMessage(TextBlock(text))
}

func UpdateAgentMessage(content ContentBlock) SessionUpdate {
	return SessionUpdate{AgentMessageChunk: &ContentChunk{Content: content}}
}

func UpdateAgentMessageText(text string) SessionUpdate {
	return UpdateAgentMessage(TextBlock(text))
}

func UpdateAgentThought(content ContentBlock) SessionUpdate {
	return SessionUpdate{AgentThoughtChunk: &ContentChunk{Content: content}}
}

func UpdateAgentThoughtText(text string) SessionUpdate {
	return UpdateAgentThought(TextBlock(text))
}

// UpdatePlan replaces the entries of the session's plan.
func UpdatePlan(entries ...PlanEntry) SessionUpdate {
	return SessionUpdate{PlanUpdate: &PlanUpdate{Plan: PlanUpdateContent{Items: &PlanItems{PlanId: DefaultPlanId, Entries: entries}}}}
}

type ToolCallStartOpt func(*ToolCall)

// StartToolCall reports a new tool call in full.
func StartToolCall(id ToolCallId, title string, opts ...ToolCallStartOpt) SessionUpdate {
	call := &ToolCall{ToolCallId: id, Title: title}
	for _, opt := range opts {
		opt(call)
	}
	return SessionUpdate{ToolCall: call}
}

func WithStartKind(kind ToolKind) ToolCallStartOpt {
	return func(c *ToolCall) { c.Kind = kind }
}

func WithStartName(name string) ToolCallStartOpt {
	return func(c *ToolCall) { c.Name = &name }
}

func WithStartStatus(status ToolCallStatus) ToolCallStartOpt {
	return func(c *ToolCall) { c.Status = status }
}

func WithStartContent(content []ToolCallContent) ToolCallStartOpt {
	return func(c *ToolCall) { c.Content = content }
}

func WithStartLocations(locations []ToolCallLocation) ToolCallStartOpt {
	return func(c *ToolCall) { c.Locations = locations }
}

func WithStartRawInput(v any) ToolCallStartOpt {
	return func(c *ToolCall) {
		if v != nil {
			c.RawInput = rawJSON(v)
		}
	}
}

func WithStartRawOutput(v any) ToolCallStartOpt {
	return func(c *ToolCall) {
		if v != nil {
			c.RawOutput = rawJSON(v)
		}
	}
}

type ToolCallUpdateOpt func(*ToolCallUpdate)

// UpdateToolCall changes the fields of a tool call that the options name. An
// option given nil names nothing, so the field keeps its value; an empty,
// non-nil list clears it.
func UpdateToolCall(id ToolCallId, opts ...ToolCallUpdateOpt) SessionUpdate {
	call := &ToolCallUpdate{ToolCallId: id}
	for _, opt := range opts {
		opt(call)
	}
	return SessionUpdate{ToolCallUpdate: call}
}

func WithUpdateTitle(title string) ToolCallUpdateOpt {
	return func(c *ToolCallUpdate) { c.Title = PatchSet(title) }
}

func WithUpdateName(name string) ToolCallUpdateOpt {
	return func(c *ToolCallUpdate) { c.Name = PatchSet(name) }
}

func WithUpdateKind(kind ToolKind) ToolCallUpdateOpt {
	return func(c *ToolCallUpdate) { c.Kind = PatchSet(kind) }
}

func WithUpdateStatus(status ToolCallStatus) ToolCallUpdateOpt {
	return func(c *ToolCallUpdate) { c.Status = PatchSet(status) }
}

func WithUpdateContent(content []ToolCallContent) ToolCallUpdateOpt {
	return func(c *ToolCallUpdate) {
		if content != nil {
			c.Content = PatchSet(content)
		}
	}
}

func WithUpdateLocations(locations []ToolCallLocation) ToolCallUpdateOpt {
	return func(c *ToolCallUpdate) {
		if locations != nil {
			c.Locations = PatchSet(locations)
		}
	}
}

func WithUpdateRawInput(v any) ToolCallUpdateOpt {
	return func(c *ToolCallUpdate) {
		if v != nil {
			c.RawInput = PatchSet(rawJSON(v))
		}
	}
}

func WithUpdateRawOutput(v any) ToolCallUpdateOpt {
	return func(c *ToolCallUpdate) {
		if v != nil {
			c.RawOutput = PatchSet(rawJSON(v))
		}
	}
}

// rawJSON encodes v, keeping JSON that is already encoded. A value that
// cannot be encoded becomes null.
func rawJSON(v any) json.RawMessage {
	switch value := v.(type) {
	case json.RawMessage:
		return value
	case []byte:
		return value
	}
	data, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage("null")
	}
	return data
}

func NewRequestPermissionOutcomeCancelled() RequestPermissionOutcome {
	return RequestPermissionOutcome{Cancelled: &RequestPermissionOutcomeCancelled{}}
}

func NewRequestPermissionOutcomeSelected(optionID PermissionOptionId) RequestPermissionOutcome {
	return RequestPermissionOutcome{Selected: &RequestPermissionOutcomeSelected{OptionId: optionID}}
}

// ToolCallSubject makes a tool call the subject of a permission request.
func ToolCallSubject(call ToolCallUpdate) *RequestPermissionSubject {
	return &RequestPermissionSubject{ToolCall: &ToolCallPermissionSubject{ToolCall: call}}
}
