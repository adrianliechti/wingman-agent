package harness

import "github.com/adrianliechti/wingman-agent/pkg/harness/tool"

type ModelInfo struct {
	ID string
}

type MessageRole string

const (
	RoleUser      MessageRole = "user"
	RoleAssistant MessageRole = "assistant"
	RoleSystem    MessageRole = "system"
)

type MessagePhase string

const (
	PhaseCommentary    MessagePhase = "commentary"
	PhasePartialAnswer MessagePhase = "partial_answer"
	PhaseFinalAnswer   MessagePhase = "final_answer"
)

type ContextSection struct {
	Title   string `json:"title"`
	Content string `json:"content"`
}

type Message struct {
	InputID string      `json:"input_id,omitempty"`
	Role    MessageRole `json:"role"`

	// Phase distinguishes assistant progress, partial answers, and final answers and
	// must survive persistence and replay in subsequent provider requests.
	Phase MessagePhase `json:"phase,omitempty"`

	Content []Content `json:"content"`
	Hidden  bool      `json:"hidden,omitempty"`

	// ContextSections records the complete effective session-context sections at
	// this snapshot or delta so later updates and compaction remain lossless.
	ContextSections []ContextSection `json:"context_sections,omitempty"`
}

type Content struct {
	Text string `json:"text,omitempty"`
	// SkillsExpanded keeps queued prompts and forwarded requests from loading
	// skills twice. It is local metadata, never part of model input.
	SkillsExpanded bool `json:"skills_expanded,omitempty"`
	// TextID is source-local identity used to reconcile streamed and retained
	// UI content. It is metadata, not a provider payload to replay in requests.
	TextID string `json:"text_id,omitempty"`

	Refusal string `json:"refusal,omitempty"`

	// Hidden marks injected context (e.g. background-task notifications) that
	// the model must see but UIs must not render as user input. A user message
	// whose content is entirely hidden becomes a hidden message.
	Hidden bool `json:"hidden,omitempty"`

	File *File `json:"file,omitempty"`

	Reasoning *Reasoning `json:"reasoning,omitempty"`

	ToolCall   *ToolCall   `json:"tool_call,omitempty"`
	ToolResult *ToolResult `json:"tool_result,omitempty"`
}

// AsText returns Text if present, otherwise Refusal.
// Refusal remains separate in retained history for faithful provider replay.
func (c Content) AsText() string {
	if c.Text != "" {
		return c.Text
	}
	return c.Refusal
}

type File struct {
	Name string `json:"name,omitempty"`
	Data string `json:"data,omitempty"`
}

type Usage struct {
	// InputTokens and OutputTokens are inclusive totals. Cache reads and cache
	// creation are subsets of InputTokens; reasoning is a subset of
	// OutputTokens. The JSON names retain session compatibility with earlier
	// versions of wingman-agent.
	InputTokens  int64 `json:"input_tokens"`
	OutputTokens int64 `json:"output_tokens"`

	ReasoningTokens int64 `json:"reasoning_tokens,omitempty"`

	CacheReadInputTokens     int64 `json:"cached_tokens"`
	CacheCreationInputTokens int64 `json:"cache_write_tokens,omitempty"`

	// LastInputTokens is the input size of the most recent request — the
	// current context occupancy, unlike the cumulative counters above.
	LastInputTokens int64 `json:"last_input_tokens,omitempty"`
	// ContextWindow is the provider-reported maximum context size when the
	// transport supplies it directly.
	ContextWindow int64 `json:"context_window,omitempty"`
}

// TotalTokens returns the provider-neutral total without double-counting cache
// or reasoning subsets.
func (u Usage) TotalTokens() int64 {
	return u.InputTokens + u.OutputTokens
}

type ToolCall struct {
	ID string `json:"id"`

	Name         string            `json:"name"`
	Kind         string            `json:"kind,omitempty"`
	Args         string            `json:"args,omitempty"`
	Locations    []ToolLocation    `json:"locations,omitempty"`
	Presentation *ToolPresentation `json:"presentation,omitempty"`

	Partial bool `json:"partial,omitempty"`
}

type ToolResult struct {
	ID string `json:"id,omitempty"`

	Name         string            `json:"name"`
	Kind         string            `json:"kind,omitempty"`
	Args         string            `json:"args,omitempty"`
	Locations    []ToolLocation    `json:"locations,omitempty"`
	Presentation *ToolPresentation `json:"presentation,omitempty"`

	Content  tool.Content   `json:"content,omitempty"`
	IsError  bool           `json:"is_error,omitempty"`
	Metadata map[string]any `json:"metadata,omitempty"`
}

type ToolPresentation struct {
	Title     string         `json:"title"`
	Kind      string         `json:"kind,omitempty"`
	Args      string         `json:"args,omitempty"`
	Hint      string         `json:"hint,omitempty"`
	Locations []ToolLocation `json:"locations,omitempty"`
}

type ToolLocation = tool.Location

type Reasoning struct {
	ID string `json:"id,omitempty"`

	Summary string `json:"summary,omitempty"`

	// Part indexes the summary part a streamed delta belongs to; renderers
	// separate parts however suits their medium.
	Part int `json:"part,omitempty"`

	// Content is the provider's opaque (encrypted) reasoning payload, only
	// replayable to the model that produced it. Model tags the producer so the
	// agent loop can purge stale payloads when the session model changes.
	Content string `json:"content,omitempty"`
	Model   string `json:"model,omitempty"`
	// Prefix binds replay to the instructions and tools used for generation.
	// Persist it so a resumed chat can detect settings edits too.
	Prefix string `json:"prefix,omitempty"`
}
