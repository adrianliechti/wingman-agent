package acp

import (
	"encoding/json"
	"fmt"
)

// The types in this package mirror the ACP v2 schema and encode to its wire
// form. An optional field is a pointer or a slice that is left out when
// empty. A tagged union is a struct with one pointer per variant: set exactly
// one. A variant this package does not know is kept in Other, so it can be
// passed on unchanged.

// ProtocolVersion is an ACP major version.
type ProtocolVersion int

// ProtocolVersionNumber is the protocol version this package speaks.
const ProtocolVersionNumber ProtocolVersion = 2

type (
	SessionId            string
	MessageId            string
	ToolCallId           string
	TerminalId           string
	PlanId               string
	PermissionOptionId   string
	SessionConfigId      string
	SessionConfigValueId string
	SessionConfigGroupId string
	AuthMethodId         string
	ElicitationId        string
)

// Meta is the content of a _meta field. Keys an extension adds are
// namespaced, such as "com.example/requestId".
type Meta = map[string]any

// MetaNamespace prefixes the _meta keys of Wingman's own extensions. Keys
// without a prefix are reserved for the protocol and do not reach the peer.
const MetaNamespace = "wingman"

// MetaKey names a _meta field of Wingman's own extensions.
func MetaKey(name string) string { return MetaNamespace + "/" + name }

type Role string

const (
	RoleAssistant Role = "assistant"
	RoleUser      Role = "user"
)

type Annotations struct {
	Audience     []Role   `json:"audience,omitempty"`
	LastModified *string  `json:"lastModified,omitempty"`
	Priority     *float64 `json:"priority,omitempty"`
	Meta         Meta     `json:"_meta,omitempty"`
}

// ContentBlock is one piece of a message, a prompt or a tool result.
type ContentBlock struct {
	Text         *ContentBlockText
	Image        *ContentBlockImage
	Audio        *ContentBlockAudio
	ResourceLink *ContentBlockResourceLink
	Resource     *ContentBlockResource
	Other        json.RawMessage
}

type ContentBlockText struct {
	Text        string       `json:"text"`
	Annotations *Annotations `json:"annotations,omitempty"`
	Meta        Meta         `json:"_meta,omitempty"`
}

type ContentBlockImage struct {
	Data        string       `json:"data"`
	MimeType    string       `json:"mimeType"`
	Uri         *string      `json:"uri,omitempty"`
	Annotations *Annotations `json:"annotations,omitempty"`
	Meta        Meta         `json:"_meta,omitempty"`
}

type ContentBlockAudio struct {
	Data        string       `json:"data"`
	MimeType    string       `json:"mimeType"`
	Annotations *Annotations `json:"annotations,omitempty"`
	Meta        Meta         `json:"_meta,omitempty"`
}

type Icon struct {
	Src      string   `json:"src"`
	MimeType *string  `json:"mimeType,omitempty"`
	Sizes    []string `json:"sizes,omitempty"`
	Theme    *string  `json:"theme,omitempty"`
	Meta     Meta     `json:"_meta,omitempty"`
}

type ContentBlockResourceLink struct {
	Name        string       `json:"name"`
	Uri         string       `json:"uri"`
	Title       *string      `json:"title,omitempty"`
	Description *string      `json:"description,omitempty"`
	Icons       []Icon       `json:"icons,omitempty"`
	MimeType    *string      `json:"mimeType,omitempty"`
	Size        *int64       `json:"size,omitempty"`
	Annotations *Annotations `json:"annotations,omitempty"`
	Meta        Meta         `json:"_meta,omitempty"`
}

type ContentBlockResource struct {
	Resource    EmbeddedResourceResource `json:"resource"`
	Annotations *Annotations             `json:"annotations,omitempty"`
	Meta        Meta                     `json:"_meta,omitempty"`
}

// EmbeddedResourceResource is the text or the binary content of a resource.
type EmbeddedResourceResource struct {
	TextResourceContents *TextResourceContents
	BlobResourceContents *BlobResourceContents
}

type TextResourceContents struct {
	Text     string  `json:"text"`
	Uri      string  `json:"uri"`
	MimeType *string `json:"mimeType,omitempty"`
	Meta     Meta    `json:"_meta,omitempty"`
}

type BlobResourceContents struct {
	Blob     string  `json:"blob"`
	Uri      string  `json:"uri"`
	MimeType *string `json:"mimeType,omitempty"`
	Meta     Meta    `json:"_meta,omitempty"`
}

func (b ContentBlock) MarshalJSON() ([]byte, error) {
	switch {
	case b.Text != nil:
		return tagged("type", "text", b.Text)
	case b.Image != nil:
		return tagged("type", "image", b.Image)
	case b.Audio != nil:
		return tagged("type", "audio", b.Audio)
	case b.ResourceLink != nil:
		return tagged("type", "resource_link", b.ResourceLink)
	case b.Resource != nil:
		return tagged("type", "resource", b.Resource)
	case len(b.Other) > 0:
		return b.Other, nil
	}
	return nil, fmt.Errorf("acp: empty content block")
}

// Go decodes null into a scalar as its zero value. Check required fields
// separately so false, an empty string, and an absent value stay distinct.
func requireFields(data []byte, keys ...string) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	for _, key := range keys {
		if !present(fields[key]) {
			return fmt.Errorf("acp: %s is required", key)
		}
	}
	return nil
}

func unmarshalRequired(data []byte, target any, keys ...string) error {
	if err := requireFields(data, keys...); err != nil {
		return err
	}
	return json.Unmarshal(data, target)
}

func (b *ContentBlock) UnmarshalJSON(data []byte) error {
	tag, err := tagOf(data, "type")
	if err != nil {
		return err
	}
	*b = ContentBlock{}
	switch tag {
	case "text":
		b.Text = &ContentBlockText{}
		return unmarshalRequired(data, b.Text, "text")
	case "image":
		b.Image = &ContentBlockImage{}
		return unmarshalRequired(data, b.Image, "data", "mimeType")
	case "audio":
		b.Audio = &ContentBlockAudio{}
		return unmarshalRequired(data, b.Audio, "data", "mimeType")
	case "resource_link":
		b.ResourceLink = &ContentBlockResourceLink{}
		return unmarshalRequired(data, b.ResourceLink, "name", "uri")
	case "resource":
		b.Resource = &ContentBlockResource{}
		return unmarshalRequired(data, b.Resource, "resource")
	}
	b.Other = append(json.RawMessage(nil), data...)
	return nil
}

func (r EmbeddedResourceResource) MarshalJSON() ([]byte, error) {
	switch {
	case r.TextResourceContents != nil:
		return json.Marshal(r.TextResourceContents)
	case r.BlobResourceContents != nil:
		return json.Marshal(r.BlobResourceContents)
	}
	return nil, fmt.Errorf("acp: empty embedded resource")
}

func (r *EmbeddedResourceResource) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	*r = EmbeddedResourceResource{}
	if (present(fields["text"]) || present(fields["blob"])) && !present(fields["uri"]) {
		return fmt.Errorf("acp: embedded resource requires a URI")
	}
	if present(fields["text"]) {
		r.TextResourceContents = &TextResourceContents{}
		return json.Unmarshal(data, r.TextResourceContents)
	}
	if present(fields["blob"]) {
		r.BlobResourceContents = &BlobResourceContents{}
		return json.Unmarshal(data, r.BlobResourceContents)
	}
	return fmt.Errorf("acp: embedded resource has neither text nor blob")
}

type ToolKind string

const (
	ToolKindRead       ToolKind = "read"
	ToolKindEdit       ToolKind = "edit"
	ToolKindDelete     ToolKind = "delete"
	ToolKindMove       ToolKind = "move"
	ToolKindSearch     ToolKind = "search"
	ToolKindExecute    ToolKind = "execute"
	ToolKindThink      ToolKind = "think"
	ToolKindFetch      ToolKind = "fetch"
	ToolKindSwitchMode ToolKind = "switch_mode"
	ToolKindOther      ToolKind = "other"
)

type ToolCallStatus string

const (
	ToolCallStatusPending    ToolCallStatus = "pending"
	ToolCallStatusInProgress ToolCallStatus = "in_progress"
	ToolCallStatusPaused     ToolCallStatus = "paused"
	ToolCallStatusCompleted  ToolCallStatus = "completed"
	ToolCallStatusFailed     ToolCallStatus = "failed"
	ToolCallStatusCancelled  ToolCallStatus = "cancelled"
)

// ToolCallContent is one item of what a tool call produced.
type ToolCallContent struct {
	Content *ToolCallContentContent
	Diff    *ToolCallContentDiff
	// Replacement is a change given as a file's old and new text. It is
	// written as a diff with a patch and never read from the wire.
	Replacement *FileReplacement
	Terminal    *ToolCallContentTerminal
	Session     *ToolCallContentSession
	Other       json.RawMessage
}

type ToolCallContentContent struct {
	Content ContentBlock `json:"content"`
	Meta    Meta         `json:"_meta,omitempty"`
}

// ToolCallContentDiff describes file changes: which paths changed and how,
// and optionally a patch that shows the change itself.
type ToolCallContentDiff struct {
	Changes []DiffChange `json:"changes"`
	Patch   *DiffPatch   `json:"patch,omitempty"`
	Meta    Meta         `json:"_meta,omitempty"`
}

type DiffOperation string

const (
	DiffOperationAdd    DiffOperation = "add"
	DiffOperationDelete DiffOperation = "delete"
	DiffOperationModify DiffOperation = "modify"
	DiffOperationMove   DiffOperation = "move"
	DiffOperationCopy   DiffOperation = "copy"
)

type DiffFileType string

const (
	DiffFileTypeText      DiffFileType = "text"
	DiffFileTypeBinary    DiffFileType = "binary"
	DiffFileTypeDirectory DiffFileType = "directory"
	DiffFileTypeSymlink   DiffFileType = "symlink"
)

// DiffChange is the change to one path. Paths are absolute. OldPath is set
// for a move or a copy.
type DiffChange struct {
	Operation DiffOperation `json:"operation"`
	Path      string        `json:"path"`
	OldPath   *string       `json:"oldPath,omitempty"`
	FileType  *DiffFileType `json:"fileType,omitempty"`
	MimeType  *string       `json:"mimeType,omitempty"`
	Meta      Meta          `json:"_meta,omitempty"`
}

type DiffPatchFormat string

const DiffPatchFormatGitPatch DiffPatchFormat = "git_patch"

type DiffPatch struct {
	Format DiffPatchFormat `json:"format"`
	Text   string          `json:"text"`
	Meta   Meta            `json:"_meta,omitempty"`
}

type ToolCallContentTerminal struct {
	TerminalId TerminalId `json:"terminalId"`
	Meta       Meta       `json:"_meta,omitempty"`
}

type ToolCallContentSession struct {
	SessionId SessionId `json:"sessionId"`
	Meta      Meta      `json:"_meta,omitempty"`
}

func (d ToolCallContentDiff) MarshalJSON() ([]byte, error) {
	type plain ToolCallContentDiff
	p := plain(d)
	p.Changes = nonNil(p.Changes)
	return json.Marshal(p)
}

func (c ToolCallContent) MarshalJSON() ([]byte, error) {
	switch {
	case c.Content != nil:
		return tagged("type", "content", c.Content)
	case c.Diff != nil:
		return tagged("type", "diff", c.Diff)
	case c.Replacement != nil:
		return tagged("type", "diff", c.Replacement.Diff())
	case c.Terminal != nil:
		return tagged("type", "terminal", c.Terminal)
	case c.Session != nil:
		return tagged("type", "session", c.Session)
	case len(c.Other) > 0:
		return c.Other, nil
	}
	return nil, fmt.Errorf("acp: empty tool call content")
}

func (c *ToolCallContent) UnmarshalJSON(data []byte) error {
	tag, err := tagOf(data, "type")
	if err != nil {
		return err
	}
	*c = ToolCallContent{}
	switch tag {
	case "content":
		c.Content = &ToolCallContentContent{}
		return json.Unmarshal(data, c.Content)
	case "diff":
		c.Diff = &ToolCallContentDiff{}
		return json.Unmarshal(data, c.Diff)
	case "terminal":
		c.Terminal = &ToolCallContentTerminal{}
		return json.Unmarshal(data, c.Terminal)
	case "session":
		c.Session = &ToolCallContentSession{}
		return json.Unmarshal(data, c.Session)
	}
	c.Other = append(json.RawMessage(nil), data...)
	return nil
}

// ToolCallLocation is a file a tool call touches. Path is absolute.
type ToolCallLocation struct {
	Path string `json:"path"`
	Line *int64 `json:"line,omitempty"`
	Meta Meta   `json:"_meta,omitempty"`
}

type ToolCallCapabilities struct {
	Cancel *struct{} `json:"cancel,omitempty"`
	Meta   Meta      `json:"_meta,omitempty"`
}

// ToolCallUpdate creates the tool call with ToolCallId or changes it. A field
// that is left out keeps what the client has, a null field clears it, and a
// value replaces it.
type ToolCallUpdate struct {
	ToolCallId   ToolCallId                  `json:"toolCallId"`
	Name         Patch[string]               `json:"name,omitzero"`
	Title        Patch[string]               `json:"title,omitzero"`
	Kind         Patch[ToolKind]             `json:"kind,omitzero"`
	Status       Patch[ToolCallStatus]       `json:"status,omitzero"`
	Content      Patch[[]ToolCallContent]    `json:"content,omitzero"`
	Locations    Patch[[]ToolCallLocation]   `json:"locations,omitzero"`
	RawInput     Patch[json.RawMessage]      `json:"rawInput,omitzero"`
	RawOutput    Patch[json.RawMessage]      `json:"rawOutput,omitzero"`
	Capabilities Patch[ToolCallCapabilities] `json:"capabilities,omitzero"`
	Meta         Patch[Meta]                 `json:"_meta,omitzero"`
}

// ToolCall is the whole state of a tool call. On the wire it is a
// tool_call_update that sets every field, so it replaces what the client knew
// under the same ID. A peer always reads a ToolCallUpdate.
type ToolCall struct {
	ToolCallId ToolCallId
	Name       *string
	Title      string
	Kind       ToolKind
	Status     ToolCallStatus
	Content    []ToolCallContent
	Locations  []ToolCallLocation
	RawInput   json.RawMessage
	RawOutput  json.RawMessage
	Meta       Meta
}

// Update returns the update that sets the tool call to exactly t: a field
// that t leaves empty is cleared.
func (t ToolCall) Update() ToolCallUpdate {
	u := t.patch()
	u.fillNull()
	return u
}

// patch returns the update that sets the fields t fills in.
func (t ToolCall) patch() ToolCallUpdate {
	u := ToolCallUpdate{ToolCallId: t.ToolCallId, Name: PatchFromPtr(t.Name), Title: PatchSet(t.Title)}
	if t.Kind != "" {
		u.Kind = PatchSet(t.Kind)
	}
	if t.Status != "" {
		u.Status = PatchSet(t.Status)
	}
	if len(t.Content) > 0 {
		u.Content = PatchSet(t.Content)
	}
	if len(t.Locations) > 0 {
		u.Locations = PatchSet(t.Locations)
	}
	if len(t.RawInput) > 0 {
		u.RawInput = PatchSet(t.RawInput)
	}
	if len(t.RawOutput) > 0 {
		u.RawOutput = PatchSet(t.RawOutput)
	}
	if len(t.Meta) > 0 {
		u.Meta = PatchSet(t.Meta)
	}
	return u
}

// fillNull clears every field the update does not set.
func (u *ToolCallUpdate) fillNull() {
	if u.Name.IsUnset() {
		u.Name = PatchNull[string]()
	}
	if u.Title.IsUnset() {
		u.Title = PatchNull[string]()
	}
	if u.Kind.IsUnset() {
		u.Kind = PatchNull[ToolKind]()
	}
	if u.Status.IsUnset() {
		u.Status = PatchNull[ToolCallStatus]()
	}
	if u.Content.IsUnset() {
		u.Content = PatchNull[[]ToolCallContent]()
	}
	if u.Locations.IsUnset() {
		u.Locations = PatchNull[[]ToolCallLocation]()
	}
	if u.RawInput.IsUnset() {
		u.RawInput = PatchNull[json.RawMessage]()
	}
	if u.RawOutput.IsUnset() {
		u.RawOutput = PatchNull[json.RawMessage]()
	}
	if u.Meta.IsUnset() {
		u.Meta = PatchNull[Meta]()
	}
}

type PlanEntryPriority string

const (
	PlanEntryPriorityHigh   PlanEntryPriority = "high"
	PlanEntryPriorityMedium PlanEntryPriority = "medium"
	PlanEntryPriorityLow    PlanEntryPriority = "low"
)

type PlanEntryStatus string

const (
	PlanEntryStatusPending    PlanEntryStatus = "pending"
	PlanEntryStatusInProgress PlanEntryStatus = "in_progress"
	PlanEntryStatusCompleted  PlanEntryStatus = "completed"
	PlanEntryStatusCancelled  PlanEntryStatus = "cancelled"
)

type PlanEntry struct {
	Content  string            `json:"content"`
	Priority PlanEntryPriority `json:"priority"`
	Status   PlanEntryStatus   `json:"status"`
	Meta     Meta              `json:"_meta,omitempty"`
}

// tagged encodes v, a struct or a pointer to one, as an object that starts
// with the discriminator key.
func tagged(key, tag string, v any) ([]byte, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	if len(data) < 2 || data[0] != '{' {
		return nil, fmt.Errorf("acp: %s %q does not encode to an object", key, tag)
	}
	k, _ := json.Marshal(key)
	t, _ := json.Marshal(tag)
	out := make([]byte, 0, len(data)+len(k)+len(t)+2)
	out = append(out, '{')
	out = append(out, k...)
	out = append(out, ':')
	out = append(out, t...)
	if len(data) > 2 {
		out = append(out, ',')
	}
	return append(out, data[1:]...), nil
}

// tagOf reads the discriminator of an object, or "" when it has none.
func tagOf(data []byte, key string) (string, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return "", err
	}
	raw, ok := fields[key]
	if !ok {
		return "", nil
	}
	var tag string
	if err := json.Unmarshal(raw, &tag); err != nil {
		return "", fmt.Errorf("acp: %s is not a string", key)
	}
	return tag, nil
}

// nonNil keeps a required array from encoding as null.
func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
