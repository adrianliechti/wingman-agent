package antigravity

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/acp/internal/acptest"
)

const permissionPrompt = "ANTIGRAVITY_PERMISSION"

func TestACPContract(t *testing.T) {
	acptest.Run(t, newContractAgent)
}

func newContractAgent(t *testing.T) acptest.Agent {
	t.Helper()
	script, _, env := acptest.CommandHelper(t, "TestAntigravityContractHelper", "ANTIGRAVITY_CONTRACT_HELPER")
	return New(Options{Path: script, Env: env})
}

type permissionClient struct {
	mu       sync.Mutex
	asked    []acp.RequestPermissionRequest
	messages strings.Builder
	kinds    []string
}

func (c *permissionClient) SessionUpdate(_ context.Context, n acp.SessionNotification) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.kinds = append(c.kinds, n.Update.Kind())
	if chunk := n.Update.AgentMessageChunk; chunk != nil && chunk.Content.Text != nil {
		c.messages.WriteString(chunk.Content.Text.Text)
	}
	return nil
}

func (c *permissionClient) RequestPermission(_ context.Context, p acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.asked = append(c.asked, p)
	return acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeSelected(p.Options[0].OptionId)}, nil
}

func (c *permissionClient) CreateElicitation(context.Context, acp.CreateElicitationRequest) (acp.CreateElicitationResponse, error) {
	return acp.CreateElicitationResponse{}, acp.NewMethodNotFound("elicitation/create")
}

func TestPermissionRequestReachesClient(t *testing.T) {
	client := &permissionClient{}
	conn := acptest.Connect(t, newContractAgent(t), client)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := conn.Initialize(ctx, acp.InitializeRequest{Info: acp.Implementation{Name: "test", Version: "1"}}); err != nil {
		t.Fatal(err)
	}
	session, err := conn.NewSession(ctx, acp.NewSessionRequest{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Prompt(ctx, acp.PromptRequest{SessionId: session.SessionId, Prompt: []acp.ContentBlock{acp.TextBlock(permissionPrompt)}}, nil); err != nil {
		t.Fatal(err)
	}

	client.mu.Lock()
	defer client.mu.Unlock()
	if len(client.asked) != 1 {
		t.Fatalf("permission requests = %d, want 1", len(client.asked))
	}
	asked := client.asked[0]
	if asked.Title != "Write out.txt" || asked.Subject == nil || asked.Subject.ToolCall == nil || asked.Subject.ToolCall.ToolCall.ToolCallId != "call-write" {
		t.Fatalf("permission request = %+v", asked)
	}
	if got := client.messages.String(); got != "selected allow" {
		t.Fatalf("Antigravity got %q, want the client's choice", got)
	}
}

// The contract suite does not check that the history precedes replay_complete.
func TestReplaySendsHistoryBeforeReplayComplete(t *testing.T) {
	client := &permissionClient{}
	conn := acptest.Connect(t, newContractAgent(t), client)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := conn.Initialize(ctx, acp.InitializeRequest{Info: acp.Implementation{Name: "test", Version: "1"}}); err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	session, err := conn.NewSession(ctx, acp.NewSessionRequest{Cwd: cwd})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Prompt(ctx, acp.PromptRequest{SessionId: session.SessionId, Prompt: []acp.ContentBlock{acp.TextBlock(acptest.NormalPrompt)}}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.CloseSession(ctx, acp.CloseSessionRequest{SessionId: session.SessionId}); err != nil {
		t.Fatal(err)
	}
	client.mu.Lock()
	start := len(client.kinds)
	client.mu.Unlock()
	if _, err := conn.ResumeSession(ctx, acp.ResumeSessionRequest{SessionId: session.SessionId, Cwd: cwd, ReplayFrom: &acp.ReplayFrom{Start: &acp.ReplayFromStart{}}}); err != nil {
		t.Fatal(err)
	}

	client.mu.Lock()
	defer client.mu.Unlock()
	kinds := client.kinds[start:]
	complete := slices.Index(kinds, "replay_complete")
	if complete < 0 || !slices.Contains(kinds[:complete], "user_message_chunk") || !slices.Contains(kinds[:complete], "agent_message_chunk") {
		t.Fatalf("replay sent %q, want the history before replay_complete", kinds)
	}
}

func TestUsageCountsThoughtsApart(t *testing.T) {
	// Numbers from a real Antigravity 1.5.30 turn.
	got := usage(&v1Usage{InputTokens: 14099, OutputTokens: 291, TotalTokens: 29337, ThoughtTokens: new(int64(159)), CachedReadTokens: new(int64(14947)), CachedWriteTokens: new(int64(0))})
	if got.OutputTokens != 132 || got.TotalTokens != 29337 {
		t.Fatalf("usage = %+v, want 132 output tokens and Antigravity's total", got)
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

func TestAntigravityContractHelper(t *testing.T) {
	if os.Getenv("ANTIGRAVITY_CONTRACT_HELPER") != "1" {
		return
	}
	newFakeAntigravity().serve()
	os.Exit(0)
}

// fakeAntigravity serves the parts of `agy acp` the adapter uses, in ACP v1.
type fakeAntigravity struct {
	conn *acp.Connection

	mu       sync.Mutex
	sessions map[string]*fakeSession
}

type fakeSession struct {
	cwd     string
	model   string
	history []any
	steps   int
	cancel  chan struct{}
}

func newFakeAntigravity() *fakeAntigravity {
	return &fakeAntigravity{sessions: map[string]*fakeSession{}}
}

func (f *fakeAntigravity) serve() {
	f.conn = acp.NewConnection(f.handle, os.Stdout, os.Stdin)
	<-f.conn.Done()
}

func (f *fakeAntigravity) config(s *fakeSession) []map[string]any {
	return []map[string]any{
		{"id": "model", "name": "Model", "category": "model", "type": "select", "currentValue": s.model, "options": []map[string]string{
			{"value": "gemini-4-neon-medium", "name": "Gemini 4 Neon (Medium)"},
			{"value": "gemini-4-neon-high", "name": "Gemini 4 Neon (High)"},
		}},
		{"id": "mode", "name": "Mode", "category": "mode", "type": "select", "currentValue": "default", "options": []map[string]string{
			{"value": "default", "name": "Default"},
		}},
	}
}

func (f *fakeAntigravity) notify(ctx context.Context, id string, update map[string]any) {
	_ = f.conn.SendNotification(ctx, "session/update", map[string]any{"sessionId": id, "update": update})
}

func (f *fakeAntigravity) session(id string) (*fakeSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.sessions[id]
	if s == nil {
		return nil, acp.NewRequestError(-32002, "session not found", nil)
	}
	return s, nil
}

func (f *fakeAntigravity) handle(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	var p struct {
		SessionID string            `json:"sessionId"`
		Cwd       string            `json:"cwd"`
		ConfigID  string            `json:"configId"`
		Value     string            `json:"value"`
		Prompt    []json.RawMessage `json:"prompt"`
		Cursor    string            `json:"cursor"`
	}
	_ = json.Unmarshal(raw, &p)

	switch method {
	case "initialize":
		return map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{"loadSession": true}}, nil

	case "session/new", "session/fork":
		s := &fakeSession{cwd: p.Cwd, model: "gemini-4-neon-medium"}
		if method == "session/fork" {
			parent, err := f.session(p.SessionID)
			if err != nil {
				return nil, err
			}
			s.history = append(s.history, parent.history...)
		}
		id := uuid.NewString()
		f.mu.Lock()
		f.sessions[id] = s
		f.mu.Unlock()
		f.notify(ctx, id, map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": []map[string]any{
			{"name": "compact", "description": "Compact the conversation", "input": map[string]string{"hint": "instructions"}},
		}})
		return map[string]any{"sessionId": id, "configOptions": f.config(s)}, nil

	case "session/resume", "session/load":
		s, err := f.session(p.SessionID)
		if err != nil {
			return nil, err
		}
		if method == "session/load" {
			for _, update := range s.history {
				_ = f.conn.SendNotification(ctx, "session/update", map[string]any{"sessionId": p.SessionID, "update": update})
			}
		}
		return map[string]any{"configOptions": f.config(s)}, nil

	case "session/close":
		return map[string]any{}, nil

	case "session/list":
		if p.Cursor != "" {
			return nil, acp.NewInvalidParams("unknown cursor")
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		sessions := []map[string]any{}
		for id, s := range f.sessions {
			sessions = append(sessions, map[string]any{"sessionId": id, "cwd": s.cwd, "title": "contract"})
		}
		return map[string]any{"sessions": sessions}, nil

	case "session/set_config_option":
		s, err := f.session(p.SessionID)
		if err != nil {
			return nil, err
		}
		switch {
		case p.ConfigID == "model" && strings.HasPrefix(p.Value, "gemini-4-neon-"):
			s.model = p.Value
		case p.ConfigID == "mode" && p.Value == "default":
		default:
			return nil, acp.NewInvalidParams("unknown value " + p.Value)
		}
		return map[string]any{"configOptions": f.config(s)}, nil

	case "session/cancel":
		if s, err := f.session(p.SessionID); err == nil {
			f.mu.Lock()
			if s.cancel != nil {
				close(s.cancel)
				s.cancel = nil
			}
			f.mu.Unlock()
		}
		return nil, nil

	case "session/prompt":
		s, err := f.session(p.SessionID)
		if err != nil {
			return nil, err
		}
		return f.prompt(ctx, p.SessionID, s, p.Prompt)
	}
	return nil, acp.NewMethodNotFound(method)
}

func (f *fakeAntigravity) prompt(ctx context.Context, id string, s *fakeSession, prompt []json.RawMessage) (any, error) {
	var first struct {
		Text string `json:"text"`
	}
	if len(prompt) > 0 {
		_ = json.Unmarshal(prompt[0], &first)
	}
	usage := map[string]any{"inputTokens": 10, "outputTokens": 5, "thoughtTokens": 2, "cachedReadTokens": 3, "cachedWriteTokens": 0, "totalTokens": 18}
	f.mu.Lock()
	s.steps++
	step := fmt.Sprintf("step-%d", s.steps)
	cancel := make(chan struct{})
	s.cancel = cancel
	f.mu.Unlock()
	message := func(text string) map[string]any {
		return map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": text}, "messageId": step}
	}
	record := func(updates ...map[string]any) {
		f.mu.Lock()
		defer f.mu.Unlock()
		s.history = append(s.history, map[string]any{"sessionUpdate": "user_message_chunk", "content": map[string]string{"type": "text", "text": first.Text}})
		for _, u := range updates {
			s.history = append(s.history, u)
		}
	}

	switch first.Text {
	case acptest.CancelPrompt:
		f.notify(ctx, id, message(acptest.CancelText))
		select {
		case <-cancel:
		case <-ctx.Done():
		}
		record(message(acptest.CancelText))
		return map[string]any{"stopReason": "cancelled", "usage": usage}, nil

	case permissionPrompt:
		call := map[string]any{"toolCallId": "call-write", "name": "write_file", "kind": "edit", "title": "Write out.txt", "status": "pending",
			"content": []map[string]any{{"type": "diff", "path": filepath.Join(s.cwd, "out.txt"), "newText": "x"}}}
		resp, err := acp.SendRequest[struct {
			Outcome struct {
				Outcome  string `json:"outcome"`
				OptionID string `json:"optionId"`
			} `json:"outcome"`
		}](f.conn, ctx, "session/request_permission", map[string]any{"sessionId": id, "toolCall": call, "options": []map[string]string{
			{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
			{"optionId": "deny", "name": "Deny", "kind": "reject_once"},
		}})
		if err != nil {
			return nil, err
		}
		f.notify(ctx, id, message(resp.Outcome.Outcome+" "+resp.Outcome.OptionID))
		return map[string]any{"stopReason": "end_turn", "usage": usage}, nil
	}

	path := filepath.Join(s.cwd, "contract.txt")
	start := map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call-" + step, "name": "read_file", "kind": "read", "title": "File contract.txt",
		"status": "in_progress", "locations": []map[string]string{{"path": path}}, "rawInput": map[string]string{"Path": path}}
	end := map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call-" + step, "status": "completed",
		"content": []map[string]any{{"type": "content", "content": map[string]string{"type": "text", "text": "contract"}}}}
	done := map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call-" + step, "name": "read_file", "kind": "read", "title": "File contract.txt",
		"status": "completed", "locations": []map[string]string{{"path": path}}}
	thought := map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]string{"type": "text", "text": "Reading"}, "messageId": step}
	for _, u := range []map[string]any{thought, start, end, message(acptest.NormalText)} {
		f.notify(ctx, id, u)
	}
	f.notify(ctx, id, map[string]any{"sessionUpdate": "usage_update", "used": 18, "size": 1048576})
	record(thought, done, message(acptest.NormalText))
	return map[string]any{"stopReason": "end_turn", "usage": usage}, nil
}
