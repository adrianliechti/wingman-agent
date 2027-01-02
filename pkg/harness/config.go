package harness

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/openai/openai-go/v4"

	"github.com/adrianliechti/wingman-agent/internal/provider"
	"github.com/adrianliechti/wingman-agent/pkg/audio"
	"github.com/adrianliechti/wingman-agent/pkg/harness/hook"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/model"
	"github.com/adrianliechti/wingman-agent/pkg/telemetry"
)

const (
	DefaultMaxTurns         = 400
	DefaultMaxParallelTools = 8
	DefaultToolTimeout      = 10 * time.Minute

	DefaultContextWindow = 400_000

	DefaultReserveTokens     = 32_000
	DefaultOutputTokenBudget = 64_000

	// Leave room for reasoning as well as extracted lists and code. This is
	// a ceiling; utility helpers can finish well below it.
	DefaultUtilityOutputTokenBudget = 64_000
)

// A running agent uses its own startup settings, including for utility calls.
func (c *Config) contextWindowFor(id string) int {
	if c.ContextWindow > 0 {
		return c.ContextWindow
	}
	if candidate, ok := model.Find(id); ok {
		window := candidate.ContextLimit(c.FullContextWindow)
		if window > 0 {
			return window
		}
	}

	return DefaultContextWindow
}

// outputTokenBudgetFor clamps a per-response allowance, including reasoning,
// to the model's advertised output limit. Unknown limits leave the provider
// default in effect unless an explicit budget is supplied.
func (c *Config) outputTokenBudgetFor(id string) int {
	budget := c.OutputTokenBudget
	m, ok := model.Find(id)
	if !ok || m.OutputTokens() <= 0 {
		return max(0, budget)
	}
	if budget <= 0 {
		budget = DefaultOutputTokenBudget
	}
	return min(budget, m.OutputTokens())
}

// ModelOption is a resolved model role. Efforts lists the supported reasoning
// efforts in ascending order; empty means unrestricted.
type ModelOption struct {
	ID      string
	Efforts []string
}

var errMissingClient = errors.New("no model client configured: use harness.NewConfig or harness.ConfigFromEnvironment")

// NewConfig uses a caller-supplied model client without loading provider,
// telemetry, or model settings from the launcher environment.
func NewConfig(client openai.Client) *Config {
	return &Config{client: &client}
}

type Config struct {
	client *openai.Client

	// Telemetry instruments agent, model, and tool operations. ConfigFromEnvironment
	// initializes it when standard OTEL exporter variables are present. Library
	// callers may inject a separately configured pipeline instead. The host that
	// creates the pipeline must shut it down after all agents and workspaces close.
	Telemetry *telemetry.Telemetry

	Model        func() string
	Effort       func() string
	Tools        func() []tool.Tool
	Instructions func() string

	// PinTools snapshots Tools after Agent.PrepareTurn for the duration of a turn.
	// FilterTools applies current host policy to an owned copy of that catalog
	// at each request boundary. Leave PinTools false for a fully live catalog.
	PinTools    bool
	FilterTools func([]tool.Tool) []tool.Tool

	// PermissionMode reports the active mode for hooks at each request boundary.
	PermissionMode func() string

	// ConfirmUnphased checks ambiguous text-only stops on tool-enabled turns.
	ConfirmUnphased bool
	// DecisionModel selects a Decisions API deployment. Empty uses the utility LLM.
	DecisionModel string

	// ContextInstructions supplies mutable session guidance (environment,
	// project instructions, memory, skills). Changes append a replacement
	// snapshot to history instead of rewriting the cached Instructions prefix.
	ContextInstructions func() string

	// ContextSections optionally supplies structured session-context sections.
	// When set, initial turns emit the full [Session context] snapshot and later
	// changes emit compact section-level incremental updates instead of resending
	// unchanged sections.
	ContextSections func() []ContextSection

	// RoleModel resolves "default", "complex", and "utility" role models. An empty
	// role names the currently inherited model and is used for effort clamping.
	// ok=false or an empty ID keeps the inherited model. Nil disables role
	// overrides.
	RoleModel func(role string) (ModelOption, bool)

	// CacheKey routes provider-side prompt caching; keep it stable per
	// conversation (e.g. the session ID) to maximize prefix-cache hits.
	CacheKey string

	Hooks hook.Hooks

	// ReviewExtraPolicy is the user's own policy text for ReviewAction. It is
	// rendered in a delimited section that the built-in rules still bound: it
	// can name trusted destinations and tighten rules, not unblock critical risk.
	// Hosts must take it from user-level settings, never from a workspace, so
	// a repository cannot loosen the review of its own actions.
	ReviewExtraPolicy string

	// MaxTurns caps successful model invocations in one Send run. Stream
	// retries and tool calls do not consume turns. Zero uses the default;
	// negative disables the safety bound.
	MaxTurns int

	// OutputTokenBudget limits tokens generated per main-agent response,
	// including reasoning, and is clamped to a known model output limit.
	// Zero uses DefaultOutputTokenBudget for known limits and the provider
	// default otherwise. Utility helpers retain their own output budgets.
	OutputTokenBudget int

	// MaxTaskTokens limits cumulative reported input + output tokens per task,
	// including inline agents, retries and utility calls. Zero is unlimited.
	MaxTaskTokens int64
	// MaxTaskDuration includes inference, tools, retries and approval waits.
	// Zero is unlimited. ToolTimeout remains an independent per-tool limit.
	MaxTaskDuration time.Duration

	// MaxParallelTools bounds concurrently executing read-only tool calls.
	// Zero uses the default; negative allows the whole emitted batch.
	MaxParallelTools int

	// ToolTimeout is a hard ceiling on every tool call. When zero, tools may
	// extend the default via tool.Tool.Timeout; negative disables deadlines.
	ToolTimeout time.Duration

	// ContextWindow overrides model limits. Otherwise FullContextWindow
	// allows use of the full window beyond the recommended threshold.
	ContextWindow     int
	FullContextWindow bool

	ReserveTokens int
}

func (c *Config) hookRuntime(ctx context.Context) hook.Runtime {
	runtime := hook.RuntimeFromContext(ctx)
	runtime.Model, runtime.ReasoningEffort = "", ""
	if c.Model != nil {
		runtime.Model = c.Model()
	}
	if c.Effort != nil {
		runtime.ReasoningEffort = c.Effort()
	}
	if c.PermissionMode != nil {
		runtime.PermissionMode = c.PermissionMode()
	}
	return runtime
}

// Clone copies the config with its own hook slices; client, telemetry and callbacks stay shared.
func (c *Config) Clone() *Config {
	clone := *c
	clone.Hooks = hook.Hooks{}
	clone.Hooks.Append(c.Hooks)
	return &clone
}

// Derive clones the config for a delegated agent, dropping hooks that belong to the top-level session.
func (c *Config) Derive() *Config {
	child := c.Clone()
	child.Hooks.UserPromptSubmit = nil
	child.Hooks.SessionStart = nil
	child.Hooks.SessionEnd = nil
	child.Hooks.Interrupt = nil
	return child
}

func (c *Config) utilityModelName() string {
	if c.RoleModel != nil {
		if option, ok := c.RoleModel("utility"); ok && option.ID != "" {
			return option.ID
		}
	}
	if c.Model != nil {
		return c.Model()
	}
	return ""
}

// Utility runs a one-shot completion on the utility model (falling back to the
// main model) and credits its token usage to the session through the context's
// usage sink.
func (c *Config) Utility(ctx context.Context, instructions, input string) (string, error) {
	modelID := c.utilityModelName()
	outputTokens := DefaultUtilityOutputTokenBudget
	if m, ok := model.Find(modelID); ok && m.OutputTokens() > 0 {
		outputTokens = min(outputTokens, m.OutputTokens())
	}
	result, err := c.Generate(ctx, GenerateOptions{
		Model:           modelID,
		Effort:          utilityEffort(modelID),
		Instructions:    instructions,
		Input:           input,
		MaxOutputTokens: int64(outputTokens),
	})
	reportUsage(ctx, result.Usage)
	return result.Text, err
}

func utilityEffort(modelID string) string {
	if m, ok := model.Find(modelID); ok && slices.Contains(m.Efforts, "low") {
		return "low"
	}
	return ""
}

func reportUsage(ctx context.Context, usage Usage) {
	tool.ReportUsage(ctx, tool.UsageDelta{
		InputTokens:              usage.InputTokens,
		OutputTokens:             usage.OutputTokens,
		ReasoningTokens:          usage.ReasoningTokens,
		CacheReadInputTokens:     usage.CacheReadInputTokens,
		CacheCreationInputTokens: usage.CacheCreationInputTokens,
	})
}

func (c *Config) Models(ctx context.Context) ([]ModelInfo, error) {
	if c.client == nil {
		return nil, errMissingClient
	}
	ids, err := provider.ModelIDs(ctx, *c.client)
	if err != nil {
		return nil, err
	}

	var models []ModelInfo

	for _, id := range ids {
		models = append(models, ModelInfo{ID: id})
	}

	return models, nil
}

// Transcriber returns a speech-to-text client for model on the configured endpoint.
func (c *Config) Transcriber(model string) *audio.Transcriber {
	if c.client == nil {
		return nil
	}
	return &audio.Transcriber{Client: *c.client, Model: model}
}

// Realtime uses the same provider and credentials as the coding agent.
func (c *Config) Realtime(model string) *audio.Realtime {
	if c.client == nil {
		return nil
	}
	return &audio.Realtime{Client: *c.client, Model: model}
}
