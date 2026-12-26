package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

// benchClient is the client of one agent process. While runTurn waits for a
// turn it records what the agent reports for that turn's session.
type benchClient struct {
	*acp.ClientSideConnection
	mu         sync.Mutex
	session    acp.SessionId
	start      time.Time
	events     []timedEvent
	messages   map[acp.MessageId]*strings.Builder
	order      []acp.MessageId
	tools      map[acp.ToolCallId]bool
	sawText    bool
	sawThought bool
}

func newBenchClient(out io.Writer, in io.Reader) *benchClient {
	c := &benchClient{}
	c.ClientSideConnection = acp.NewClientSideConnection(c, out, in)
	return c
}

// modeOption returns the config option that selects the session mode, and the
// modes it offers.
func modeOption(options []acp.SessionConfigOption) (acp.SessionConfigId, []acp.SessionConfigValueId) {
	for _, option := range options {
		selection := option.Select
		if selection == nil || selection.Category == nil || *selection.Category != acp.SessionConfigOptionCategoryMode {
			continue
		}
		var modes []acp.SessionConfigValueId
		for _, choice := range acp.ConfigValues(selection.Options) {
			modes = append(modes, choice.Value)
		}
		return selection.ConfigId, modes
	}
	return "", nil
}

func (c *benchClient) setOption(ctx context.Context, id acp.SessionId, option acp.SessionConfigId, value acp.SessionConfigValueId) error {
	_, err := c.SetSessionConfigOption(ctx, acp.SetSessionConfigOptionRequest{ValueId: &acp.SetSessionConfigOptionValueId{SessionId: id, ConfigId: option, Value: value}})
	return err
}

func (c *benchClient) setMode(ctx context.Context, session acp.NewSessionResponse, want string) error {
	if want == "" {
		return nil
	}
	option, modes := modeOption(session.ConfigOptions)
	candidates := []acp.SessionConfigValueId{acp.SessionConfigValueId(want)}
	if want == "agent" {
		candidates = append(candidates, "code", "default", "auto")
	}
	for _, candidate := range candidates {
		if slices.Contains(modes, candidate) {
			return c.setOption(ctx, session.SessionId, option, candidate)
		}
	}
	return fmt.Errorf("agent does not advertise mode %q", want)
}

// RequestPermission takes the first option the agent offers: nobody watches a
// benchmark run.
func (c *benchClient) RequestPermission(_ context.Context, request acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	outcome := acp.NewRequestPermissionOutcomeCancelled()
	if len(request.Options) > 0 {
		outcome = acp.NewRequestPermissionOutcomeSelected(request.Options[0].OptionId)
	}
	return acp.RequestPermissionResponse{Outcome: outcome}, nil
}

// CreateElicitation is not offered: the client advertises no elicitation
// capability, so an agent has nobody to ask.
func (c *benchClient) CreateElicitation(context.Context, acp.CreateElicitationRequest) (acp.CreateElicitationResponse, error) {
	return acp.CreateElicitationResponse{}, acp.NewMethodNotFound(acp.MethodElicitationCreate)
}

// SessionUpdate records the output of the running turn. The connection ends
// the turn itself when the session reports idle.
func (c *benchClient) SessionUpdate(_ context.Context, n acp.SessionNotification) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.start.IsZero() || c.session != n.SessionId {
		return nil
	}
	switch u := n.Update; {
	case u.AgentThoughtChunk != nil:
		c.addThought(blockText(u.AgentThoughtChunk.Content))
	case u.AgentThought != nil:
		if blocks, ok := u.AgentThought.Content.Value(); ok {
			c.addThought(blockText(blocks...))
		}
	case u.AgentMessageChunk != nil:
		c.addMessage(u.AgentMessageChunk.MessageId, blockText(u.AgentMessageChunk.Content), false)
	case u.AgentMessage != nil:
		// A message without content keeps the text it has.
		if content := u.AgentMessage.Content; !content.IsUnset() {
			blocks, _ := content.Value()
			c.addMessage(u.AgentMessage.MessageId, blockText(blocks...), true)
		}
	case u.ToolCallUpdate != nil:
		call := u.ToolCallUpdate
		kind, payload := "tool_update", call.RawOutput
		if !c.tools[call.ToolCallId] {
			c.tools[call.ToolCallId] = true
			kind, payload = "tool_start", call.RawInput
		}
		title, _ := call.Title.Value()
		status, _ := call.Status.Value()
		c.add(timedEvent{Kind: kind, ID: string(call.ToolCallId), Title: title, Status: string(status), Preview: preview(payloadText(payload))})
	}
	return nil
}

// blockText joins the text of blocks. Other content is not part of what the
// benchmark compares.
func blockText(blocks ...acp.ContentBlock) string {
	var text strings.Builder
	for _, block := range blocks {
		if block.Text != nil {
			text.WriteString(block.Text.Text)
		}
	}
	return text.String()
}

// payloadText returns a tool call's raw input or output as the agent sent it.
// A payload the agent cleared reads as null.
func payloadText(payload acp.Patch[json.RawMessage]) string {
	if payload.IsNull() {
		return "null"
	}
	raw, _ := payload.Value()
	return string(raw)
}

func (c *benchClient) addThought(text string) {
	if !c.sawThought && text != "" {
		c.add(timedEvent{Kind: "first_thought", Preview: preview(text)})
		c.sawThought = true
	}
}

// addMessage appends text to a message of the turn, or replaces what the
// message held.
func (c *benchClient) addMessage(id acp.MessageId, text string, replace bool) {
	message := c.messages[id]
	if message == nil {
		message = new(strings.Builder)
		c.messages[id] = message
		c.order = append(c.order, id)
	}
	if replace {
		message.Reset()
	}
	message.WriteString(text)
	if !c.sawText && strings.TrimSpace(text) != "" {
		if modelMetadataWarning(text) {
			c.add(timedEvent{Kind: "client_warning", Preview: preview(text)})
			return
		}
		c.add(timedEvent{Kind: "first_message", Preview: preview(text)})
		c.sawText = true
	}
}

// The Codex adapter forwards this CLI diagnostic over ACP before inference.
// Keep it in the transcript without starting the model response clock.
func modelMetadataWarning(text string) bool {
	return strings.HasPrefix(text, "Warning: Model metadata for `") &&
		strings.Contains(text, "` not found. Defaulting to fallback metadata")
}

func (c *benchClient) add(event timedEvent) {
	event.AtMS = time.Since(c.start).Milliseconds()
	c.events = append(c.events, event)
}

func (c *benchClient) runTurn(ctx context.Context, id acp.SessionId, name, prompt string) benchTurn {
	start := time.Now()
	c.mu.Lock()
	c.start, c.session = start, id
	c.events, c.order = nil, nil
	c.messages, c.tools = make(map[acp.MessageId]*strings.Builder), make(map[acp.ToolCallId]bool)
	c.sawText, c.sawThought = false, false
	c.mu.Unlock()

	result, err := c.Prompt(ctx, acp.PromptRequest{SessionId: id, Prompt: []acp.ContentBlock{acp.TextBlock(prompt)}}, nil)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.start = time.Time{}
	var text strings.Builder
	for _, id := range c.order {
		text.WriteString(c.messages[id].String())
	}
	turn := benchTurn{Name: name, TotalMS: time.Since(start).Milliseconds(), Events: c.events, FinalText: text.String(), StopReason: string(result.StopReason), Usage: result.Usage}
	if err != nil {
		turn.Error = "prompt: " + err.Error()
	}
	return turn
}
