package tool

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/telemetry"
)

type Effect string

const (
	EffectReadOnly  Effect = "read_only"
	EffectMutates   Effect = "mutates"
	EffectDangerous Effect = "dangerous"
	EffectDynamic   Effect = "dynamic"
)

func StaticEffect(effect Effect) func(map[string]any) Effect {
	return func(map[string]any) Effect {
		return effect
	}
}

type Tool struct {
	Name        string
	Description string
	Parameters  map[string]any
	Execute     func(ctx context.Context, args map[string]any) (Result, error)
	Hidden      bool
	Effect      func(args map[string]any) Effect
	Telemetry   TelemetryMetadata

	// ReadOnlySchema optionally describes the subset of a dynamic tool usable
	// by a read-only role. The caller still enforces Effect for every call.
	ReadOnlySchema func() (description string, parameters map[string]any)

	// NativeComputer declares the Responses computer tool. A function called
	// "computer" alone must never opt a client into native desktop actions.
	NativeComputer bool

	// OutputSchema is the JSON Schema of the tool's result, for tools whose
	// text output is JSON of a declared shape.
	OutputSchema map[string]any

	// Composite marks a tool that acts only through the Toolbox. Mode
	// restrictions apply to the calls it makes, not to the tool itself.
	Composite bool

	// CallsTools gives the Toolbox to a tool that also acts on its own, so
	// mode restrictions apply to it as to any other tool.
	CallsTools bool

	// Interactive marks a tool whose call is answered by a person or a
	// connected client watching the conversation. A Toolbox does not offer
	// it: they never see a nested call.
	Interactive bool

	// Timeout replaces the harness default tool timeout for this tool.
	// An explicitly configured Config.ToolTimeout takes precedence; negative
	// values disable the deadline.
	Timeout time.Duration
}

// TelemetryMetadata carries non-sensitive protocol identity used by the
// agent's OpenTelemetry instrumentation. It must never contain arguments or
// results.
type TelemetryMetadata struct {
	ToolType           string
	MCPMethod          string
	MCPProtocolVersion string
}

// Result separates tool-reported failure from executor/transport failure and
// carries machine-readable details without putting them into model-visible
// text. Metadata should contain JSON-compatible values so session state can be
// persisted unchanged.
type Result struct {
	Content  Content
	IsError  bool
	Metadata map[string]any
}

func Text(content string) Result {
	return Result{Content: TextContent(content)}
}

func Error(content string) Result {
	return Result{Content: TextContent(content), IsError: true}
}

type ToolCall struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Args string `json:"args,omitempty"`
}

type ElicitAction string

const (
	ElicitAccept  ElicitAction = "accept"
	ElicitDecline ElicitAction = "decline"
	ElicitCancel  ElicitAction = "cancel"
)

// ElicitField mirrors the MCP elicitation primitive schema: a flat, typed
// value request (string, number, integer, or boolean; optionally enum-
// constrained). EnumDescriptions extends the MCP shape with per-option help
// text; bridges to MCP drop it.
type ElicitField struct {
	Name        string `json:"name"`
	Type        string `json:"type,omitempty"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"`

	Enum             []string `json:"enum,omitempty"`
	EnumDescriptions []string `json:"enum_descriptions,omitempty"`
	EnumPreviews     []string `json:"enum_previews,omitempty"`

	// Strict marks enum values as a closed set (MCP requestedSchema contract):
	// UIs must not offer a free-text alternative. The elicit tool's options
	// are advisory and stay non-strict.
	Strict bool `json:"strict,omitempty"`

	// Multiple allows selecting several enum values; the content value is then
	// a []string instead of a string. Never produced by the MCP bridge.
	Multiple bool `json:"multiple,omitempty"`

	// CustomAnswerFor marks this field as the free-text companion for another
	// enum field. UIs can present it as that field's "Other" choice instead of
	// asking an unconditional second question.
	CustomAnswerFor string `json:"custom_answer_for,omitempty"`

	Default any `json:"default,omitempty"`
}

type ElicitRequest struct {
	Message string        `json:"message"`
	Fields  []ElicitField `json:"fields,omitempty"`
}

type ElicitResult struct {
	Action  ElicitAction   `json:"action"`
	Content map[string]any `json:"content,omitempty"`
}

// Approval pairs the question for a person with the structured Action a reviewer judges.
type Approval struct {
	Message string
	Action  map[string]any
}

type Verdict struct {
	Allowed bool
	Reason  string
}

// Err returns nil when allowed, else the reviewer's reason or declined.
func (v Verdict) Err(declined string) error {
	switch {
	case v.Allowed:
		return nil
	case v.Reason != "":
		return errors.New(v.Reason)
	}
	return errors.New(declined)
}

type Elicitation struct {
	Elicit  func(ctx context.Context, req ElicitRequest) (ElicitResult, error)
	Confirm func(ctx context.Context, message string) (bool, error)
	// Review, when set, decides approvals instead of asking through Confirm.
	Review func(ctx context.Context, req Approval) (Verdict, error)
}

func (e *Elicitation) Approve(ctx context.Context, req Approval) (Verdict, error) {
	defer PauseDeadline(ctx)()
	ctx, decided := telemetry.StartPermissionWait(ctx)
	defer decided()
	if e.Review != nil {
		return e.Review(ctx, req)
	}
	ok, err := e.Confirm(ctx, req.Message)
	return Verdict{Allowed: ok}, err
}

func IntValue(value any) (int, bool) {
	switch v := value.(type) {
	case int:
		return v, true
	case int64:
		if v > int64(math.MaxInt) || v < int64(math.MinInt) {
			return 0, false
		}
		return int(v), true
	case float64:
		if v > float64(math.MaxInt) || v < float64(math.MinInt) {
			return 0, false
		}
		if math.Trunc(v) != v {
			return 0, false
		}
		return int(v), true
	default:
		return 0, false
	}
}

func IntArg(args map[string]any, key string) (int, bool) {
	return IntValue(args[key])
}

func NonNegIntArg(args map[string]any, key string) (value int, present bool, err error) {
	raw, present := args[key]
	if !present {
		return 0, false, nil
	}

	v, ok := IntValue(raw)
	if !ok || v < 0 {
		return 0, true, fmt.Errorf("%s must be a non-negative integer", key)
	}

	return v, true, nil
}

func PositiveIntArg(args map[string]any, key string) (value int, present bool, err error) {
	raw, present := args[key]
	if !present {
		return 0, false, nil
	}

	v, ok := IntValue(raw)
	if !ok || v <= 0 {
		return 0, true, fmt.Errorf("%s must be a positive integer", key)
	}

	return v, true, nil
}
