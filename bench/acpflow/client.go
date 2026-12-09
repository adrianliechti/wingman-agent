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

	protocol "github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/coder/acp-go-sdk"
)

type benchClient struct {
	protocol.SessionClient
	mu         sync.Mutex
	session    acp.SessionId
	start      time.Time
	events     []timedEvent
	messages   map[string]*strings.Builder
	order      []string
	tools      map[string]bool
	sawText    bool
	sawThought bool
}

func newBenchClient(out io.Writer, in io.Reader) *benchClient {
	c := &benchClient{}
	c.Connect(c.handle, out, in)
	return c
}

type benchSession struct {
	SessionId     acp.SessionId
	ConfigOptions []struct {
		ConfigId, Category string
		Options            []struct {
			Value   string
			Options []struct{ Value string }
		}
	}
}

func (s benchSession) modes() (string, []string) {
	for _, option := range s.ConfigOptions {
		if option.Category != "mode" {
			continue
		}
		var modes []string
		for _, entry := range option.Options {
			if entry.Value != "" {
				modes = append(modes, entry.Value)
			}
			for _, nested := range entry.Options {
				modes = append(modes, nested.Value)
			}
		}
		return option.ConfigId, modes
	}
	return "", nil
}

func (c *benchClient) setOption(ctx context.Context, id acp.SessionId, option, value string) error {
	_, err := acp.SendRequest[struct{}](c.Connection, ctx, "session/set_config_option", map[string]any{"sessionId": id, "type": "id", "configId": option, "value": value})
	return err
}

func (c *benchClient) setMode(ctx context.Context, session benchSession, want string) error {
	if want == "" {
		return nil
	}
	option, modes := session.modes()
	candidates := []string{want}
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

func (c *benchClient) handle(_ context.Context, method string, raw json.RawMessage) (any, *acp.RequestError) {
	switch method {
	case "session/request_permission":
		var request struct{ Options []acp.PermissionOption }
		if err := json.Unmarshal(raw, &request); err != nil {
			return nil, acp.NewInvalidParams(err.Error())
		}
		outcome := acp.RequestPermissionOutcome{Cancelled: &acp.RequestPermissionOutcomeCancelled{}}
		if len(request.Options) > 0 {
			outcome = acp.RequestPermissionOutcome{Selected: &acp.RequestPermissionOutcomeSelected{OptionId: request.Options[0].OptionId}}
		}
		return acp.RequestPermissionResponse{Outcome: outcome}, nil
	case "session/update":
		var n struct {
			SessionId acp.SessionId
			Update    struct {
				protocol.StateUpdate
				SessionUpdate, MessageId, ToolCallId, Title, Status string
				Content, RawInput, RawOutput                        json.RawMessage
			}
		}
		if err := json.Unmarshal(raw, &n); err != nil {
			return nil, acp.NewInvalidParams(err.Error())
		}
		u := n.Update
		if u.SessionUpdate == "state_update" {
			c.UpdateState(n.SessionId, u.StateUpdate)
			return nil, nil
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.start.IsZero() || c.session != n.SessionId {
			return nil, nil
		}
		switch u.SessionUpdate {
		case "agent_message", "agent_message_chunk", "agent_thought", "agent_thought_chunk":
			if u.Content == nil {
				return nil, nil
			}
			chunk := strings.HasSuffix(u.SessionUpdate, "_chunk")
			var blocks []acp.ContentBlock
			if chunk {
				var block acp.ContentBlock
				if err := json.Unmarshal(u.Content, &block); err != nil {
					return nil, acp.NewInvalidParams(err.Error())
				}
				blocks = []acp.ContentBlock{block}
			} else if err := json.Unmarshal(u.Content, &blocks); err != nil {
				return nil, acp.NewInvalidParams(err.Error())
			}
			var content strings.Builder
			for _, block := range blocks {
				if block.Text != nil {
					content.WriteString(block.Text.Text)
				}
			}
			text := content.String()
			if strings.HasPrefix(u.SessionUpdate, "agent_thought") {
				if !c.sawThought && text != "" {
					c.add(timedEvent{Kind: "first_thought", Preview: preview(text)})
					c.sawThought = true
				}
				break
			}
			message := c.messages[u.MessageId]
			if message == nil {
				message = new(strings.Builder)
				c.messages[u.MessageId] = message
				c.order = append(c.order, u.MessageId)
			}
			if !chunk {
				message.Reset()
			}
			message.WriteString(text)
			if !c.sawText && text != "" {
				c.add(timedEvent{Kind: "first_message", Preview: preview(text)})
				c.sawText = true
			}
		case "tool_call_update":
			kind, payload := "tool_update", u.RawOutput
			if !c.tools[u.ToolCallId] {
				c.tools[u.ToolCallId] = true
				kind, payload = "tool_start", u.RawInput
			}
			c.add(timedEvent{Kind: kind, ID: u.ToolCallId, Title: u.Title, Status: u.Status, Preview: preview(string(payload))})
		}
		return nil, nil
	default:
		return nil, acp.NewMethodNotFound(method)
	}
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
	c.messages, c.tools = make(map[string]*strings.Builder), make(map[string]bool)
	c.sawText, c.sawThought = false, false
	c.mu.Unlock()

	response, err := c.Prompt(ctx, acp.PromptRequest{SessionId: id, Prompt: []acp.ContentBlock{acp.TextBlock(prompt)}}, "", nil)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.start = time.Time{}
	var text strings.Builder
	for _, id := range c.order {
		text.WriteString(c.messages[id].String())
	}
	turn := benchTurn{Name: name, TotalMS: time.Since(start).Milliseconds(), Events: c.events, FinalText: text.String(), StopReason: string(response.StopReason), Usage: response.Usage}
	if err != nil {
		turn.Error = "prompt: " + err.Error()
	}
	return turn
}
