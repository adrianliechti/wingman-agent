package acp

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"

	"github.com/adrianliechti/wingman-agent/internal/hostmcp"
	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/harness/hook"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/google/uuid"
)

// The host attaches the chat after session/new or session/resume. All fields
// are protected by sessionState.mu. Never call the host under that lock.
type sessionHost struct {
	revoke  func()
	offer   func() []tool.Tool
	current func() string
	shared  bool
}

// A fixed snapshot binds calls to the actual tabs offered for this prompt.
// Closing one cancels its tool. A replacement is available next turn.
type hostTurn struct {
	ctx    context.Context
	cancel context.CancelFunc
	tools  []tool.Tool
}

// EnableHostTools is called by a sharing host before creating any sessions.
// A standalone client needs neither a listener nor a helper process.
func (a *Agent) EnableHostTools() {
	if m := a.caps.Mcp; a.bridge == nil && m != nil && (m.Http != nil || m.Stdio != nil) {
		a.bridge = &hostmcp.Bridge{}
	}
}

func (a *Agent) HostToolsEnabled(id string) bool {
	return readSession(a, id, func(s *sessionState) bool { return s.host != nil })
}

func (a *Agent) updateHost(id string, set func(*sessionHost)) error {
	s := a.session(id)
	if s == nil {
		return errors.ErrUnsupported
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.host == nil {
		return errors.ErrUnsupported
	}
	set(s.host)
	return nil
}

func (a *Agent) SetHostTools(id string, offer func() []tool.Tool) error {
	return a.updateHost(id, func(h *sessionHost) { h.offer = offer })
}

func (a *Agent) SetHostContext(id string, current func() string) error {
	return a.updateHost(id, func(h *sessionHost) { h.current = current })
}

func (a *Agent) registerHostTools(s *sessionState) []acp.McpServer {
	if a.bridge == nil {
		return nil
	}
	h := &sessionHost{}
	server := hostmcp.Server(func() []tool.Tool {
		_, grant := s.hostGrant(h)
		if grant == nil {
			return nil
		}
		return grant.tools
	}, func(ctx context.Context, name string, args json.RawMessage) tool.Result {
		t, grant := s.hostGrant(h)
		if grant != nil {
			for _, item := range grant.tools {
				if item.Name == name {
					return s.callHostTool(ctx, t, grant, item, args)
				}
			}
		}
		return tool.Error("This tool is not shared with this chat for the current turn. Check list_tools.")
	})
	spec, revoke, err := a.bridge.Register(server, a.caps.Mcp.Http != nil)
	if err != nil {
		slog.Warn("ACP host tools unavailable", "error", err)
		return nil
	}
	h.revoke = revoke
	s.mu.Lock()
	s.host = h
	s.mu.Unlock()
	return []acp.McpServer{spec}
}

func (s *sessionState) revokeHostTools() {
	s.mu.Lock()
	h := s.host
	s.host = nil
	if t := s.inflight; t != nil && t.host != nil {
		t.host.cancel()
		t.host = nil
	}
	s.mu.Unlock()
	if h != nil {
		h.revoke()
	}
}

func (s *sessionState) hostGrant(h *sessionHost) (*turn, *hostTurn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.inflight
	if h != s.host || t == nil || t.host == nil || t.host.ctx.Err() != nil {
		return nil, nil
	}
	return t, t.host
}

func (s *sessionState) shareHostTools(t *turn, input []harness.Content) []harness.Content {
	s.mu.Lock()
	h := s.host
	if h == nil || h.offer == nil {
		s.mu.Unlock()
		return input
	}
	offer, current := h.offer, h.current
	s.mu.Unlock()

	var tools []tool.Tool
	var names []string
	for _, item := range offer() {
		if !item.Hidden && item.Name != "" && item.Execute != nil {
			tools = append(tools, item)
			names = append(names, item.Name)
		}
	}
	var state string
	if current != nil {
		state = current()
	}
	s.mu.Lock()
	if s.host != h || s.inflight != t || t.ctx.Err() != nil {
		s.mu.Unlock()
		return input
	}
	previous := h.shared
	h.shared = len(tools) != 0 || state != ""
	if len(tools) != 0 {
		ctx := code.WithSessionID(t.ctx, string(s.id))
		ctx = hook.WithRuntime(ctx, hook.Runtime{SessionID: string(s.id), TurnID: uuid.NewString()})
		ctx, cancel := context.WithCancel(ctx)
		t.host = &hostTurn{ctx: ctx, cancel: cancel, tools: tools}
	}
	s.mu.Unlock()
	var hint string
	switch {
	case len(tools) > 0:
		hint = "Wingman tools shared for this turn: " + strings.Join(names, ", ") + ". Use list_tools on the wingman_host MCP server for their schemas, then call_tool with name and arguments. Access shared targets only through these tools."
	case previous || state != "":
		hint = "No Wingman tools are shared for this turn."
	default:
		return input
	}
	if state != "" {
		hint += "\n" + state
	}
	return append(slices.Clip(input), harness.Content{Text: "\n\n" + hostStart + hint + hostEnd, Hidden: true})
}

// Native histories may concatenate all user text blocks and drop ACP
// metadata. Mark this one so a replay still shows just the user's message.
const (
	hostStart = "<wingman-host-tools>\n"
	hostEnd   = "\n</wingman-host-tools>"
)

func stripHostContext(text string) string {
	body, ok := strings.CutSuffix(text, hostEnd)
	if !ok {
		return text
	}
	pos := strings.LastIndex(body, hostStart)
	if pos < 0 {
		return text
	}
	hint := body[pos+len(hostStart):]
	if !strings.HasPrefix(hint, "Wingman tools shared for this turn: ") && !strings.HasPrefix(hint, "No Wingman tools are shared for this turn.") {
		return text
	}
	// Some agents also insert a line break between the two prompt blocks.
	return strings.TrimRight(body[:pos], "\r\n")
}

// ACP has no common naming scheme for an agent's MCP tool events.
func (v toolView) isHostCall() bool {
	switch v.name {
	case "mcp." + hostmcp.Name + ".call_tool", "mcp__" + hostmcp.Name + "__call_tool",
		"mcp_" + hostmcp.Name + "_call_tool", hostmcp.Name + "-call_tool", hostmcp.Name + "_call_tool":
		return true
	case "MCP Tool call_tool":
		// Antigravity puts the server name in the arguments only.
		var in struct{ ServerName, ToolName string }
		return json.Unmarshal([]byte(v.args), &in) == nil && in.ServerName == hostmcp.Name && in.ToolName == "call_tool"
	}
	return false
}

func (s *sessionState) endHostTurn(t *turn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t.host != nil {
		t.host.cancel()
		t.host = nil
	}
}

func (s *sessionState) hostReadOnly() bool {
	opts := s.options()
	_, mode := choices(modeOption(opts))
	// Copilot uses the full ACP mode URI on the wire.
	mode = strings.TrimPrefix(mode, "https://agentclientprotocol.com/protocol/session-modes#")
	_, collaboration := choices(selectOption(opts, "_codex_collaboration_mode", "collaboration_mode"))
	return mode == code.PlanModeID || mode == "read-only" || collaboration == code.PlanModeID
}

func (s *sessionState) callHostTool(request context.Context, t *turn, grant *hostTurn, item tool.Tool, args json.RawMessage) tool.Result {
	ctx, cancel := context.WithCancel(grant.ctx)
	defer cancel()
	stop := context.AfterFunc(request, cancel)
	defer stop()
	view := toolView{id: code.HostToolCallPrefix + uuid.NewString(), name: item.Name, args: string(args)}
	if request.Err() != nil || ctx.Err() != nil || !s.publishHostCall(t, grant, view, nil) {
		return tool.Error("Wingman tool call cancelled.")
	}
	// Check the exact arguments at execution time. A refusal is visible in
	// the transcript but never starts the client's tool.
	execute, effect := item.Execute, item.Effect
	item.Execute = func(ctx context.Context, input map[string]any) (tool.Result, error) {
		if s.hostReadOnly() && (effect == nil || effect(input) != tool.EffectReadOnly) {
			return tool.Error("Only read-only Wingman tool calls are allowed in this mode."), nil
		}
		return execute(ctx, input)
	}
	result := harness.ExecuteHostTool(ctx, harness.ToolCall{ID: view.id, Name: view.name, Args: view.args}, item)
	s.publishHostCall(t, grant, view, &result)
	return result
}

// AHP clients run calls they see in the transcript. Emit the actual tool
// and its call ID before Execute waits for a reply. Keep it among outstanding
// calls so the normal cancellation path also settles it.
func (s *sessionState) publishHostCall(t *turn, grant *hostTurn, v toolView, result *tool.Result) bool {
	t.updateMu.Lock()
	defer t.updateMu.Unlock()
	if t.over() || grant.ctx.Err() != nil {
		return false
	}
	s.mu.Lock()
	s.lastKind = ""
	s.mu.Unlock()
	id := acp.ToolCallId(v.id)
	s.toolCallsMu.Lock()
	if result == nil {
		s.toolCalls[id] = &toolCall{name: v.name, ToolCall: acp.ToolCall{ToolCallId: id, RawInput: json.RawMessage(v.args)}}
	} else {
		delete(s.toolCalls, id)
	}
	s.toolCallsMu.Unlock()
	if result == nil {
		t.send(t.appendTool(v.call()))
	} else {
		c := v.result(result.Content, result.IsError)
		c.ToolResult.Metadata = result.Metadata
		t.send(t.appendTool(c))
	}
	return true
}

// ComputerCalls reads the locally recorded results for the lifetime of the
// loaded chat. External agents own their persisted history.
func (a *Agent) ComputerCalls(id string) []harness.ToolResult {
	return readSession(a, id, func(s *sessionState) []harness.ToolResult {
		var calls []harness.ToolResult
		for _, msg := range s.messages {
			for _, block := range msg.Content {
				if r := block.ToolResult; r != nil && r.Name == "computer" && r.Metadata != nil {
					calls = append(calls, *r)
				}
			}
		}
		return calls
	})
}
