package acp_test

import (
	"context"
	"slices"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

func TestTokenUsageInclusiveCountsAndPartialTotals(t *testing.T) {
	u := acp.Usage{
		InputTokens: 7, OutputTokens: 4, CachedReadTokens: new(int64(9)),
		CachedWriteTokens: new(int64(3)), ThoughtTokens: new(int64(2)),
	}
	counts := u.TokenCounts()
	*u.CachedWriteTokens = 20
	if counts.TotalTokens != 25 || *counts.InputTokens != 19 || *counts.OutputTokens != 6 ||
		*counts.CachedReadTokens != 9 || *counts.CachedWriteTokens != 3 || *counts.ThoughtTokens != 2 {
		t.Fatalf("inclusive counts = %+v", counts)
	}
	partial := acp.Usage{TotalTokens: 17, CachedReadTokens: new(int64(-1))}.TokenCounts()
	if partial.TotalTokens != 17 || partial.InputTokens != nil || partial.OutputTokens != nil || partial.CachedReadTokens != nil {
		t.Fatalf("partial counts = %+v", partial)
	}
}

func TestTokenUsageDeltasAndResumeSnapshot(t *testing.T) {
	agent := &versionedAgent{model: "one"}
	agent.prompt = func(ctx context.Context, p acp.PromptRequest) (acp.TurnResult, error) {
		for _, model := range []string{"one", "two"} {
			usage := acp.Usage{InputTokens: 1, OutputTokens: 2, CachedReadTokens: new(int64(3)), ThoughtTokens: new(int64(4))}
			event := &acp.TokenUsage{Usage: usage.TokenCounts(), Model: &model}
			err := agent.conn.SessionUpdate(ctx, acp.SessionNotification{SessionId: p.SessionId, Update: acp.SessionUpdate{TokenUsage: event}})
			if err != nil {
				return acp.TurnResult{}, err
			}
			*event.Usage.InputTokens = 99 // the caller can reuse the event
		}
		return acp.TurnResult{StopReason: acp.StopReasonEndTurn, Usage: &acp.Usage{TotalTokens: 20}}, nil
	}
	client := &testClient{}
	conn, _ := connectClient(t, agent, client)
	id := openSession(t, conn)
	for range 2 {
		r, err := conn.Prompt(deadline(t), acp.PromptRequest{SessionId: id, Prompt: []acp.ContentBlock{acp.TextBlock("count")}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if u := r.Usage; u == nil || u.TotalTokens != 20 || u.InputTokens != 2 || u.OutputTokens != 4 || *u.CachedReadTokens != 6 || *u.ThoughtTokens != 8 {
			t.Fatalf("prompt usage = %+v", u)
		}
	}
	_, err := conn.ResumeSession(deadline(t), acp.ResumeSessionRequest{
		SessionId: id, Cwd: t.TempDir(), ReplayFrom: &acp.ReplayFrom{Start: &acp.ReplayFromStart{}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var models []string
	var totals []int64
	for _, n := range client.snapshot() {
		if event := n.Update.TokenUsage; event != nil {
			if event.Model == nil || event.Usage.TotalTokens != 10 {
				t.Fatalf("unexpected or duplicate token report: %+v", event)
			}
			models = append(models, *event.Model)
		}
		if update := n.Update.UsageUpdate; update != nil {
			u := update.CumulativeUsage.Ptr()
			if u == nil || *u.InputTokens+*u.OutputTokens != u.TotalTokens {
				t.Fatalf("cumulative usage = %+v", u)
			}
			totals = append(totals, u.TotalTokens)
		}
	}
	if !slices.Equal(models, []string{"one", "two", "one", "two"}) || !slices.Equal(totals, []int64{20, 40, 40}) {
		t.Fatalf("model calls %v, snapshots %v", models, totals)
	}
}
