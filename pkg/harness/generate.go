package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"
	"github.com/openai/openai-go/v4/responses"
	"github.com/openai/openai-go/v4/shared"

	"github.com/adrianliechti/wingman-agent/pkg/telemetry"
)

// GenerateOptions describes a stateless, tool-free model request. It is used
// by latency-sensitive helpers that must not inherit a chat session, tools, or
// conversation history.
type GenerateOptions struct {
	Model           string
	Effort          string
	Instructions    string
	Input           string
	OutputSchema    map[string]any
	MaxOutputTokens int64
	PromptCacheKey  string
}

// GenerateResult is the visible response plus provider-reported usage for
// independent budgeting and accounting. Usage is retained when a provider
// response is rejected; Text is populated only on success.
type GenerateResult struct {
	Text  string
	Usage Usage
}

// Generate runs one stateless Responses API request. A non-nil OutputSchema
// requests strict JSON schema output; callers remain responsible for decoding
// and semantically validating that JSON.
func (c *Config) Generate(ctx context.Context, opts GenerateOptions) (GenerateResult, error) {
	if c.client == nil {
		return GenerateResult{}, errMissingClient
	}
	modelID := strings.TrimSpace(opts.Model)
	if modelID == "" {
		modelID = c.utilityModelName()
	}
	captureContent := c.Telemetry.CapturesMessageContent()
	inferenceRequest := telemetry.InferenceRequest{
		Model:          modelID,
		ConversationID: conversationID(ctx, c.CacheKey),
		ReasoningLevel: strings.TrimSpace(opts.Effort),
	}
	if captureContent {
		inferenceRequest.Content = telemetry.InferenceContent{
			InputMessages:      telemetryStringInput(opts.Input),
			SystemInstructions: telemetrySystemInstructions(opts.Instructions),
		}
	}
	ctx, operation := c.Telemetry.StartInference(ctx, inferenceRequest)
	params := responses.ResponseNewParams{
		Model:        modelID,
		Instructions: openai.String(opts.Instructions),
		Input: responses.ResponseNewParamsInputUnion{
			OfString: openai.String(opts.Input),
		},
		Store:      openai.Bool(false),
		Truncation: responses.ResponseNewParamsTruncationDisabled,
	}
	if opts.MaxOutputTokens > 0 {
		params.MaxOutputTokens = openai.Int(opts.MaxOutputTokens)
	}
	if opts.PromptCacheKey != "" {
		params.PromptCacheKey = openai.String(opts.PromptCacheKey)
	}
	if opts.OutputSchema != nil {
		format := responses.ResponseFormatTextConfigParamOfJSONSchema(
			"response",
			opts.OutputSchema,
		)
		format.OfJSONSchema.Strict = openai.Bool(true)
		params.Text.Format = format
	}
	if effort := strings.TrimSpace(opts.Effort); effort != "" {
		params.Reasoning.Effort = shared.ReasoningEffort(effort)
	}

	var httpResponse *http.Response
	resp, err := c.client.Responses.New(ctx, params, option.WithResponseInto(&httpResponse))
	if err == nil && resp == nil {
		err = errors.New("empty Responses API response")
	}
	if err != nil {
		err = withProviderDetails(httpStatusError(err, httpResponse))
		operation.End(telemetry.InferenceResult{Outcome: telemetryOutcome(err)})
		return GenerateResult{}, err
	}
	usage := responseToUsage(*resp)
	chargeTaskUsage(ctx, usage)
	err = responseStatusError(resp)
	defer func() { operation.End(inferenceResult(resp, usage, err, captureContent)) }()
	if err != nil {
		return GenerateResult{Usage: usage}, err
	}
	text := strings.TrimSpace(resp.OutputText())
	if opts.OutputSchema != nil && text != "" {
		var value any
		if err = json.Unmarshal([]byte(text), &value); err != nil {
			err = fmt.Errorf("decode structured model response: %w", err)
			return GenerateResult{Usage: usage}, err
		}
	}
	return GenerateResult{Text: text, Usage: usage}, nil
}

var errContentFiltered = errors.New("response incomplete: content_filter")

// Some compatible providers omit status. Any explicit status must indicate a
// completed response before helpers can use its output, even if text is present.
func responseStatusError(resp *responses.Response) error {
	switch resp.Status {
	case "", responses.ResponseStatusCompleted:
		if responseStopReason(resp) == "pause_turn" {
			return fmt.Errorf("response paused before completion")
		}
		return nil
	case responses.ResponseStatusFailed:
		return &responseFailure{code: string(resp.Error.Code), message: resp.Error.Message}
	case responses.ResponseStatusIncomplete:
		switch reason := resp.IncompleteDetails.Reason; reason {
		case "content_filter":
			return errContentFiltered
		case "":
			return fmt.Errorf("response incomplete")
		default:
			return fmt.Errorf("response incomplete: %s", reason)
		}
	default:
		return fmt.Errorf("response was not completed (status: %s)", resp.Status)
	}
}

// Wingman's extension preserves native boundaries that Responses status alone
// cannot express. Providers without the extension retain their existing behavior.
func responseStopReason(resp *responses.Response) string {
	var reason string
	_ = json.Unmarshal([]byte(resp.JSON.ExtraFields["stop_reason"].Raw()), &reason)
	return reason
}

// Some providers express the same boundary as a stop reason. An explicit
// boolean takes precedence, including when it requests another model step.
func responseEndTurn(resp *responses.Response, stopReason string) *bool {
	var endTurn *bool
	if err := json.Unmarshal([]byte(resp.JSON.ExtraFields["end_turn"].Raw()), &endTurn); err == nil && endTurn != nil {
		return endTurn
	}
	if stopReason == "end_turn" {
		return new(true)
	}
	return nil
}
