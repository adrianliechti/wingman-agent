package server

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"mime"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/harness/hook"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/server/ahp"
	types "github.com/microsoft/agent-host-protocol/clients/go/ahptypes"
)

// clientCall is a call to a tool that an active client provides and runs.
type clientCall struct {
	client  string
	started bool                       // the agent asked for it; until then the client must not run it
	input   string                     // the model's arguments, which the transcript shortens for display
	meta    map[string]json.RawMessage // the client's own, once it sent any
	content []types.ToolResultContent  // what the client showed while it ran
	result  *types.ToolCallResult
	done    chan struct{} // closed with the result
}

// Model APIs take no other tool names.
var toolName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// A live tool belongs to the WebSocket that opened it. The chat's pointers
// are protected by host.mu, like the other tools offered at the start of a turn.
type liveTool struct {
	control tool.Tool
	cancel  context.CancelFunc
	kind    string
	// viewOnly computer tools take screenshots but no input.
	viewOnly bool
}

func (c *sessionController) bridgesHostTools() bool {
	bridge, ok := c.backend.agent.(code.HostToolBridge)
	return ok && bridge.HostToolsEnabled(c.ref.SessionID)
}

// Keep this to host-owned state. Page URLs, titles, local previews and OS
// permission details never become automatic model input.
func (a *Chat) tabContext() string {
	a.project.host.mu.Lock()
	defer a.project.host.mu.Unlock()
	var lines []string
	if b := a.browser; b != nil {
		if b.control.Name == "browser" {
			lines = append(lines, "The Scout Browser tab is shared with this chat. Use browser with action state to inspect the current page first.")
		} else {
			lines = append(lines, "The Browser tab is open without agent access.")
		}
	}
	if c := a.computer; c != nil && c.control.Name == "computer" {
		switch c.kind {
		case "window":
			lines = append(lines, "The Computer tab shares one window with this chat.")
		case "display":
			lines = append(lines, "The Computer tab shares an entire display with this chat.")
		}
		if c.viewOnly {
			lines = append(lines, "Use computer to take screenshots of that target. You cannot click or type there, so ask the user to do it.")
		} else {
			lines = append(lines, "Use computer for that target. Start with a fresh screenshot.")
		}
	} else if a.computerTabs > 0 {
		lines = append(lines, "The Computer tab is open but no computer target is shared. The user must choose a window or display before you can inspect it.")
	}
	return strings.Join(lines, "\n")
}

func (a *Chat) closeLiveTools() {
	if a.browser != nil {
		a.browser.cancel()
		a.browser = nil
	}
	if a.computer != nil {
		a.computer.cancel()
		a.computer = nil
	}
}

// offerTools gives the agent the tools of the session's active clients for its
// next turn. The first client to offer a name keeps it.
func (a *Chat) offerTools() []tool.Tool {
	a.project.host.mu.Lock()
	defer a.project.host.mu.Unlock()
	a.offered = map[string]string{}
	var tools []tool.Tool
	var reserved []string
	for _, live := range []*liveTool{a.browser, a.computer} {
		if live != nil && live.control.Name != "" {
			tools = append(tools, live.control)
			reserved = append(reserved, live.control.Name)
		}
	}
	for _, client := range a.session.state.ActiveClients {
		for _, def := range client.Tools {
			if !toolName.MatchString(def.Name) || a.offered[def.Name] != "" || slices.Contains(reserved, def.Name) {
				continue
			}
			a.offered[def.Name] = client.ClientId
			tools = append(tools, a.clientTool(def))
		}
	}
	return tools
}

func (a *Chat) clientTool(def types.ToolDefinition) tool.Tool {
	parameters := map[string]any{"type": "object", "properties": map[string]any{}}
	if def.InputSchema != nil {
		var schema map[string]any
		if json.Unmarshal(*def.InputSchema, &schema) == nil && schema != nil {
			parameters = schema
		}
	}
	// The client asks its own user before it runs a tool; plan mode trusts its hint.
	effect := tool.EffectMutates
	if hints := def.Annotations; hints != nil && hints.ReadOnlyHint != nil && *hints.ReadOnlyHint {
		effect = tool.EffectReadOnly
	}
	var description string
	if def.Description != nil {
		description = *def.Description
	}
	// The client completes the call it sees in the conversation, so it is Interactive.
	return tool.Tool{Name: def.Name, Description: description, Parameters: parameters, Effect: tool.StaticEffect(effect), Interactive: true,
		Execute: func(ctx context.Context, _ map[string]any) (tool.Result, error) {
			return a.runClientTool(ctx, def.Name)
		},
	}
}

// runClientTool waits until the client that provides a tool completes the call.
func (a *Chat) runClientTool(ctx context.Context, name string) (tool.Result, error) {
	h := a.project.host
	request, _ := hook.ToolCallFromContext(ctx)
	h.mu.Lock()
	call := a.clientCall(request.ID, name)
	call.started, call.input = true, request.Args
	h.mu.Unlock()
	c := a.controller
	c.mu.Lock()
	a.syncLocked(c, nil) // the call shows as running
	c.mu.Unlock()
	h.mu.Lock()
	if !slices.ContainsFunc(a.session.state.ActiveClients, func(c types.SessionActiveClient) bool { return c.ClientId == call.client }) {
		a.failClientCall(request.ID, call, "The client that provides "+name+" has disconnected.")
	}
	h.mu.Unlock()
	select {
	case <-call.done:
	case <-ctx.Done():
		h.mu.Lock()
		a.failClientCall(request.ID, call, "The call was stopped before the client completed it.")
		h.mu.Unlock()
		return tool.Result{}, ctx.Err()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return clientToolResult(*call.result), nil
}

// clientCall is the record of a call to a client's tool. Caller holds host.mu.
func (a *Chat) clientCall(id, name string) *clientCall {
	call := a.clientCalls[id]
	if call == nil {
		call = &clientCall{client: a.offered[name], done: make(chan struct{})}
		a.clientCalls[id] = call
	}
	return call
}

// clientToolResult is what the model reads of a client's result.
func clientToolResult(result types.ToolCallResult) tool.Result {
	var content tool.Content
	for _, block := range result.Content {
		switch c := block.Value.(type) {
		case *types.ToolResultTextContent:
			content = append(content, tool.TextBlock(c.Text))
		case *types.ToolResultEmbeddedResourceContent:
			data, err := base64.StdEncoding.DecodeString(c.Data)
			image := tool.ImageContent{MIMEType: c.ContentType, Data: data}
			switch {
			case err != nil:
				content = append(content, tool.TextBlock("[invalid base64 "+c.ContentType+" content]"))
			case image.Valid():
				content = append(content, tool.ContentBlock{Image: &image})
			case textual(c.ContentType) && utf8.Valid(data):
				content = append(content, tool.TextBlock(string(data)))
			default:
				content = append(content, tool.TextBlock("[unsupported "+c.ContentType+" content]"))
			}
		case *types.ToolResultResourceContent:
			content = append(content, tool.TextBlock(c.Uri))
		}
	}
	if strings.TrimSpace(content.Text()) == "" && len(result.StructuredContent) > 0 {
		data, _ := json.Marshal(result.StructuredContent)
		content = append(content, tool.TextBlock(string(data)))
	}
	if result.Error != nil {
		content = append(content, tool.TextBlock("error: "+string(*result.Error)))
	}
	if len(content) == 0 {
		content = tool.TextContent(result.PastTenseMessage.AsText())
	}
	return tool.Result{Content: content, IsError: !result.Success}
}

func textual(contentType string) bool {
	mediaType, _, _ := mime.ParseMediaType(contentType)
	return strings.HasPrefix(mediaType, "text/") || mediaType == "application/json" || strings.HasSuffix(mediaType, "+json") || mediaType == "application/xml" || strings.HasSuffix(mediaType, "+xml")
}

// runningCall finds a running tool call of the active turn. Caller holds host.mu.
func (a *Chat) runningCall(turn, id string) *types.ToolCallRunningState {
	active := a.chat.ActiveTurn
	if active == nil || active.Id != turn {
		return nil
	}
	for _, part := range active.ResponseParts {
		if p, ok := part.Value.(*types.ToolCallResponsePart); ok {
			if call, ok := p.ToolCall.Value.(*types.ToolCallRunningState); ok && call.ToolCallId == id {
				return call
			}
		}
	}
	return nil
}

// ownedCall finds a call that waits for a client. Caller holds host.mu.
func (a *Chat) ownedCall(chat bool, client, turn, id string) (*clientCall, error) {
	call := a.clientCalls[id]
	if !chat || call == nil || call.result != nil || a.runningCall(turn, id) == nil {
		return nil, ahp.InvalidParams("tool call is not waiting for a client in this chat")
	}
	if call.client != client {
		return nil, ahp.InvalidParams("only the client that provides the tool reports on its calls")
	}
	return call, nil
}

func (c *clientCall) complete(result types.ToolCallResult, meta map[string]json.RawMessage) {
	c.result = &result
	if meta != nil {
		c.meta = meta
	}
	close(c.done)
}

// failClientCall completes a call for a client that no longer can. Caller holds host.mu.
func (a *Chat) failClientCall(id string, call *clientCall, message string) {
	if call.result != nil {
		return
	}
	data, _ := json.Marshal(map[string]string{"message": message})
	failure := json.RawMessage(data)
	call.complete(types.ToolCallResult{Success: false, PastTenseMessage: types.NewStringOrMarkdownPlain(message), Error: &failure}, nil)
	if active := a.chat.ActiveTurn; active != nil && a.runningCall(active.Id, id) != nil {
		previous := a.session.summary()
		a.chatAction(types.StateAction{Value: &types.ChatToolCallCompleteAction{Type: types.ActionTypeChatToolCallComplete, TurnId: active.Id, ToolCallId: id, Result: *call.result}})
		a.session.syncChats(previous)
	}
}

// clientLeft fails the calls that wait for a client. Caller holds host.mu.
func (a *Chat) clientLeft(client string) {
	if a.chat.ActiveTurn == nil {
		return
	}
	for _, part := range slices.Clone(a.chat.ActiveTurn.ResponseParts) {
		if p, ok := part.Value.(*types.ToolCallResponsePart); ok {
			running, _ := p.ToolCall.Value.(*types.ToolCallRunningState)
			if running == nil {
				continue
			}
			if call := a.clientCalls[running.ToolCallId]; call != nil && call.client == client {
				a.failClientCall(running.ToolCallId, call, "The client that provides "+running.ToolName+" has disconnected.")
			}
		}
	}
}

// entryPart projects an entry. A call to a client's tool shows what the client
// reported, and is the client's from the moment the model starts it.
func (a *Chat) entryPart(e TranscriptEntry) (types.ResponsePart, bool) {
	if e.Type != "tool" {
		return a.project.entryPart(e)
	}
	id := cmp.Or(e.ToolID, e.ID)
	call := a.clientCalls[id]
	if call == nil && e.ToolResult == nil && a.offered[e.ToolName] != "" {
		// An external agent may have an unrelated tool of the same name.
		if _, bridged := a.controller.backend.agent.(code.HostToolBridge); !bridged || strings.HasPrefix(id, code.HostToolCallPrefix) {
			call = a.clientCall(id, e.ToolName)
		}
	}
	if call == nil {
		return a.project.entryPart(e)
	}
	if e.ToolResult == nil {
		if call.result != nil {
			e.ToolResult = new(string) // the client is done before the agent says so
		} else if !call.started {
			e.ToolPartial = true
		}
	}
	part, ok := a.project.entryPart(e)
	contributor := &types.ToolCallContributor{Value: &types.ToolCallClientContributor{Kind: types.ToolCallContributorKindClient, ClientId: call.client}}
	switch v := part.Value.(*types.ToolCallResponsePart).ToolCall.Value.(type) {
	case *types.ToolCallStreamingState:
		v.Contributor = contributor
	case *types.ToolCallRunningState:
		v.Contributor, v.Content, v.ToolInput = contributor, call.content, &types.ToolInput{Inline: &call.input}
		if call.meta != nil {
			v.Meta = call.meta
		}
	case *types.ToolCallCompletedState:
		v.Contributor = contributor
		if call.started {
			v.ToolInput = &types.ToolInput{Inline: &call.input}
		}
		if call.meta != nil {
			v.Meta = call.meta
		}
		if r := call.result; r != nil {
			v.Success, v.PastTenseMessage, v.StructuredContent, v.ResultMetadata, v.Error = r.Success, r.PastTenseMessage, r.StructuredContent, r.ResultMetadata, r.Error
			v.Content = append([]types.ToolResultContent(nil), r.Content...) // as the reducer keeps it
		}
	}
	return part, ok
}
