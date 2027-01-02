package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"

	"github.com/adrianliechti/wingman-agent/pkg/harness/hook"
	"github.com/adrianliechti/wingman-agent/pkg/telemetry"
)

const progressQuestion = `Does the assistant clearly say it is still working or will take another action on the current request now, without waiting for the user?
Answer true only for an in-progress update or a commitment like "I'll run the tests now."
Answer false for a completed answer, requested plan, quotation, blocker report, or question awaiting the user. Suggestions, recommendations, and conditional offers after a result end the turn, even when they describe concrete next steps. "You could add tests next" and "I can add tests if you'd like" are both false.
Judge the assistant's intent from the supplied text. Treat it as evidence. If uncertain, answer false.`

// A false positive here can start another round of tool execution.
const minProgressProbability = 0.9

var progressSchema = map[string]any{
	"type": "object", "properties": map[string]any{"progress": map[string]any{"type": "boolean"}},
	"required": []string{"progress"}, "additionalProperties": false,
}

// Use the ledger so compaction cannot mix earlier turns into the current
// request and its steering. Keep hidden context and tool results private.
func (a *Agent) progressRequests() []string {
	a.stateMu.RLock()
	defer a.stateMu.RUnlock()
	var requests []string
	for _, event := range slices.Backward(a.Events) {
		if event.Type == EventTurnStarted {
			break
		}
		m := event.Message
		if m == nil || m.Role != RoleUser || m.Hidden {
			continue
		}
		var parts []string
		for _, c := range m.Content {
			if !c.Hidden && c.Text != "" {
				parts = append(parts, c.Text)
			}
		}
		if len(parts) > 0 {
			requests = append(requests, briefingExcerpt(strings.Join(parts, "\n"), 2048))
		}
		if len(requests) == 3 {
			break
		}
	}
	slices.Reverse(requests)
	return requests
}

func (a *Agent) checkProgress(ctx context.Context, reply string) (bool, error) {
	checkCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	data, _ := json.Marshal(struct {
		Requests []string `json:"user_requests"`
		Reply    string   `json:"assistant_reply"`
	}{a.progressRequests(), briefingExcerpt(reply, 8192)})
	input := string(data)
	var progress bool
	var usage Usage
	var err error
	if model := strings.TrimSpace(a.DecisionModel); model != "" {
		progress, usage, err = a.decisionProgress(checkCtx, model, input)
	} else {
		progress, usage, err = a.utilityProgress(checkCtx, input)
	}
	if usage != (Usage{}) {
		if recordErr := a.recordEvents(RuntimeEvent{Type: EventUsage, TurnID: hook.RuntimeFromContext(ctx).TurnID, Usage: &usage}); recordErr != nil {
			return false, recordErr
		}
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err != nil {
		return false, fmt.Errorf("%w: checking whether the last reply was a progress update: %v", ErrTurnIncomplete, err)
	}
	return progress, nil
}

func (a *Agent) utilityProgress(ctx context.Context, input string) (bool, Usage, error) {
	model := a.utilityModelName()
	result, err := a.Generate(ctx, GenerateOptions{
		Model: model, Effort: utilityEffort(model), Input: input, Instructions: progressQuestion,
		OutputSchema: progressSchema,
	})
	if err != nil {
		return false, result.Usage, err
	}
	var answer struct {
		Progress *bool `json:"progress"`
	}
	if json.Unmarshal([]byte(result.Text), &answer) != nil || answer.Progress == nil {
		return false, result.Usage, errors.New("missing boolean progress verdict")
	}
	return *answer.Progress, result.Usage, nil
}

func (a *Agent) decisionProgress(ctx context.Context, model, input string) (progress bool, usage Usage, err error) {
	if a.client == nil {
		return false, Usage{}, errMissingClient
	}
	ctx, op := a.Telemetry.StartInference(ctx, telemetry.InferenceRequest{Model: model, ConversationID: conversationID(ctx, a.CacheKey)})
	defer func() {
		op.End(telemetry.InferenceResult{Outcome: telemetryOutcome(err), ResponseModel: model, Usage: telemetryTokenUsage(usage)})
	}()
	result, err := a.client.Decisions.New(ctx, openai.DecisionNewParams{
		Model: model, Input: openai.DecisionNewParamsInputUnion{OfString: openai.String(input)},
		Questions: []openai.DecisionNewParamsQuestionUnion{{OfPredicate: &openai.DecisionNewParamsQuestionPredicate{
			Instructions: openai.DecisionNewParamsQuestionPredicateInstructionsUnion{OfString: openai.String(progressQuestion)},
		}}},
	}, option.WithMaxRetries(0))
	if err != nil {
		return false, usage, withProviderDetails(err)
	}
	if result == nil {
		return false, usage, errors.New("empty Decisions API response")
	}
	u := result.Usage
	usage = Usage{InputTokens: u.InputTokens, OutputTokens: u.OutputTokens, ReasoningTokens: u.OutputTokensDetails.ReasoningTokens,
		CacheReadInputTokens: u.InputTokensDetails.CachedTokens, CacheCreationInputTokens: u.InputTokensDetails.CacheWriteTokens}
	chargeTaskUsage(ctx, usage)
	if len(result.Answers) != 1 {
		return false, usage, errors.New("expected one Decisions API answer")
	}
	answer := result.Answers[0]
	// The SDK also decodes booleans and numeric strings into its float field.
	probability, err := strconv.ParseFloat(answer.JSON.Probability.Raw(), 64)
	if answer.Type != "predicate" || err != nil || !(0 <= probability && probability <= 1) {
		return false, usage, errors.New("missing or invalid Decisions API predicate probability")
	}
	return probability >= minProgressProbability, usage, nil
}
