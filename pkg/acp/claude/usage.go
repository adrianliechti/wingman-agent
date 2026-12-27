package claude

import (
	"encoding/json"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

// Accessed only by the process reader.
type contextUsage struct {
	model       string
	lastModel   string
	used        *int
	window      int
	streamUsage *cliUsage
	streamModel string
	calls       []acp.TokenUsage
}

func (u cliUsage) totalTokens() int {
	return u.InputTokens + u.OutputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens
}

func (c *contextUsage) setModel(model string) {
	model = realModelID(model)
	if model == "" {
		return
	}
	if canonicalModelID(model) != canonicalModelID(c.model) {
		c.window = 0
		c.used = nil
		c.streamUsage = nil
	}
	c.model = model
}

func (c *contextUsage) observeAssistant(message cliMessage) {
	if message.Model != "" && realModelID(message.Model) == "" {
		c.streamUsage = nil
		return
	}
	c.setModel(message.Model)
	if message.Model != "" {
		c.lastModel = message.Model
	}
	c.streamUsage = message.Usage
	c.used = nil
	if message.Usage != nil {
		c.used = new(message.Usage.totalTokens())
	}
}

func (c *contextUsage) observeStream(event streamEvent) {
	switch event.Type {
	case "message_start":
		c.observeAssistant(event.Message)
		c.streamModel = realModelID(event.Message.Model)
	case "message_delta":
		if c.streamUsage != nil && len(event.Usage) > 0 {
			// Usage deltas may omit the input/cache fields from message_start.
			usage := *c.streamUsage
			if json.Unmarshal(event.Usage, &usage) == nil {
				c.streamUsage = &usage
				c.used = new(usage.totalTokens())
			}
		}
	case "message_stop":
		if c.streamModel != "" && c.streamUsage != nil && c.streamUsage.totalTokens() > 0 {
			counts := resultUsage(cliResult{Usage: c.streamUsage}).TokenCounts()
			c.calls = append(c.calls, acp.TokenUsage{Model: new(c.streamModel), Usage: counts})
		}
		c.streamModel = ""
	}
}

// The CLI can fall back to non-streaming output and can include internal
// model calls in the result. Only replace its combined figure with per-call
// reports if they cover the same tokens. Never send both.
func (c *contextUsage) finishCalls(result *cliUsage) []acp.TokenUsage {
	calls := c.calls
	c.calls = nil
	c.streamModel = ""
	if result == nil {
		return calls
	}
	input := int64(result.InputTokens + result.CacheReadInputTokens + result.CacheCreationInputTokens)
	output := int64(result.OutputTokens)
	for _, call := range calls {
		input -= *call.Usage.InputTokens
		output -= *call.Usage.OutputTokens
	}
	if input != 0 || output != 0 {
		return nil
	}
	return calls
}

func (c *contextUsage) compact(postTokens *int) {
	c.streamUsage = nil
	c.used = nil
	if postTokens != nil {
		c.used = new(max(0, *postTokens))
	}
}

func (c *contextUsage) resultUpdate(result cliResult, models []ModelEntry) *acp.SessionUpdate {
	ids := []string{c.model}
	if model := resolveModel(models, c.model); model != nil && model.ResolvedModel != "" {
		ids = append(ids, model.ResolvedModel)
	}
	for _, id := range ids {
		for model, usage := range result.ModelUsage {
			if canonicalModelID(model) == canonicalModelID(id) && usage.ContextWindow > 0 {
				c.window = usage.ContextWindow
				return c.update(result.TotalCostUSD)
			}
		}
	}
	if (c.model == "" || c.model == "default") && len(result.ModelUsage) == 1 {
		for _, usage := range result.ModelUsage {
			c.window = usage.ContextWindow
		}
	}
	return c.update(result.TotalCostUSD)
}

func (c *contextUsage) update(cost float64) *acp.SessionUpdate {
	if c.used == nil || c.window <= 0 {
		return nil
	}
	update := &acp.UsageUpdate{Used: acp.PatchSet(int64(max(0, *c.used))), Size: acp.PatchSet(int64(c.window))}
	if cost > 0 {
		update.Cost = acp.PatchSet(acp.Cost{Amount: cost, Currency: "USD"})
	}
	// ACP's usage_update has no model field.
	if c.lastModel != "" {
		update.Meta = acp.PatchSet(acp.Meta{"_claude/model": c.lastModel})
	}
	return &acp.SessionUpdate{UsageUpdate: update}
}
