package v1

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

func TestUsageCountsTokensApart(t *testing.T) {
	for name, test := range map[string]struct {
		in   v1Usage
		want [3]int64 // input, output, total
	}{
		// Numbers from a real Antigravity 1.5.30 turn.
		"output includes thoughts": {v1Usage{InputTokens: 14099, OutputTokens: 291, TotalTokens: 29337, ThoughtTokens: new(int64(159)), CachedReadTokens: new(int64(14947)), CachedWriteTokens: new(int64(0))}, [3]int64{14099, 132, 29337}},
		// Numbers from a real Copilot 1.0.124 turn.
		"input includes cached": {v1Usage{InputTokens: 32985, OutputTokens: 35, TotalTokens: 33020, ThoughtTokens: new(int64(0)), CachedReadTokens: new(int64(17408)), CachedWriteTokens: new(int64(0))}, [3]int64{15577, 35, 33020}},
		"both":                  {v1Usage{InputTokens: 100, OutputTokens: 50, TotalTokens: 150, ThoughtTokens: new(int64(20)), CachedReadTokens: new(int64(60))}, [3]int64{40, 30, 150}},
		"apart":                 {v1Usage{InputTokens: 100, OutputTokens: 50, TotalTokens: 230, ThoughtTokens: new(int64(20)), CachedReadTokens: new(int64(60))}, [3]int64{100, 50, 230}},
	} {
		got := usage(&test.in)
		if [3]int64{got.InputTokens, got.OutputTokens, got.TotalTokens} != test.want {
			t.Errorf("%s: usage = %+v, want %v", name, got, test.want)
		}
	}
}

func TestSessionUpdateTranslatesV1Shapes(t *testing.T) {
	sid := acp.SessionId("s")
	var u v1Update
	if err := json.Unmarshal([]byte(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"hi"},"messageId":"step-5"}`), &u); err != nil {
		t.Fatal(err)
	}
	update, ok := sessionUpdate(sid, u)
	if !ok || update.AgentMessageChunk == nil {
		t.Fatalf("message chunk = %+v", update)
	}
	if _, err := uuid.Parse(string(update.AgentMessageChunk.MessageId)); err != nil || update.AgentMessageChunk.MessageId != messageID(sid, "agent_message_chunk", "step-5") {
		t.Fatalf("message ID = %q, want a stable UUID", update.AgentMessageChunk.MessageId)
	}

	if err := json.Unmarshal([]byte(`{"sessionUpdate":"tool_call","toolCallId":"c","name":"write_file","status":"pending","kind":"edit","title":"File out.txt","content":[{"type":"diff","path":"/w/out.txt","newText":"x"}]}`), &u); err != nil {
		t.Fatal(err)
	}
	update, _ = sessionUpdate(sid, u)
	call := update.ToolCall
	if call == nil || call.Title != "File out.txt" || call.Kind != acp.ToolKindEdit || len(call.Content) != 1 || call.Content[0].Replacement == nil {
		t.Fatalf("tool call = %+v", update)
	}

	options := configOptions([]v1ConfigOption{
		{ID: "mode", Name: "Mode", Category: new("mode"), Type: "select", CurrentValue: json.RawMessage(`"default"`), Options: []v1SelectEntry{{Value: "default", Name: "Default"}}},
		{ID: "model", Name: "Model", Category: new("model"), Type: "select", CurrentValue: json.RawMessage(`"gemini-4-neon-medium"`), Options: []v1SelectEntry{{Value: "gemini-4-neon-medium", Name: "Gemini 4 Neon (Medium)"}}},
	})
	if len(options) != 2 || options[0].ID() != "model" || options[1].ID() != acp.ModeConfigID {
		t.Fatalf("config options = %+v, want the mode last", options)
	}
}
