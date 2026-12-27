package acp

// TokenUsage reports new tokens from one or more completed model calls.
// It is a live event. It is never replayed or inferred from context size.
type TokenUsage struct {
	Usage TokenCounts `json:"usage"`
	Model *string     `json:"model,omitempty"`
	Meta  Meta        `json:"_meta,omitempty"`
}

// TokenCounts uses the inclusive counts of ACP v2. Only the total is required.
// Cached tokens are part of input and thought tokens are part of output.
type TokenCounts struct {
	TotalTokens       int64  `json:"totalTokens"`
	InputTokens       *int64 `json:"inputTokens,omitempty"`
	OutputTokens      *int64 `json:"outputTokens,omitempty"`
	ThoughtTokens     *int64 `json:"thoughtTokens,omitempty"`
	CachedReadTokens  *int64 `json:"cachedReadTokens,omitempty"`
	CachedWriteTokens *int64 `json:"cachedWriteTokens,omitempty"`
	Meta              Meta   `json:"_meta,omitempty"`
}

type ModelUsage struct {
	Model string      `json:"model"`
	Usage TokenCounts `json:"usage"`
	Meta  Meta        `json:"_meta,omitempty"`
}

type CumulativeUsage struct {
	TokenCounts
	Models []ModelUsage `json:"models,omitempty"`
}

func count(n *int64) int64 {
	if n == nil {
		return 0
	}
	return max(0, *n)
}

func copyCount(n *int64) *int64 {
	if n == nil || *n < 0 {
		return nil
	}
	return new(*n)
}

// TokenCounts converts a local turn result to the wire representation.
func (u Usage) TokenCounts() TokenCounts {
	input := max(0, u.InputTokens) + count(u.CachedReadTokens) + count(u.CachedWriteTokens)
	output := max(0, u.OutputTokens) + count(u.ThoughtTokens)
	if input == 0 && output == 0 && u.TotalTokens > 0 {
		return TokenCounts{TotalTokens: u.TotalTokens, Meta: u.Meta}
	}
	return TokenCounts{
		TotalTokens: input + output, InputTokens: &input, OutputTokens: &output,
		ThoughtTokens: copyCount(u.ThoughtTokens), CachedReadTokens: copyCount(u.CachedReadTokens),
		CachedWriteTokens: copyCount(u.CachedWriteTokens), Meta: u.Meta,
	}
}

func (u TokenCounts) turnUsage() *Usage {
	return &Usage{
		TotalTokens:   u.TotalTokens,
		InputTokens:   max(0, count(u.InputTokens)-count(u.CachedReadTokens)-count(u.CachedWriteTokens)),
		OutputTokens:  max(0, count(u.OutputTokens)-count(u.ThoughtTokens)),
		ThoughtTokens: u.ThoughtTokens, CachedReadTokens: u.CachedReadTokens,
		CachedWriteTokens: u.CachedWriteTokens, Meta: u.Meta,
	}
}

// A running total can only report a breakdown known for every call.
func (u *TokenCounts) plus(next TokenCounts) *TokenCounts {
	if u == nil {
		// The sender may reuse its event as soon as SessionUpdate returns.
		return &TokenCounts{
			TotalTokens: next.TotalTokens,
			InputTokens: copyCount(next.InputTokens), OutputTokens: copyCount(next.OutputTokens),
			ThoughtTokens: copyCount(next.ThoughtTokens), CachedReadTokens: copyCount(next.CachedReadTokens),
			CachedWriteTokens: copyCount(next.CachedWriteTokens),
		}
	}
	sum := func(a, b *int64) *int64 {
		if a == nil || b == nil {
			return nil
		}
		return new(*a + *b)
	}
	return &TokenCounts{
		TotalTokens: u.TotalTokens + next.TotalTokens,
		InputTokens: sum(u.InputTokens, next.InputTokens), OutputTokens: sum(u.OutputTokens, next.OutputTokens),
		ThoughtTokens:     sum(u.ThoughtTokens, next.ThoughtTokens),
		CachedReadTokens:  sum(u.CachedReadTokens, next.CachedReadTokens),
		CachedWriteTokens: sum(u.CachedWriteTokens, next.CachedWriteTokens),
	}
}
